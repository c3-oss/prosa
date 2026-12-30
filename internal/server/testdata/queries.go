// Package testdata has queries for scope_test.go to find.
package testdata

const ids = `SELECT id FROM sessions`

func recent(limit string) string { return ids + ` LIMIT ` + limit }

func scoped(ctx context.Context, h H) error {
	where := " JOIN turns t ON TRUE"
	return readAtOnce(ctx, h.Pool, nil, func(db auth.Reader) error {
		_ = db.QueryRow(ctx, recent("1")+where)
		_, _ = collect(ctx, db, scan, `SELECT 1 FROM session_tools`)
		return db.Query(ctx, `SELECT 1 FROM sessions`)
	})
}

func other(ctx context.Context, tx pgx.Tx) { tx.Exec(ctx, `SELECT 1 FROM people`) }

func direct(ctx context.Context, tx pgx.Tx) { tx.QueryRow(ctx, "SELECT 1 FROM\n\tsessions") }

func (h *H) Method(ctx context.Context) { h.Pool.Query(ctx, `DELETE FROM a USING sync_state`) }

func variable(ctx context.Context, db querier) {
	sql := `SELECT 1 FROM sessions`
	db.Query(ctx, sql)
}

func text(ctx context.Context, tx pgx.Tx) { tx.Query(ctx, recent("2")) }

func helper(ctx context.Context, tx pgx.Tx) { collect(ctx, tx, scan, `SELECT 1 FROM turns`) }

func inner(ctx context.Context, db auth.Reader) {
	func(db pgx.Tx) { db.Query(ctx, `SELECT 1 FROM sessions`) }(nil)
}
