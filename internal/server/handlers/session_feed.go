package handlers

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// feedBuffer is how many changes a stream may fall behind before it is ended.
const feedBuffer = 256

// sessionFeed passes every session change to all open streams over a single
// Postgres connection. The connection is its own, so streams take nothing from
// the pool. It opens with the first stream and closes after the last.
type sessionFeed struct {
	pool *pgxpool.Pool

	mu  sync.Mutex
	run *feedRun
}

// feedRun is one life of the connection.
type feedRun struct {
	cancel context.CancelFunc
	ready  chan struct{} // closed when Postgres is listening
	done   chan struct{} // closed when the connection is gone
	err    error         // set before done closes
	subs   map[chan string]struct{}
}

// join returns the changes from now on. The channel closes when the connection
// is lost or the stream falls behind. Call leave when the stream ends.
func (f *sessionFeed) join(ctx context.Context) (changes <-chan string, leave func(), err error) {
	sub := make(chan string, feedBuffer)
	f.mu.Lock()
	run := f.run
	if run == nil {
		runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		run = &feedRun{cancel: cancel, ready: make(chan struct{}), done: make(chan struct{}), subs: map[chan string]struct{}{}}
		f.run = run
		go f.serve(runCtx, run)
	}
	run.subs[sub] = struct{}{}
	f.mu.Unlock()

	leave = func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.drop(run, sub)
	}
	select {
	case <-run.ready:
		return sub, leave, nil
	case <-run.done:
		return nil, nil, run.err
	case <-ctx.Done():
		leave()
		return nil, nil, ctx.Err()
	}
}

// drop ends one stream, and the run with its last one. Callers hold mu.
func (f *sessionFeed) drop(run *feedRun, sub chan string) {
	if _, ok := run.subs[sub]; !ok {
		return
	}
	delete(run.subs, sub)
	close(sub)
	if len(run.subs) == 0 {
		run.cancel()
		if f.run == run {
			f.run = nil
		}
	}
}

func (f *sessionFeed) serve(ctx context.Context, run *feedRun) {
	err := f.listen(ctx, run)
	if ctx.Err() == nil {
		slog.Warn("sse: listener stopped", "err", err)
	}
	f.mu.Lock()
	run.err = err
	for sub := range run.subs {
		f.drop(run, sub)
	}
	f.mu.Unlock()
	close(run.done)
}

func (f *sessionFeed) listen(ctx context.Context, run *feedRun) error {
	conn, err := pgx.ConnectConfig(ctx, f.pool.Config().ConnConfig)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = conn.Close(closeCtx)
	}()
	if _, err := conn.Exec(ctx, `LISTEN "prosa.session.changed"`); err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	close(run.ready)
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return fmt.Errorf("wait: %w", err)
		}
		f.publish(run, n.Payload)
	}
}

// publish never waits for a slow stream, which would hold back the others.
func (f *sessionFeed) publish(run *feedRun, payload string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for sub := range run.subs {
		select {
		case sub <- payload:
		default:
			f.drop(run, sub)
		}
	}
}
