package handlers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/c3-oss/prosa/internal/server/auth"
)

const (
	// feedTimeout bounds opening the connection, closing it and a read.
	feedTimeout = 5 * time.Second
	// feedBatch is how many changes are read and sent at a time.
	feedBatch = 500
	// invalidText is the Postgres code for a value that does not parse.
	invalidText = "22P02"
)

var errFeedClosed = errors.New("server is shutting down")

// sessionFeed wakes all open streams when a session changes, over a single
// Postgres connection. The connection is its own, so waiting takes nothing from
// the pool. It opens with the first stream and closes after the last.
type sessionFeed struct {
	pool *pgxpool.Pool
	quit chan struct{} // closed by a shutdown

	mu      sync.Mutex
	run     *feedRun  // kept until its connection is gone
	closeBy time.Time // set by a shutdown
}

func newSessionFeed(pool *pgxpool.Pool) *sessionFeed {
	return &sessionFeed{pool: pool, quit: make(chan struct{})}
}

// feedRun is one life of the connection.
type feedRun struct {
	cancel context.CancelFunc
	ready  chan struct{} // closed when Postgres is listening
	done   chan struct{} // closed when the connection is gone
	err    error         // set before done closes
	ending bool          // takes no more streams
	subs   map[chan struct{}]struct{}
}

// join returns a channel that has a value when there are changes to read. It
// closes when the connection is lost. Call leave when the stream ends.
func (f *sessionFeed) join(ctx context.Context) (wake <-chan struct{}, leave func(), err error) {
	sub := make(chan struct{}, 1)
	run, err := f.enter(ctx, sub)
	if err != nil {
		return nil, nil, err
	}
	leave = func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		run.drop(sub)
	}
	select {
	case <-run.ready:
		return sub, leave, nil
	case <-run.done:
		return nil, nil, run.err
	case <-f.quit:
		leave()
		return nil, nil, errFeedClosed
	case <-ctx.Done():
		leave()
		return nil, nil, ctx.Err()
	}
}

// enter adds a stream to the current run, or to a new one. A run that is
// ending goes first, so that there is never a second connection.
func (f *sessionFeed) enter(ctx context.Context, sub chan struct{}) (*feedRun, error) {
	for {
		f.mu.Lock()
		if !f.closeBy.IsZero() {
			f.mu.Unlock()
			return nil, errFeedClosed
		}
		if f.run == nil {
			runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
			f.run = &feedRun{cancel: cancel, ready: make(chan struct{}), done: make(chan struct{}), subs: map[chan struct{}]struct{}{}}
			go f.serve(runCtx, f.run)
		}
		run := f.run
		if !run.ending {
			run.subs[sub] = struct{}{}
			f.mu.Unlock()
			return run, nil
		}
		f.mu.Unlock()
		select {
		case <-run.done:
		case <-f.quit:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// close ends every stream and waits for the connection to be gone, up to a
// limit that calls share.
func (f *sessionFeed) close() {
	f.mu.Lock()
	run := f.run
	if f.closeBy.IsZero() {
		f.closeBy = time.Now().Add(feedTimeout)
		close(f.quit)
		if run != nil {
			run.end()
		}
	}
	left := time.Until(f.closeBy)
	f.mu.Unlock()
	if run == nil {
		return
	}
	select {
	case <-run.done:
	case <-time.After(left):
		slog.Warn("sse: listener is still closing")
	}
}

// end stops the connection. Callers hold mu.
func (run *feedRun) end() {
	run.ending = true
	run.cancel()
}

// drop ends one stream, and the run with its last one. Callers hold mu.
func (run *feedRun) drop(sub chan struct{}) {
	if _, ok := run.subs[sub]; !ok {
		return
	}
	delete(run.subs, sub)
	close(sub)
	if len(run.subs) == 0 {
		run.end()
	}
}

func (f *sessionFeed) serve(ctx context.Context, run *feedRun) {
	conn, err := f.open(ctx)
	if err == nil {
		close(run.ready)
		err = f.forward(ctx, run, conn)
	}
	lost := ctx.Err() == nil
	f.mu.Lock()
	run.err = err
	run.end()
	for sub := range run.subs {
		run.drop(sub)
	}
	f.mu.Unlock()

	if conn != nil {
		closeConn(ctx, conn)
	}
	f.mu.Lock()
	f.run = nil
	f.mu.Unlock()
	close(run.done)
	if lost {
		slog.Warn("sse: listener stopped", "err", err)
	}
}

// open returns a connection that is listening. It may return one with an error
// too, which then only needs closing.
func (f *sessionFeed) open(ctx context.Context) (*pgx.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, feedTimeout)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, f.pool.Config().ConnConfig)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	if _, err := conn.Exec(ctx, `LISTEN "prosa.session.changed"`); err != nil {
		return conn, fmt.Errorf("listen: %w", err)
	}
	return conn, nil
}

func (f *sessionFeed) forward(ctx context.Context, run *feedRun, conn *pgx.Conn) error {
	for {
		if _, err := conn.WaitForNotification(ctx); err != nil {
			return fmt.Errorf("wait: %w", err)
		}
		f.wake(run)
	}
}

// closeConn returns when the connection is gone. After a canceled query pgx
// closes it in the background, within a limit of its own.
func closeConn(ctx context.Context, conn *pgx.Conn) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), feedTimeout)
	defer cancel()
	_ = conn.Close(ctx)
	<-conn.PgConn().CleanupDone()
}

