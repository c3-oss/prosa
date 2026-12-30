package rawstore

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	removeLimit = 10 * time.Second // for one file
	removeNow   = 2 * time.Second  // for all that a request removes itself
	removePoll  = time.Minute
	removeBatch = 100
)

// Removals is the list of raw files that no session names any more. A file
// leaves it only once its place says that it is gone.
type Removals struct {
	Pool  *pgxpool.Pool
	Files *Files
}

func (f *Files) removals() Removals { return Removals{f.pool, f} }

// ToRemove puts files on the list, in the transaction that takes their names away.
func ToRemove(ctx context.Context, db interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}, uris ...string,
) error {
	if len(uris) == 0 {
		return nil
	}
	_, err := db.Exec(ctx, `INSERT INTO raw_removals(uri) SELECT unnest($1::text[]) ON CONFLICT DO NOTHING`, uris)
	return err
}

// Expect lists a file that is about to be stored. Its session takes it off the
// list, and without one it goes after a day.
func (r Removals) Expect(ctx context.Context, uri string) error {
	if r.Pool == nil {
		return nil
	}
	_, err := r.Pool.Exec(ctx, `INSERT INTO raw_removals(uri, next_at) VALUES ($1, NOW() + INTERVAL '1 day')`, uri)
	return err
}

// Arrived takes a file off the list in the transaction that gives it to its session,
// unless the server has begun to remove it.
func Arrived(ctx context.Context, tx pgx.Tx, uri string) error {
	tag, err := tx.Exec(ctx, `DELETE FROM raw_removals WHERE uri = $1 AND tries = 0`, uri)
	if err == nil && tag.RowsAffected() != 1 {
		err = errors.New("the upload took too long")
	}
	return err
}

// Unused removes a file that got no session, also when the client is gone.
func (r Removals) Unused(ctx context.Context, uri string) {
	ctx = context.WithoutCancel(ctx)
	note, cancel := context.WithTimeout(ctx, removeNow)
	defer cancel()
	if _, err := r.Pool.Exec(note, `UPDATE raw_removals SET next_at = NOW() WHERE uri = $1`, uri); err != nil {
		slog.WarnContext(ctx, "storage: a file without a session goes in a day", "uri", uri, "err", err)
	}
	r.Now(ctx, []string{uri})
}

// Now removes what it can in a short time, and returns how many files are left to
// Run.
func (r Removals) Now(ctx context.Context, uris []string) (left int) {
	ctx, cancel := context.WithTimeout(ctx, removeNow)
	defer cancel()
	gone, _ := r.each(ctx, uris)
	return len(uris) - gone
}

// Run removes what is on the list until ctx ends.
func (r Removals) Run(ctx context.Context) {
	waiting := 0
	for {
		for r.Due(ctx) {
		}
		waiting = r.report(ctx, waiting)
		select {
		case <-ctx.Done():
			return
		case <-time.After(removePoll):
		}
	}
}

// placeOf is the base of the place that a file r is in, of the known ones and those in $1.
const placeOf = `(SELECT base FROM (SELECT base FROM storage_places UNION SELECT unnest($1::text[])) known
	WHERE starts_with(r.uri, base) ORDER BY length(base) DESC LIMIT 1)`

// Due tries the files whose time has come, and says whether there may be more. Those in a
// place that takes no removals now wait for it, and that counts as no try.
func (r Removals) Due(ctx context.Context) bool {
	rows, err := r.Pool.Query(ctx, `SELECT uri FROM raw_removals r WHERE next_at <= NOW() AND `+placeOf+` = ANY($1) ORDER BY next_at, uri LIMIT $2`, r.Files.clearable(), removeBatch)
	var uris []string
	if err == nil {
		uris, err = pgx.CollectRows(rows, pgx.RowTo[string])
	}
	if err == nil {
		_, err = r.each(ctx, uris)
	}
	if err != nil {
		if ctx.Err() == nil {
			slog.WarnContext(ctx, "list of raw files to remove not kept", "err", err)
		}
		return false
	}
	return len(uris) == removeBatch
}

