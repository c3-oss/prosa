package handlers

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/c3-oss/prosa/internal/server/storage"
)

const (
	removeLimit = 10 * time.Second // for one file
	removeRetry = 5 * time.Minute
	removeBatch = 1000
)

// removeRaw deletes raw files that are noted in raw_removals, and takes the note
// away of each that is gone. It stops at the first failure, since the next ones
// would wait for the same storage, and returns how many are left for later.
func removeRaw(ctx context.Context, pool *pgxpool.Pool, obj *storage.ObjectStore, uris []string) (left int) {
	ctx = context.WithoutCancel(ctx)
	for i, uri := range uris {
		bucket, key, err := parseS3URI(uri)
		if err == nil && bucket == obj.Bucket {
			one, cancel := context.WithTimeout(ctx, removeLimit)
			err = obj.Remove(one, key)
			cancel()
			if err != nil {
				slog.WarnContext(ctx, "raw files wait to be removed", "files", len(uris)-i, "err", err)
				return len(uris) - i
			}
		}
		if _, err := pool.Exec(ctx, `DELETE FROM raw_removals WHERE uri = $1`, uri); err != nil {
			slog.WarnContext(ctx, "removal of a raw file not noted", "key", key, "err", err)
		}
	}
	return 0
}

// RetryRemovals removes what the storage did not remove at first, now and then
// until ctx ends.
func RetryRemovals(ctx context.Context, pool *pgxpool.Pool, obj *storage.ObjectStore) {
	for {
		for {
			uris, err := collect(ctx, pool, pgx.RowTo[string], `SELECT uri FROM raw_removals ORDER BY since, uri LIMIT $1`, removeBatch)
			if err != nil {
				slog.WarnContext(ctx, "raw files to remove not read", "err", err)
			}
			if removeRaw(ctx, pool, obj, uris) > 0 || len(uris) < removeBatch {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(removeRetry):
		}
	}
}
