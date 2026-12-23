package handlers

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

func TestSSEForwardsSessionChanges(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool := newHandlersPostgresPool(t, ctx)
	server := httptest.NewServer(NewSSEHandler(pool, "admin-token"))
	t.Cleanup(server.Close)

	resp := openSSE(t, ctx, server)
	defer resp.Body.Close()
	lines := bufio.NewScanner(resp.Body)
	require.True(t, lines.Scan())
	require.Equal(t, ": connected", lines.Text())

	// Notifications reach every schema of the database, so other tests may add theirs.
	payload := "session-" + randomHandlersHex(t, 8)
	_, err := pool.Exec(ctx, `SELECT pg_notify('prosa.session.changed', $1)`, payload)
	require.NoError(t, err)
	event := ""
	for lines.Scan() && lines.Text() != "data: "+payload {
		event = lines.Text()
	}
	require.NoError(t, lines.Err())
	require.Equal(t, "data: "+payload, lines.Text())
	require.Equal(t, "event: session.changed", event)
}

// A browser that connects again gets what changed since its last event.
func TestSSEResumesWhereTheStreamEnded(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool := newHandlersPostgresPool(t, ctx)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	now := time.Now()
	for id, synced := range map[string]time.Time{"earlier": now.Add(-time.Hour), "missed": now.Add(-time.Minute)} {
		_, err := pool.Exec(ctx, `INSERT INTO sessions(id, agent, device_id, started_at, last_activity_at, raw_uri, raw_hash, raw_size) VALUES ($1, 'codex', 'device-a', $2, $2, '', '', 0)`, id, synced)
		require.NoError(t, err)
		_, err = pool.Exec(ctx, `INSERT INTO sync_state(session_id, last_hash, last_synced_at) VALUES ($1, '', $2)`, id, synced)
		require.NoError(t, err)
	}
	server := httptest.NewServer(NewSSEHandler(pool, "admin-token"))
	t.Cleanup(server.Close)

	// read returns the sessions sent before the first mark, and the mark.
	read := func(last string) (sessions []string, mark string) {
		t.Helper()
		ctx, leave := context.WithCancel(ctx)
		defer leave()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Admin admin-token")
		if last != "" {
			req.Header.Set("Last-Event-ID", last)
		}
		resp, err := server.Client().Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		for lines := bufio.NewScanner(resp.Body); lines.Scan(); {
			if id, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
				sessions = append(sessions, id)
			}
			if id, ok := strings.CutPrefix(lines.Text(), "id: "); ok {
				return sessions, id
			}
		}
		t.Fatal("the stream ended without a mark")
		return nil, ""
	}
	sessions, mark := read("")
	require.Empty(t, sessions, "a new page starts from now")
	sessions, _ = read(mark)
	require.Empty(t, sessions)
	sessions, _ = read(strconv.FormatInt(now.Add(-2*time.Minute).UnixMicro(), 10))
	require.Equal(t, []string{"missed"}, sessions)
}

// A client may leave at any point of the handler, including right after the
// stream opens. Each connection must be idle again before the pool gets it back.
func TestSSESurvivesClientsThatLeaveEarly(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	admin := newHandlersPostgresPool(t, ctx)
	pool, listeners := namedPool(t, ctx, admin, 4)
	events := NewSSEHandler(pool, "admin-token")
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
	require.Zero(t, pool.Stat().AcquiredConns())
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
	events := NewSSEHandler(small, "admin-token")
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

	payload := "session-" + randomHandlersHex(t, 8)
	_, err := small.Exec(ctx, `SELECT pg_notify('prosa.session.changed', $1)`, payload)
	require.NoError(t, err, "requests still get a connection")
	for i, lines := range streams {
		for lines.Scan() && lines.Text() != "data: "+payload {
		}
		require.Equalf(t, "data: "+payload, lines.Text(), "stream %d", i+1)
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
	_, err = io.ReadAll(last.Body)
	require.NoError(t, err)
}

func TestSSEStreamsEndWithTheirConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool := newHandlersPostgresPool(t, ctx)
	named, _ := namedPool(t, ctx, pool, 4)
	server := httptest.NewServer(NewSSEHandler(named, "admin-token"))
	t.Cleanup(server.Close)

	first, second := openSSE(t, ctx, server), openSSE(t, ctx, server)
	defer first.Body.Close()
	defer second.Body.Close()
	for _, resp := range []*http.Response{first, second} {
		line := make([]byte, len(": connected\n"))
		_, err := io.ReadFull(resp.Body, line)
		require.NoError(t, err)
	}
	_, err := pool.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE application_name = $1`, named.Config().ConnConfig.RuntimeParams["application_name"])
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
	resp, err := server.Client().Do(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	return resp
}
