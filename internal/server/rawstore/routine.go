package rawstore

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Reads says which files a check reads whole. It looks at the others too: each has to be
// there with the right size, and a cloud tells that in a list.
type Reads string

const (
	ReadAll  Reads = "all"
	ReadNear Reads = "near" // those in folders and in Postgres, not those in a cloud
	ReadNone Reads = "none"
)

// How often a check begins by itself.
const (
	Weekly  = "week"
	Monthly = "month"
	Never   = "never"
)

// Routine is what the owner wants checked without asking for it each time.
type Routine struct {
	Every string
	Reads Reads
	Next  *time.Time // nil when none is to come

	due, owed bool
}

const (
	routineTick  = time.Minute
	firstCheck   = "1 hour" // after the first place was set up
	checkedAgain = "1 day"  // after a check that did not get to its end
)

// Routine reads it, and when the next check is due.
func (f *Files) Routine(ctx context.Context) (Routine, error) {
	r := Routine{Every: Monthly, Reads: ReadNear}
	err := f.pool.QueryRow(ctx, `SELECT every, reads FROM storage_routine`).Scan(&r.Every, &r.Reads)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return r, fmt.Errorf("read storage_routine: %w", err)
	}
	// The files of a place that was accepted count as missing until they are read, so that
	// check comes back whatever the owner chose.
	err = f.pool.QueryRow(ctx, `SELECT at, at <= NOW() FROM (SELECT finished_at + $1::interval AS at FROM storage_jobs j WHERE cause = 'accept' AND state = 'stopped'
		AND NOT EXISTS (SELECT 1 FROM storage_jobs WHERE id > j.id AND kind = 'check' AND reads = 'all' AND state IN ('running', 'paused', 'done')) ORDER BY id DESC LIMIT 1) owed`, firstCheck).Scan(&r.Next, &r.due)
	if err == nil {
		r.owed = true
		return r, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return r, fmt.Errorf("read whether a check is owed: %w", err)
	}
	if r.Every == Never {
		return r, nil
	}
	// A check that read less does not count, and a move does when it read every file.
	err = f.pool.QueryRow(ctx, `SELECT at, at <= NOW() FROM (SELECT GREATEST(
			COALESCE((SELECT max(finished_at) FROM storage_jobs WHERE state = 'done' AND ((kind = 'check' AND reads IN ('all', $4)) OR (kind = 'move' AND unread_files = 0))) + $1::interval,
				(SELECT min(added_at) FROM storage_places) + $2::interval),
			(SELECT max(finished_at) FROM storage_jobs WHERE kind = 'check' AND (state = 'stopped' OR reads IN ('all', $4))) + $3::interval) AS at
		WHERE EXISTS (SELECT 1 FROM sessions WHERE raw_uri <> '')) next`, "1 "+r.Every, firstCheck, checkedAgain, r.Reads).Scan(&r.Next, &r.due)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return r, fmt.Errorf("read when the next check is due: %w", err)
	}
	return r, nil
}

// SetRoutine changes it. A check that is due by then begins soon.
func (f *Files) SetRoutine(ctx context.Context, every string, reads Reads) error {
	_, err := f.pool.Exec(ctx, `INSERT INTO storage_routine(every, reads) VALUES ($1, $2) ON CONFLICT (one) DO UPDATE SET every = EXCLUDED.every, reads = EXCLUDED.reads`, every, reads)
	if err != nil {
		return fmt.Errorf("save storage_routine: %w", err)
	}
	return nil
}

// Keep starts the checks that are due, until ctx ends. Every server does this.
func (f *Files) Keep(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(routineTick):
		}
		if err := f.checkWhenDue(ctx); err != nil && ctx.Err() == nil {
			f.log.Error("storage: no check began", "err", err)
		}
	}
}

// checkWhenDue leaves a job that is active alone, and does not begin while new files have
// nowhere to go: that check would only wait.
func (f *Files) checkWhenDue(ctx context.Context) error {
	// One that could not go on by itself makes room for the next.
	if _, err := f.pool.Exec(ctx, `UPDATE storage_jobs SET state = 'stopped', finished_at = NOW() WHERE kind = 'check' AND state = 'paused' AND note <> '' AND lease_until < NOW() - $1::interval`, checkedAgain); err != nil {
		return fmt.Errorf("end a check that got stuck: %w", err)
	}
	r, err := f.Routine(ctx)
	if err != nil || !r.due {
		return err
	}
	var away *Problem
	if p, err := f.Current(ctx); errors.As(err, &away) || (err == nil && p.Health().Problem != nil) {
		return nil
	} else if err != nil {
		return err
	}
	if active, err := f.Active(ctx); err != nil || active != nil {
		return err
	}
	reads, cause := r.Reads, ByRoutine
	if r.owed {
		reads, cause = ReadAll, ByAccept
	}
	if _, err := f.checkFor(ctx, reads, cause); err != nil && !errors.Is(err, ErrBusy) {
		return err
	}
	return nil
}

// Checks are the newest ones that have ended.
func (f *Files) Checks(ctx context.Context, most int) ([]*Job, error) {
	rows, err := f.pool.Query(ctx, `SELECT `+jobColumns+` FROM storage_jobs WHERE kind = 'check' AND state IN ('done', 'stopped') ORDER BY finished_at DESC LIMIT $1`, most)
	if err != nil {
		return nil, fmt.Errorf("read the checks: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Job, error) { return scanJob(row) })
}

// list asks the clouds what they have after a session, when the check does not read
// everything. Only what is under the name of a device is asked for, because a bucket can
// hold files of others. A cloud that gives no list is asked about each file instead.
func (r *run) list(ctx context.Context, after string) error {
	if r.listedAt = time.Now(); r.job.Reads == ReadAll {
		return nil
	}
	rows, err := r.f.pool.Query(ctx, `SELECT DISTINCT p.id, p.base, split_part(substr(s.raw_uri, length(p.base) + 1), '/', 1)
		FROM sessions s JOIN storage_places p ON p.id = `+inPlace+` WHERE raw_uri <> '' AND s.id > $1`, after)
	if err != nil {
		return err
	}
	type part struct{ place, base, prefix string }
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (p part, err error) { return p, row.Scan(&p.place, &p.base, &p.prefix) })
	if err != nil {
		return err
	}
	var mu sync.Mutex
	listed := map[string]int64{}
	err = each(ctx, r, all, func(ctx context.Context, one part) error {
		p := r.f.byID(one.place)
		if !p.far() {
			return nil
		}
		for wait := r.f.retry; ; wait *= 2 {
			err := p.list(ctx, one.base, one.prefix, func(key string, size int64) {
				mu.Lock()
				defer mu.Unlock()
				listed[one.base+key] = size
			})
			if err == nil || ctx.Err() != nil {
				return ctx.Err()
			}
			if wait > 4*r.f.retry || AsProblem(err).Kind == Denied {
				r.f.log.Info("storage: the place does not list its files, so each one is asked for", "place", p.Name, "err", err)
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
	})
	r.listed = listed
	return err
}
