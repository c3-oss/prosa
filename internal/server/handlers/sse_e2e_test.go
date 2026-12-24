package handlers

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/c3-oss/prosa/internal/server/auth"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

func TestSSEForwardsSessionChanges(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool := newHandlersPostgresPool(t, ctx)
	server := httptest.NewServer(NewSSEHandler(auth.New(pool, "admin-token", "")))
	t.Cleanup(server.Close)

	resp := openSSE(t, ctx, server)
	defer resp.Body.Close()
	lines := bufio.NewScanner(resp.Body)
	require.True(t, lines.Scan())
	require.Equal(t, ": connected", lines.Text())

	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	pushRow(t, ctx, pool, "one")
	event := ""
	for lines.Scan() && lines.Text() != "data: one" {
		event = lines.Text()
	}
	require.NoError(t, lines.Err())
	require.Equal(t, "data: one", lines.Text())
	require.Equal(t, "event: session.changed", event)
}

type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// pushRow writes what a push does to the two tables that the stream follows.
func pushRow(t *testing.T, ctx context.Context, db execer, id string) {
	t.Helper()
	_, err := db.Exec(ctx, `WITH pushed AS (
			INSERT INTO sessions(id, agent, device_id, started_at, last_activity_at, raw_uri, raw_hash, raw_size, organization_id, person_id) VALUES ($1, 'codex', 'device-a', now(), now(), '', '', 0, 'org-1', 'person-1')
			ON CONFLICT (id) DO UPDATE SET raw_hash = EXCLUDED.raw_hash
		) INSERT INTO sync_state(session_id, last_hash, last_synced_at) VALUES ($1, '', now()) ON CONFLICT (session_id) DO UPDATE SET last_synced_at = now()`, id)
	require.NoError(t, err)
}

// readSSE returns the sessions a stream sends until it has named count moments,
// and the last moment. Without a last one it is a page that has just opened.
// Tests in other schemas wake the stream too, so later moments count when they
// bring sessions.
func readSSE(t *testing.T, ctx context.Context, server *httptest.Server, last string, count int, meanwhile func()) (sessions []string, moment string) {
	t.Helper()
	ctx, leave := context.WithCancel(ctx)
	defer leave()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Admin admin-token")
	req.Header.Set(auth.EmailHeader, testOwner)
	if last != "" {
		req.Header.Set("Last-Event-ID", last)
	}
	resp, err := server.Client().Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	before := -1
	event := ""
	for lines := bufio.NewScanner(resp.Body); lines.Scan(); {
		if name, ok := strings.CutPrefix(lines.Text(), "event: "); ok {
			event = name
		}
		if id, ok := strings.CutPrefix(lines.Text(), "data: "); ok && event != "moment" {
			sessions = append(sessions, id)
		}
		if id, ok := strings.CutPrefix(lines.Text(), "id: "); ok && len(sessions) > before {
			before = len(sessions)
			if count--; count == 0 {
				return sessions, id
			}
			meanwhile()
		}
	}
	t.Fatal("the stream ended too soon")
	return nil, ""
}

// Each push reaches a page once, live or after a break, and none from before
// the page opened does, however long the pushes take.
func TestSSEResumesWhereTheStreamEnded(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool := newHandlersPostgresPool(t, ctx)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	server := httptest.NewServer(NewSSEHandler(auth.New(pool, "admin-token", "")))
	t.Cleanup(server.Close)
	begin := func(id string) pgx.Tx {
		tx, err := pool.Begin(ctx)
		require.NoError(t, err)
		pushRow(t, ctx, tx, id)
		return tx
	}

	pushRow(t, ctx, pool, "before")
	early, late := begin("early"), begin("late")
	sessions, moment := readSSE(t, ctx, server, "", 1, nil)
	require.Empty(t, sessions, "a new page starts from now")
	require.NoError(t, early.Commit(ctx))
	pushRow(t, ctx, pool, "missed")
	sessions, moment = readSSE(t, ctx, server, moment, 1, nil)
	require.Equal(t, []string{"early", "missed"}, sessions)
	require.NoError(t, late.Commit(ctx))
	sessions, moment = readSSE(t, ctx, server, moment, 1, nil)
	require.Equal(t, []string{"late"}, sessions)
	sessions, _ = readSSE(t, ctx, server, moment, 1, nil)
	require.Empty(t, sessions)
	sessions, _ = readSSE(t, ctx, server, "1764547200000000", 1, nil)
	require.Empty(t, sessions, "an id of another kind says nothing")

	for i := range 2*feedBatch + 1 {
		pushRow(t, ctx, pool, fmt.Sprintf("many-%04d", i))
	}
	sessions, _ = readSSE(t, ctx, server, moment, 1, nil)
	require.Len(t, sessions, 2*feedBatch+1)
	require.Len(t, slices.Compact(sessions), 2*feedBatch+1)
}