func (f *sessionFeed) wake(run *feedRun) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for sub := range run.subs {
		select {
		case sub <- struct{}{}:
		default: // it has yet to read the changes before this one
		}
	}
}

// pushedSince holds for the rows of sync_state that a push wrote after a moment.
// It holds for none without one.
const pushedSince = `COALESCE(
	age(xmin) <= age(pg_snapshot_xmax(%[1]s)::xid)
	OR xmin = ANY(ARRAY(SELECT running::xid FROM pg_snapshot_xip(%[1]s) AS running)), false)`

var changedQuery = fmt.Sprintf(`
	SELECT pg_current_snapshot()::text, ARRAY(
		SELECT session_id FROM sync_state
		WHERE session_id > $3 AND %s AND NOT %s
		ORDER BY session_id LIMIT $4
	)`, fmt.Sprintf(pushedSince, "$1::text::pg_snapshot"), fmt.Sprintf(pushedSince, "NULLIF($2::text, '')::pg_snapshot"))

// changed lists the sessions pushed since a moment and, when there is one, until
// another, by ID and up to feedBatch of them after the given one. It names the
// present moment. A moment is a Postgres snapshot, which knows the pushes that
// were still running, so each push lies on one side of it. Without a moment
// there are no changes.
func (f *sessionFeed) changed(ctx context.Context, since, until, after string) (sessions []string, now string, err error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), feedTimeout)
	defer cancel()
	if since != "" {
		err = f.pool.QueryRow(ctx, changedQuery, since, until, after, feedBatch).Scan(&now, &sessions)
		var bad *pgconn.PgError
		if !errors.As(err, &bad) || bad.Code != invalidText {
			return sessions, now, err
		}
	}
	err = f.pool.QueryRow(ctx, `SELECT pg_current_snapshot()::text`).Scan(&now)
	return nil, now, err
}

// readable keeps the sessions that the caller may read, or only their own.
func (f *sessionFeed) readable(ctx context.Context, caller auth.Caller, mine bool, sessions []string) ([]string, error) {
	if len(sessions) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), feedTimeout)
	defer cancel()
	_, scope, err := caller.Look(ctx, f.pool)
	if err != nil {
		return nil, err
	}
	if mine {
		scope = scope.Only([]string{caller.Person})
	}
	rows, err := scope.Reader(f.pool).Query(ctx, `SELECT id FROM sessions WHERE id = ANY($1) AND readable ORDER BY id`, sessions)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