// clearable are the bases of the places that can remove a file now, as far as is known.
func (f *Files) clearable() []string {
	bases := []string{}
	for _, p := range f.places {
		base, problem := p.Base(), p.Health().Problem
		if base != "" && (problem == nil || problem.Kind == Full || problem.Kind == Other) {
			bases = append(bases, base)
		}
	}
	return bases
}

// each tries every file on its own. One that fails waits longer each time. The
// error is of the list, not of a file.
func (r Removals) each(ctx context.Context, uris []string) (gone int, err error) {
	failed := 0
	var why error
	defer func() {
		if failed > 0 {
			slog.WarnContext(ctx, "raw files wait to be removed", "files", failed, "last", why)
		}
	}()
	away := map[string]bool{} // the places that did not answer, which are not asked again
	for _, uri := range uris {
		_, base, err := r.Files.find(ctx, uri)
		if err == nil && away[base] {
			failed++
			continue
		}
		if err == nil {
			err = r.may(ctx, uri)
		}
		if err != nil {
			if ctx.Err() != nil {
				return gone, ctx.Err()
			}
			failed++
			why = fmt.Errorf("%s: %w", uri, err)
			wait := "6 hours" // prosa does not delete it, and somebody may
			if p := AsProblem(err); p.Kind != Foreign {
				away[base], wait = base != "", "1 minute"
			}
			if _, err := r.Pool.Exec(ctx, `UPDATE raw_removals SET next_at = NOW() + $2::interval WHERE uri = $1 AND next_at <= NOW()`, uri, wait); err != nil {
				return gone, err
			}
			continue
		}
		mine, err := r.try(ctx, uri, true)
		if err != nil {
			return gone, err
		}
		if !mine {
			continue // its session has it now, or another server is at it
		}
		if err := r.remove(ctx, uri); err != nil {
			if ctx.Err() != nil {
				return gone, ctx.Err()
			}
			failed++
			why = fmt.Errorf("%s: %w", uri, err)
			continue
		}
		gone++
	}
	return gone, nil
}

// try counts one before the file goes, so that Arrived refuses it from here on.
func (r Removals) try(ctx context.Context, uri string, whenDue bool) (mine bool, err error) {
	tag, err := r.Pool.Exec(ctx, `UPDATE raw_removals SET tries = tries + 1,
		next_at = NOW() + LEAST(INTERVAL '1 minute' * power(2, LEAST(tries, 10)), INTERVAL '6 hours') WHERE uri = $1 AND (next_at <= NOW() OR NOT $2)`, uri, whenDue)
	return err == nil && tag.RowsAffected() > 0, err
}

func (r Removals) may(ctx context.Context, uri string) error {
	ctx, cancel := context.WithTimeout(ctx, removeLimit)
	defer cancel()
	return r.Files.removable(ctx, uri)
}

// remove deletes a file whose try was counted, and then forgets it.
func (r Removals) remove(ctx context.Context, uri string) error {
	removing, cancel := context.WithTimeout(ctx, removeLimit)
	defer cancel()
	if err := r.Files.Remove(removing, uri); err != nil {
		return err
	}
	forgetting, cancel := context.WithTimeout(context.WithoutCancel(ctx), removeNow)
	defer cancel()
	_, err := r.Pool.Exec(forgetting, `DELETE FROM raw_removals WHERE uri = $1`, uri)
	return err
}

// report says how many files wait for a place that the server cannot use now,
// when that is not what it said before.
func (r Removals) report(ctx context.Context, before int) int {
	var files int
	var example string
	err := r.Pool.QueryRow(ctx, `SELECT COUNT(*), COALESCE(MIN(uri), '') FROM raw_removals r WHERE next_at <= NOW() AND `+placeOf+` = ANY($1) IS NOT TRUE`, r.Files.clearable()).Scan(&files, &example)
	if err != nil {
		return before
	}
	if files > 0 && files != before {
		slog.WarnContext(ctx, "deleted raw files stay in a place that is away or not set up", "files", files, "example", example)
	}
	return files
}
