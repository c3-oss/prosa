package handlers

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/c3-oss/prosa/internal/server/auth"
)

// querier is an auth.Reader, or a pool or transaction where there is no person.
type querier = auth.Querier

// look gives read a transaction whose queries all see one moment, and the role and
// scope that the caller has in it.
func look(ctx context.Context, pool *pgxpool.Pool, read func(pgx.Tx, auth.Caller, auth.Scope) error) error {
	return pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		caller, scope, err := auth.CallerFrom(ctx).Look(ctx, tx)
		if err != nil {
			return err
		}
		return read(tx, caller, scope)
	})
}

// readAtOnce is look for what is in sessions, out of those of the people that the
// caller asks for.
func readAtOnce(ctx context.Context, pool *pgxpool.Pool, people []string, read func(auth.Reader) error) error {
	return look(ctx, pool, func(tx pgx.Tx, _ auth.Caller, scope auth.Scope) error {
		return read(scope.Only(people).Reader(tx))
	})
}
