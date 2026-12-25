package handlers

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// runFeed tells waiting machines and open pages that a run changed, over one
// Postgres connection. A notification may be lost with the connection, so
// everyone who waits also looks again by themselves now and then.
type runFeed struct {
	pool   *pgxpool.Pool
	cancel context.CancelFunc
	ctx    context.Context
	once   sync.Once

	mu   sync.Mutex
	subs map[chan string]string // to the kind of news they want
}

const runChannel = "prosa.run"

func newRunFeed(pool *pgxpool.Pool) *runFeed {
	ctx, cancel := context.WithCancel(context.Background())
	return &runFeed{pool: pool, ctx: ctx, cancel: cancel, subs: map[chan string]string{}}
}

func (f *runFeed) close() { f.cancel() }

// join returns the news of a kind: "order <device>" for work for a machine, or
// "run" for every run that changed. The value is the ID of the run.
func (f *runFeed) join(kind string) (news <-chan string, leave func()) {
	f.once.Do(func() { go f.listen() })
	sub := make(chan string, 64)
	f.mu.Lock()
	f.subs[sub] = kind
	f.mu.Unlock()
	return sub, func() {
		f.mu.Lock()
		delete(f.subs, sub)
		f.mu.Unlock()
	}
}

func (f *runFeed) listen() {
	for f.ctx.Err() == nil {
		if err := f.forward(); err != nil && f.ctx.Err() == nil {
			slog.Warn("run feed: listener stopped", "err", err)
		}
		select {
		case <-time.After(2 * time.Second):
		case <-f.ctx.Done():
		}
	}
}

func (f *runFeed) forward() error {
	conn, err := pgx.ConnectConfig(f.ctx, f.pool.Config().ConnConfig)
	if err != nil {
		return err
	}
	defer closeConn(f.ctx, conn)
	if _, err := conn.Exec(f.ctx, `LISTEN "`+runChannel+`"`); err != nil {
		return err
	}
	for {
		n, err := conn.WaitForNotification(f.ctx)
		if err != nil {
			return err
		}
		kind, id, _ := strings.Cut(n.Payload, "|")
		f.mu.Lock()
		for sub, want := range f.subs {
			if want != kind {
				continue
			}
			select {
			case sub <- id:
			default: // it has plenty to read already
			}
		}
		f.mu.Unlock()
	}
}

// tellRun wakes the open pages.
func tellRun(ctx context.Context, tx pgx.Tx, run string) error {
	_, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, runChannel, "run|"+run)
	return err
}

// tellMachine wakes a machine, and the open pages.
func tellMachine(ctx context.Context, tx pgx.Tx, device, run string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, runChannel, "order "+device+"|"+run); err != nil {
		return err
	}
	return tellRun(ctx, tx, run)
}
