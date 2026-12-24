package handlers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/c3-oss/prosa/internal/server/storage"
)

const (
	removeLimit = 10 * time.Second // for one file
	removeNow   = 2 * time.Second  // for all that a request removes itself
	removePoll  = time.Minute
	removeBatch = 100
)

var errOtherBucket = errors.New("the file is in a bucket that is not configured")

// Removals is the list of raw files that no session names any more. A file
// leaves it only once the storage says that it is gone.
type Removals struct {
	Pool *pgxpool.Pool
	Obj  *storage.ObjectStore
}

// toRemove puts files on the list, in the transaction that takes their names away.
func toRemove(ctx context.Context, db interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}, uris []string,
) error {
	if len(uris) == 0 {
		return nil
	}
	_, err := db.Exec(ctx, `INSERT INTO raw_removals(uri) SELECT unnest($1::text[]) ON CONFLICT DO NOTHING`, uris)
	return err
}

// expect lists a file that is about to be uploaded. Its session takes it off the
// list, and without one it goes after a day.
func (r Removals) expect(ctx context.Context, uri string) error {
	_, err := r.Pool.Exec(ctx, `INSERT INTO raw_removals(uri, next_at) VALUES ($1, NOW() + INTERVAL '1 day')`, uri)
	return err
}

// arrived takes a file off the list in the transaction that saves its session,
// unless its time to go has come.
func arrived(ctx context.Context, tx pgx.Tx, uri string) error {
	tag, err := tx.Exec(ctx, `DELETE FROM raw_removals WHERE uri = $1 AND next_at > NOW() + INTERVAL '1 hour'`, uri)
	if err == nil && tag.RowsAffected() != 1 {
		err = errors.New("the upload took too long")
	}
	return err
}

// unused makes a file that got no session due after wait, also when the client
// is gone.
func (r Removals) unused(ctx context.Context, uri string, wait time.Duration) {
	ctx = context.WithoutCancel(ctx)
	note, cancel := context.WithTimeout(ctx, removeNow)
	defer cancel()
	if _, err := r.Pool.Exec(note, `UPDATE raw_removals SET next_at = NOW() + $2 WHERE uri = $1`, uri, wait); err != nil {
		slog.WarnContext(ctx, "push: raw file goes in a day", "uri", uri, "err", err)
	}
	if wait == 0 {
		r.now(ctx, []string{uri})
	}
}

// now removes what it can in a short time, and returns how many files are left to
// Run.
func (r Removals) now(ctx context.Context, uris []string) (left int) {
	ctx, cancel := context.WithTimeout(ctx, removeNow)
	defer cancel()
	gone, _ := r.each(ctx, uris)
	return len(uris) - gone
}

// Run removes what is on the list until ctx ends.
func (r Removals) Run(ctx context.Context) {
	elsewhere := 0
	for {
		for r.due(ctx) {
		}
		elsewhere = r.report(ctx, elsewhere)
		select {
		case <-ctx.Done():
			return
		case <-time.After(removePoll):
		}
	}
}

// due tries the files whose time has come, and says whether there may be more.
func (r Removals) due(ctx context.Context) bool {
	uris, err := collect(ctx, r.Pool, pgx.RowTo[string],
		`SELECT uri FROM raw_removals WHERE next_at <= NOW() AND starts_with(uri, $1) ORDER BY next_at, uri LIMIT $2`, r.bucket(), removeBatch)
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
	for _, uri := range uris {
		trouble := r.remove(ctx, uri)
		if ctx.Err() != nil {
			return gone, ctx.Err() // out of time, which says nothing about the file
		}
		if trouble == nil {
			if _, err := r.Pool.Exec(ctx, `DELETE FROM raw_removals WHERE uri = $1`, uri); err != nil {
				return gone, err
			}
			gone++
			continue
		}
		failed++
		why = fmt.Errorf("%s: %w", uri, trouble)
		if errors.Is(trouble, errOtherBucket) {
			continue // it can go as soon as the bucket is back
		}
		if _, err := r.Pool.Exec(ctx, `UPDATE raw_removals SET tries = tries + 1,
			next_at = NOW() + LEAST(INTERVAL '1 minute' * power(2, LEAST(tries, 10)), INTERVAL '6 hours') WHERE uri = $1`, uri); err != nil {
			return gone, err
		}
	}
	return gone, nil
}

func (r Removals) remove(ctx context.Context, uri string) error {
	bucket, key, err := parseS3URI(uri)
	if err != nil {
		return err
	}
	if bucket != r.Obj.Bucket {
		return errOtherBucket
	}
	ctx, cancel := context.WithTimeout(ctx, removeLimit)
	defer cancel()
	return r.Obj.Remove(ctx, key)
}

// report says how many files wait for a bucket that the server does not have now,
// when that is not what it said before.
func (r Removals) report(ctx context.Context, before int) int {
	var files int
	var example string
	err := r.Pool.QueryRow(ctx, `SELECT COUNT(*), COALESCE(MIN(uri), '') FROM raw_removals WHERE NOT starts_with(uri, $1)`, r.bucket()).Scan(&files, &example)
	if err != nil {
		return before
	}
	if files > 0 && files != before {
		slog.WarnContext(ctx, "deleted raw files stay in a bucket that is not configured", "files", files, "example", example, "configured", r.Obj.Bucket)
	}
	return files
}

func (r Removals) bucket() string { return "s3://" + r.Obj.Bucket + "/" }
