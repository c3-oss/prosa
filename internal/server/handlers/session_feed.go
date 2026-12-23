package handlers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// feedBuffer is how many changes a stream may fall behind before it is ended.
	feedBuffer = 256
	// feedTimeout bounds opening the connection, and closing it.
	feedTimeout = 5 * time.Second
	// feedOverlap is how far back a stream that comes again looks: a push is
	// dated shortly before it commits.
	feedOverlap = 2 * time.Second
)

// change is a session that was pushed, and when the feed heard of it.
type change struct {
	session string
	at      time.Time
}

var errFeedClosed = errors.New("server is shutting down")

// sessionFeed passes every session change to all open streams over a single
// Postgres connection. The connection is its own, so streams take nothing from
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
	subs   map[chan change]struct{}
}

// join returns the changes from now on. The channel closes when the connection
// is lost or the stream falls behind. Call leave when the stream ends.
func (f *sessionFeed) join(ctx context.Context) (changes <-chan change, leave func(), err error) {
	sub := make(chan change, feedBuffer)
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
func (f *sessionFeed) enter(ctx context.Context, sub chan change) (*feedRun, error) {
	for {
		f.mu.Lock()
		if !f.closeBy.IsZero() {
			f.mu.Unlock()
			return nil, errFeedClosed
		}
		if f.run == nil {
			runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
			f.run = &feedRun{cancel: cancel, ready: make(chan struct{}), done: make(chan struct{}), subs: map[chan change]struct{}{}}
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
func (run *feedRun) drop(sub chan change) {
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
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return fmt.Errorf("wait: %w", err)
		}
		f.publish(run, n.Payload)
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

// publish never waits for a slow stream, which would hold back the others.
func (f *sessionFeed) publish(run *feedRun, payload string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	one := change{payload, time.Now()}
	for sub := range run.subs {
		select {
		case sub <- one:
		default:
			run.drop(sub)
		}
	}
}

// missed lists the sessions pushed since a stream ended.
func (f *sessionFeed) missed(ctx context.Context, ended time.Time) ([]string, error) {
	rows, err := f.pool.Query(ctx, `SELECT session_id FROM sync_state WHERE last_synced_at >= $1 ORDER BY last_synced_at`, ended.Add(-feedOverlap))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
