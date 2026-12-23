package handlers

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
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

// A client may leave at any point of the handler, including right after the
// stream opens. Each connection must be idle again before the pool gets it back.
func TestSSESurvivesClientsThatLeaveEarly(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool := newHandlersPostgresPool(t, ctx)
	server := httptest.NewServer(NewSSEHandler(pool, "admin-token"))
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

	require.Eventually(t, func() bool { return pool.Stat().AcquiredConns() == 0 }, 5*time.Second, 10*time.Millisecond)
	var one int
	require.NoError(t, pool.QueryRow(ctx, `SELECT 1`).Scan(&one))
}

// Every open page holds a stream, so streams must not use up the connections
// that requests need.
func TestSSEStreamsShareOneConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool := newHandlersPostgresPool(t, ctx)
	name := "sse-" + randomHandlersHex(t, 8)
	cfg := pool.Config()
	cfg.MaxConns = 2
	cfg.ConnConfig.RuntimeParams["application_name"] = name
	small, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(small.Close)
	listeners := func() (n int) {
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE application_name = $1 AND query LIKE 'LISTEN%'`, name).Scan(&n))
		return n
	}
	server := httptest.NewServer(NewSSEHandler(small, "admin-token"))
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

	payload := "session-" + randomHandlersHex(t, 8)
	_, err = small.Exec(ctx, `SELECT pg_notify('prosa.session.changed', $1)`, payload)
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
}

func TestSSEStreamsEndWithTheirConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool := newHandlersPostgresPool(t, ctx)
	name := "sse-" + randomHandlersHex(t, 8)
	cfg := pool.Config()
	cfg.ConnConfig.RuntimeParams["application_name"] = name
	named, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(named.Close)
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
	_, err = pool.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE application_name = $1`, name)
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
