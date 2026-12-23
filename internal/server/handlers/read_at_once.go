package handlers

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/c3-oss/prosa/internal/server/auth"
)

// querier is an auth.Reader, or a pool or transaction where there is no person.
type querier = auth.Querier

// scopeOf is what the caller may read, out of the people they ask for.
func scopeOf(ctx context.Context, people []string) auth.Scope {
	return auth.CallerFrom(ctx).Scope.Only(people)
}

// readAtOnce gives read a transaction whose queries all see one moment, and in it
// only what the scope allows.
func readAtOnce(ctx context.Context, pool *pgxpool.Pool, scope auth.Scope, read func(auth.Reader) error) error {
	return pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		return read(scope.Reader(tx))
	})
}