// A session pushed while a read goes on comes with the next one, and only then.
func TestSSESendsAPushBetweenBatchesOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool := newHandlersPostgresPool(t, ctx)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	events := NewSSEHandler(auth.New(pool, "admin-token", ""))
	read, meanwhile := events.changed, sync.Once{}
	events.changed = func(ctx context.Context, since, until, after string) ([]string, string, error) {
		sessions, now, err := read(ctx, since, until, after)
		if len(sessions) == feedBatch {
			meanwhile.Do(func() {
				pushRow(t, ctx, pool, "many-0500") // is still to come
				pushRow(t, ctx, pool, "new")
			})
		}
		return sessions, now, err
	}
	server := httptest.NewServer(events)
	t.Cleanup(server.Close)

	_, moment := readSSE(t, ctx, server, "", 1, nil)
	var want []string
	for i := range feedBatch + 2 {
		id := fmt.Sprintf("many-%04d", i)
		pushRow(t, ctx, pool, id)
		if id != "many-0500" {
			want = append(want, id)
		}
	}
	sessions, _ := readSSE(t, ctx, server, moment, 2, func() {})
	require.Equal(t, append(want, "many-0500", "new"), sessions)
}

// A page that was away for a moment counts the same sessions as one that was
// not, also the parent that a subagent left.
func TestSSECountsTheSameLiveAndAfterABreak(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool := newHandlersPostgresPool(t, ctx)
	push := newPusher(t, ctx, pool)
	server := httptest.NewServer(NewSSEHandler(auth.New(pool, "admin-token", "")))
	t.Cleanup(server.Close)
	push("from", "", "1")
	push("to", "", "1")
	push("child", "from", "1")

	_, moment := readSSE(t, ctx, server, "", 1, nil)
	live, _ := readSSE(t, ctx, server, "", 2, func() { push("child", "to", "2") })
	later, _ := readSSE(t, ctx, server, moment, 1, nil)
	require.Equal(t, []string{"child", "from"}, live)
	require.Equal(t, live, later)
}

// A client may leave at any point of the handler, including right after the
// stream opens. Each connection must be idle again before the pool gets it back.
func TestSSESurvivesClientsThatLeaveEarly(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	admin := newHandlersPostgresPool(t, ctx)
	pool, listeners := namedPool(t, ctx, admin, 4)
	events := NewSSEHandler(auth.New(pool, "admin-token", ""))
	server := httptest.NewServer(events)
	t.Cleanup(server.Close)

	var wg sync.WaitGroup
	for worker := range 4 {
		wg.Go(func() {
			for i := range 100 {
				reqCtx, leave := context.WithCancel(ctx)
				time.AfterFunc(time.Duration((i*7+worker)%40)*100*time.Microsecond, leave)
				req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, server.URL, nil)
				if err != nil {
					leave()
					continue
				}
				req.Header.Set("Authorization", "Admin admin-token")
				req.Header.Set(auth.EmailHeader, testOwner)
				if resp, err := server.Client().Do(req); err == nil {
					_, _ = bufio.NewReader(resp.Body).ReadString('\n')
					leave()
					_ = resp.Body.Close()
				}
				leave()
			}
		})
	}
	wg.Wait()

	require.Eventually(t, func() bool { return currentRun(events.feed) == nil }, 10*time.Second, 10*time.Millisecond)
	require.Eventually(t, func() bool { return listeners() == 0 }, 5*time.Second, 10*time.Millisecond)
	// Finding out who a client is takes a connection too, which a client that left
	// may still be giving back.
	require.Eventually(t, func() bool { return pool.Stat().AcquiredConns() == 0 }, 5*time.Second, 10*time.Millisecond)
	var one int
	require.NoError(t, pool.QueryRow(ctx, `SELECT 1`).Scan(&one))
}

