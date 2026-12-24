package rawstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Trouble is a session whose file is missing or damaged.
type Trouble struct {
	SessionID, Kind, Detail, URI string
	Found                        time.Time
	Told                         *time.Time // when its device first heard so
	Asked                        *time.Time // when it heard it again, in a later sync
	Accepted                     *time.Time // when the owner took the loss
	NoSender                     NoSender
}

// NoSender says why the device of a session will not send its file again. It is empty while
// that can still happen.
type NoSender string

const (
	DeviceLacksIt NoSender = "asked"   // it heard in two syncs that the file is missing, and has not sent it
	DeviceRevoked NoSender = "revoked" // it may not send anything anymore
	DeviceSilent  NoSender = "silent"  // it has not sent anything for a long time
)

// unread is so while the files of a place that was accepted count as missing without having
// been looked for.
const unread = `EXISTS (SELECT 1 FROM storage_jobs j WHERE j.cause = 'accept' AND j.state <> 'done'
	AND NOT EXISTS (SELECT 1 FROM storage_jobs WHERE id > j.id AND kind = 'check' AND reads = 'all' AND state = 'done'))`

// noSender is that word for a problem p whose session s is of the device d. The second sync
// that hears of it gets an hour to come to the file. One that cannot be read may still be
// whole, and one whose place is not set up is there, so neither is a loss.
const noSender = `CASE WHEN p.kind IN ('unset', 'unreadable') OR ` + unread + ` THEN ''
	WHEN p.asked_at < NOW() - INTERVAL '1 hour' THEN 'asked'
	WHEN d.revoked_at IS NOT NULL THEN 'revoked'
	WHEN p.told_at IS NULL AND GREATEST(p.found_at, d.last_sync) < NOW() - INTERVAL '30 days' THEN 'silent'
	ELSE '' END`

const problems = ` FROM storage_problems p JOIN sessions s ON s.id = p.session_id JOIN devices d ON d.id = s.device_id`

const troublesShown = 200

// Troubles returns the newest ones and how many there are, apart from the losses.
func (f *Files) Troubles(ctx context.Context) (list []Trouble, total int64, err error) {
	return f.troubles(ctx, `p.accepted_at IS NULL`)
}

// Losses returns the files that the owner has given up, in the same way.
func (f *Files) Losses(ctx context.Context) (list []Trouble, total int64, err error) {
	return f.troubles(ctx, `p.accepted_at IS NOT NULL`)
}

