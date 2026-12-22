package handlers

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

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