func TestSSEDropsAConnectionNobodyWaitsFor(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	admin := newHandlersPostgresPool(t, ctx)
	cfg := admin.Config()
	cfg.MinConns, cfg.MinIdleConns = 0, 0 // only the feed connects
	name := "sse-" + randomHandlersHex(t, 8)
	cfg.ConnConfig.RuntimeParams["application_name"] = name
	dialing, proceed := make(chan struct{}), make(chan struct{})
	dial, first := cfg.ConnConfig.DialFunc, sync.Once{}
	cfg.ConnConfig.DialFunc = func(_ context.Context, network, addr string) (net.Conn, error) {
		first.Do(func() { close(dialing) }) // pgx may try several addresses
		select {
		case <-proceed:
		case <-ctx.Done():
		}
		return dial(ctx, network, addr)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	feed := newSessionFeed(pool)
	page, leave := context.WithCancel(ctx)
	left := make(chan error, 1)
	go func() {
		_, _, err := feed.join(page)
		left <- err
	}()
	select {
	case <-dialing:
	case err := <-left:
		t.Fatalf("left before the connection opened: %v", err)
	case <-ctx.Done():
		t.Fatal("no connection was tried")
	}
	run := currentRun(feed)
	leave()
	select {
	case err := <-left:
		require.ErrorIs(t, err, context.Canceled)
	case <-ctx.Done():
		t.Fatal("the page is still waiting")
	}
	close(proceed)
	select {
	case <-run.done:
	case <-ctx.Done():
		t.Fatal("the connection is still open")
	}
	require.Eventually(t, func() bool {
		var n int
		require.NoError(t, admin.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE application_name = $1`, name).Scan(&n))
		return n == 0
	}, 5*time.Second, 20*time.Millisecond)
}

func currentRun(f *sessionFeed) *feedRun {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.run
}

// Every open page holds a stream, so streams must not use up the connections
// that requests need.
func TestSSEStreamsShareOneConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	small, listeners := namedPool(t, ctx, newHandlersPostgresPool(t, ctx), 1)
	events := NewSSEHandler(auth.New(small, "admin-token", ""))
	server := httptest.NewServer(events)
	t.Cleanup(server.Close)

	const pages = 12
	streams := make([]*bufio.Scanner, pages)
	bodies := make([]io.Closer, pages)
	for i := range pages {
		resp := openSSE(t, ctx, server)
		streams[i], bodies[i] = bufio.NewScanner(resp.Body), resp.Body
		defer resp.Body.Close()
		require.Truef(t, streams[i].Scan(), "stream %d never connected", i+1)
	}
	require.Equal(t, 1, listeners())
	require.Zero(t, small.Stat().AcquiredConns())

	insertDeviceToken(t, ctx, small, "device-a", "bearer-a") // requests still get a connection
	pushRow(t, ctx, small, "one")
	for i, lines := range streams {
		for lines.Scan() && lines.Text() != "data: one" {
		}
		require.Equalf(t, "data: one", lines.Text(), "stream %d", i+1)
	}

	for _, body := range bodies {
		_ = body.Close()
	}
	require.Eventually(t, func() bool { return listeners() == 0 }, 5*time.Second, 20*time.Millisecond, "the last page to close ends the connection")

	last := openSSE(t, ctx, server)
	defer last.Body.Close()
	require.True(t, bufio.NewScanner(last.Body).Scan())
	run := currentRun(events.feed)
	events.Close()
	select {
	case <-run.done:
	case <-ctx.Done():
		t.Fatal("a shutdown leaves the connection open")
	}
	require.Eventually(t, func() bool { return listeners() == 0 }, 5*time.Second, 20*time.Millisecond)
	_, err := io.ReadAll(last.Body)
	require.NoError(t, err)
}

func TestSSEStreamsEndWithTheirConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool := newHandlersPostgresPool(t, ctx)
	named, _ := namedPool(t, ctx, pool, 4)
	server := httptest.NewServer(NewSSEHandler(auth.New(named, "admin-token", "")))
	t.Cleanup(server.Close)

	first, second := openSSE(t, ctx, server), openSSE(t, ctx, server)
	defer first.Body.Close()
	defer second.Body.Close()
	for _, resp := range []*http.Response{first, second} {
		line := make([]byte, len(": connected\n"))
		_, err := io.ReadFull(resp.Body, line)
		require.NoError(t, err)
	}
	_, err := pool.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE application_name = $1 AND query LIKE 'LISTEN%'`, named.Config().ConnConfig.RuntimeParams["application_name"])
	require.NoError(t, err)
	for _, resp := range []*http.Response{first, second} {
		_, err := io.ReadAll(resp.Body)
		require.NoError(t, err, "the stream ends cleanly, so the browser connects again")
	}

	again := openSSE(t, ctx, server)
	defer again.Body.Close()
	lines := bufio.NewScanner(again.Body)
	require.True(t, lines.Scan())
	require.Equal(t, ": connected", lines.Text())
}

// namedPool is a pool of up to size connections that can be told apart, and a
// count of the connections outside it that listen.
func namedPool(t *testing.T, ctx context.Context, admin *pgxpool.Pool, size int32) (pool *pgxpool.Pool, listeners func() int) {
	t.Helper()
	name := "sse-" + randomHandlersHex(t, 8)
	cfg := admin.Config()
	cfg.MaxConns = size
	cfg.ConnConfig.RuntimeParams["application_name"] = name
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	return pool, func() (n int) {
		require.NoError(t, admin.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE application_name = $1 AND query LIKE 'LISTEN%'`, name).Scan(&n))
		return n
	}
}

func openSSE(t *testing.T, ctx context.Context, server *httptest.Server) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Admin admin-token")
	req.Header.Set(auth.EmailHeader, testOwner)
	resp, err := server.Client().Do(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	return resp
}