func (f *Files) troubles(ctx context.Context, which string) (list []Trouble, total int64, err error) {
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM storage_problems p WHERE `+which).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count the problems: %w", err)
	}
	rows, err := f.pool.Query(ctx, `SELECT `+troubleColumns+problems+` WHERE `+which+` ORDER BY p.found_at DESC, p.session_id LIMIT $1`, troublesShown)
	if err != nil {
		return nil, 0, fmt.Errorf("read the problems: %w", err)
	}
	list, err = pgx.CollectRows(rows, scanTrouble)
	return list, total, err
}

const troubleColumns = `p.session_id, p.kind, p.detail, p.uri, p.found_at, p.told_at, p.asked_at, p.accepted_at, ` + noSender

func scanTrouble(r pgx.CollectableRow) (t Trouble, err error) {
	return t, r.Scan(&t.SessionID, &t.Kind, &t.Detail, &t.URI, &t.Found, &t.Told, &t.Asked, &t.Accepted, &t.NoSender)
}

// Trouble is what is wrong with the file of a session, or nil.
func (f *Files) Trouble(ctx context.Context, session string) (*Trouble, error) {
	if f.pool == nil {
		return nil, nil
	}
	rows, err := f.pool.Query(ctx, `SELECT `+troubleColumns+problems+` WHERE p.session_id = $1`, session)
	if err != nil {
		return nil, fmt.Errorf("read the problem of a session: %w", err)
	}
	t, err := pgx.CollectExactlyOneRow(rows, scanTrouble)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &t, err
}

// Tell notes that the device of these sessions hears now that their files are missing. The
// second time shows that its sync before did not bring them. It does not count while new
// files cannot be stored.
func (f *Files) Tell(ctx context.Context, sessions []string) error {
	if f.pool == nil || len(sessions) == 0 {
		return nil
	}
	if p, err := f.Current(ctx); err != nil || p.Health().Problem != nil {
		return nil //nolint:nilerr // the device could not send them either
	}
	_, err := f.pool.Exec(ctx, `UPDATE storage_problems SET told_at = COALESCE(told_at, NOW()),
		asked_at = CASE WHEN told_at < NOW() - INTERVAL '1 minute' THEN COALESCE(asked_at, NOW()) END
		WHERE session_id = ANY($1) AND kind <> 'unset'`, sessions)
	if err != nil {
		return fmt.Errorf("note what a device was told: %w", err)
	}
	return nil
}

// AcceptLoss takes the files of these sessions for lost, because the owner says so. No check
// and no page counts them as a problem from then on. Nothing is deleted, and a device that
// has one after all can still send it. While a device may do that anyway, all are refused.
func (f *Files) AcceptLoss(ctx context.Context, sessions []string) error {
	return pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE storage_problems SET accepted_at = NOW() WHERE accepted_at IS NULL AND session_id IN (SELECT p.session_id`+problems+` WHERE p.session_id = ANY($1) AND `+noSender+` <> '')`, sessions); err != nil {
			return fmt.Errorf("accept the loss: %w", err)
		}
		var left int64
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM storage_problems WHERE session_id = ANY($1) AND accepted_at IS NULL`, sessions).Scan(&left); err != nil {
			return fmt.Errorf("accept the loss: %w", err)
		}
		if left > 0 {
			return &Problem{Kind: Early, Say: count(left, "file") + " may still come from a device.", Fix: "Run prosa sync there first, and come back an hour later."}
		}
		return nil
	})
}

// Outlook is for how long new files find room.
type Outlook struct {
	Days int64 // at the pace of late, -1 when that cannot be said
	Low  bool
}

const (
	paceDays   = 90        // the pace is the one of these last days
	paceKnown  = 30        // and is not told before there are so many
	lowDays    = 30        // room for less than this is low
	lowBytes   = 256 << 20 // and so is less than this, whatever the pace
	noEstimate = -1
)

// Outlook looks at the free space of a place, at the pace at which all files grew.
func (f *Files) Outlook(ctx context.Context, p *Place) (Outlook, error) {
	out, free := Outlook{Days: noEstimate}, p.Health().Free
	if free < 0 {
		return out, nil
	}
	var grown, days float64
	err := f.pool.QueryRow(ctx, `SELECT COALESCE(sum(COALESCE(raw_stored, raw_size)) FILTER (WHERE last_activity_at > NOW() - make_interval(days => $1)), 0)::float8,
		COALESCE(EXTRACT(EPOCH FROM NOW() - min(last_activity_at)) / 86400, 0)::float8 FROM sessions WHERE raw_uri <> ''`, paceDays).Scan(&grown, &days)
	if err != nil {
		return out, fmt.Errorf("read how fast the files grow: %w", err)
	}
	if days >= paceKnown && grown > 0 {
		out.Days = int64(float64(free) / (grown / min(days, paceDays)))
	}
	out.Low = free < lowBytes || (out.Days >= 0 && out.Days < lowDays)
	return out, nil
}

// StoredSince says whether a file came after a moment.
func (f *Files) StoredSince(ctx context.Context, when time.Time) (came bool, err error) {
	err = f.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sync_state WHERE last_synced_at > $1)`, when).Scan(&came)
	if err != nil {
		return false, fmt.Errorf("look for newer files: %w", err)
	}
	return came, nil
}

// ByID finds the place with an id, or nil.
func (f *Files) ByID(id string) *Place { return f.byID(id) }
