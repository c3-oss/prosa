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
}

const (
	routineTick  = time.Minute
	firstCheck   = "1 hour" // after the first place was set up
	checkedAgain = "1 day"  // after a check that did not get to its end
)

// Routine reads it, and when the next check is due. A move that read every file counts as a
// check.
func (f *Files) Routine(ctx context.Context) (Routine, error) {
	r := Routine{Every: Monthly, Reads: ReadNear}
	err := f.pool.QueryRow(ctx, `SELECT every, reads FROM storage_routine`).Scan(&r.Every, &r.Reads)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return r, fmt.Errorf("read storage_routine: %w", err)
	}
	if r.Every == Never {
		return r, nil
	}
	err = f.pool.QueryRow(ctx, `SELECT GREATEST(
			COALESCE((SELECT max(finished_at) FROM storage_jobs WHERE state = 'done' AND (kind = 'check' OR (kind = 'move' AND unread_files = 0))) + $1::interval,
				(SELECT min(added_at) FROM storage_places) + $2::interval),
			(SELECT max(finished_at) FROM storage_jobs WHERE kind = 'check') + $3::interval)
		WHERE EXISTS (SELECT 1 FROM sessions WHERE raw_uri <> '')`, "1 "+r.Every, firstCheck, checkedAgain).Scan(&r.Next)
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
	r, err := f.Routine(ctx)
	if err != nil || r.Next == nil || r.Next.After(time.Now()) {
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
	if _, err := f.Check(ctx, r.Reads); err != nil && !errors.Is(err, ErrBusy) {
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

// list asks the clouds what they have, when the check does not read everything. Only what
// is under the name of a device is asked for, because a bucket can hold files of others. A
// cloud that does not let prosa list is asked about each file instead.
func (r *run) list(ctx context.Context) error {
	if r.job.Reads == ReadAll {
		return nil
	}
	rows, err := r.f.pool.Query(ctx, `SELECT DISTINCT p.id, p.base, split_part(substr(s.raw_uri, length(p.base) + 1), '/', 1)
		FROM sessions s JOIN storage_places p ON p.id = `+inPlace+` WHERE raw_uri <> '' AND s.id > $1`, r.job.cursor)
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
		err := p.list(ctx, one.base, one.prefix, func(key string, size int64) {
			mu.Lock()
			defer mu.Unlock()
			listed[one.base+key] = size
		})
		if err != nil && AsProblem(err).Kind == Denied && p.still(ctx, one.base) == nil {
			r.f.log.Info("storage: the place does not list its files, so each one is asked for", "place", p.Name)
			return nil
		}
		return err
	})
	r.listed = listed
	return err
}
