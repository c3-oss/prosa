package panel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// signalWriter closes wrote on the first Write so the test can tell when
// the proxy has entered its read loop (i.e. Do() returned and the stream
// is flowing), making the disconnect assertion deterministic.
type signalWriter struct {
	http.ResponseWriter
	wrote chan struct{}
	once  sync.Once
}

func (s *signalWriter) Write(b []byte) (int, error) {
	s.once.Do(func() { close(s.wrote) })
	return s.ResponseWriter.Write(b)
}

func (s *signalWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// The panel proxy must set its own SSE anti-buffering/anti-cache headers
// (aligned with the server handler) rather than forwarding the upstream's.
// See issue #128.
func TestHandleSSESetsAlignedHeaders(t *testing.T) {
	t.Parallel()

	resumed := make(chan string, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resumed <- r.Header.Get("Last-Event-ID")
		// Deliberately omit anti-buffering headers upstream to prove the
		// proxy sets its own.
		w.WriteHeader(http.StatusOK)
		f, _ := w.(http.Flusher)
		_, _ = w.Write([]byte(": connected\n\n"))
		if f != nil {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	t.Cleanup(upstream.Close)

	p := newPanelWithOwners(t, "owner@example.com")
	p.cfg.ServerURL = upstream.URL

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/events?after=42", nil).WithContext(ctx) // a page that the browser kept
	rec := httptest.NewRecorder()
	sw := &signalWriter{ResponseWriter: rec, wrote: make(chan struct{})}

	done := make(chan struct{})
	go func() {
		p.handleSSE(sw, req)
		close(done)
	}()

	select {
	case <-sw.wrote:
	case <-time.After(3 * time.Second):
		t.Fatal("proxy never streamed")
	}

	require.Equal(t, "42", <-resumed, "a stream goes on where it ended")
	require.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"))
	require.Equal(t, "no-cache, private", rec.Header().Get("Cache-Control"))
	require.Equal(t, "no", rec.Header().Get("X-Accel-Buffering"))

	cancel()
	<-done
}

// The browser gives up on an error status, so a server that is away for a
// moment must not cause one.
func TestHandleSSEKeepsTheBrowserTrying(t *testing.T) {
	t.Parallel()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "starting", http.StatusServiceUnavailable)
	}))
	p := newPanelWithOwners(t, "owner@example.com")
	p.cfg.ServerURL = upstream.URL
	for _, state := range []string{"starting", "gone"} {
		rec := httptest.NewRecorder()
		p.handleSSE(rec, httptest.NewRequest(http.MethodGet, "/events", nil))
		require.Equal(t, http.StatusOK, rec.Code, state)
		require.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"), state)
		require.Equal(t, "retry: 10000\n\n", rec.Body.String(), state)
		upstream.Close()
	}
}

// The SSE proxy client bounds only the response-header wait, never the
// stream body: a ResponseHeaderTimeout but no overall client Timeout. See
// issue #133.
func TestSSEProxyClientConfig(t *testing.T) {
	require.Zero(t, sseProxyClient.Timeout, "no overall client timeout for a long-lived stream")
	tr, ok := sseProxyClient.Transport.(*http.Transport)
	require.True(t, ok)
	require.Equal(t, 10*time.Second, tr.ResponseHeaderTimeout)
}

// The SSE proxy must not leak its goroutine when the browser disconnects:
// closing the upstream body on r.Context().Done() unblocks the read loop
// even while the upstream is still holding the stream open with no further
// data. See issue #94.
func TestHandleSSEExitsOnClientDisconnect(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		f, _ := w.(http.Flusher)
		// Send one heartbeat so the proxy enters its read loop, then hold
		// the stream open with no further data until the proxy goes away.
		_, _ = w.Write([]byte(": connected\n\n"))
		if f != nil {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	t.Cleanup(upstream.Close)

	p, err := New(Config{
		ServerURL:     upstream.URL,
		AdminToken:    "secret",
		CookieKey:     "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		OwnerEmails:   []string{"dev@localhost"},
		ListenAddr:    ":0",
		PublicBaseURL: "http://panel.test",
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/events", nil).WithContext(ctx)
	sw := &signalWriter{ResponseWriter: httptest.NewRecorder(), wrote: make(chan struct{})}

	done := make(chan struct{})
	go func() {
		p.handleSSE(sw, req)
		close(done)
	}()

	select {
	case <-sw.wrote:
	case <-time.After(3 * time.Second):
		t.Fatal("proxy never forwarded upstream data (never reached read loop)")
	}

	cancel() // browser disconnects mid-stream

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("handleSSE did not return after client disconnect")
	}
}
