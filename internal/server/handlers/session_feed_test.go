package handlers

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/c3-oss/prosa/internal/server/auth"

	"github.com/stretchr/testify/require"
)

// liveRun is a run whose connection is listening. cancel stands for its end.
func liveRun(cancel func()) *feedRun {
	run := &feedRun{cancel: cancel, ready: make(chan struct{}), done: make(chan struct{}), subs: map[chan struct{}]struct{}{}}
	close(run.ready)
	return run
}

func TestSlowStreamDoesNotHoldBackTheOthers(t *testing.T) {
	t.Parallel()
	slow, quick := make(chan struct{}, 1), make(chan struct{}, 1)
	stopped := false
	run := liveRun(func() { stopped = true })
	run.subs[slow], run.subs[quick] = struct{}{}, struct{}{}
	f := &sessionFeed{run: run}

	f.wake(run)
	<-quick
	f.wake(run)
	<-quick
	<-slow
	select {
	case <-slow:
		t.Fatal("a stream that is behind reads all changes at once")
	default:
	}
	require.False(t, stopped)

	run.drop(slow)
	run.drop(quick)
	require.True(t, stopped, "the last stream ends the connection")
	require.True(t, run.ending)
}

func TestStreamWaitsForTheOldConnectionToClose(t *testing.T) {
	t.Parallel()
	old, next := liveRun(func() {}), liveRun(func() {})
	old.ending = true
	f := &sessionFeed{run: old}

	gone, leave := context.WithCancel(t.Context())
	leave()
	_, _, err := f.join(gone)
	require.ErrorIs(t, err, context.Canceled, "a page may close while it waits")

	joined := make(chan struct{})
	go func() {
		defer close(joined)
		_, _, _ = f.join(t.Context())
	}()
	select {
	case <-joined:
		t.Fatal("joined a connection that is closing")
	case <-time.After(30 * time.Millisecond):
	}
	require.Empty(t, old.subs)

	f.mu.Lock()
	f.run = next
	f.mu.Unlock()
	close(old.done)
	<-joined
	require.Len(t, next.subs, 1)
}

func TestClosedFeedTakesNoStreams(t *testing.T) {
	t.Parallel()
	f := newSessionFeed(nil)
	f.close()
	_, _, err := f.join(t.Context())
	require.ErrorIs(t, err, errFeedClosed)
}

// Neither a stream that waits for a connection to open nor one that waits for
// the last to close may hold up a shutdown.
func TestShutdownReleasesWaitingStreams(t *testing.T) {
	t.Parallel()
	for _, ending := range []bool{false, true} {
		f := newSessionFeed(nil)
		f.run = &feedRun{cancel: func() {}, ready: make(chan struct{}), done: make(chan struct{}), ending: ending, subs: map[chan struct{}]struct{}{}}
		left := make(chan error, 1)
		go func() {
			_, _, err := f.join(t.Context())
			left <- err
		}()
		time.Sleep(20 * time.Millisecond)
		go f.close()
		select {
		case err := <-left:
			require.ErrorIs(t, err, errFeedClosed)
		case <-time.After(2 * time.Second):
			t.Fatal("the stream is still waiting")
		}
		close(f.run.done)
	}
}

// pipeListener serves one connection without buffers: a write waits until the
// client reads.
type pipeListener struct {
	conns chan net.Conn
	net.Listener
}

func (l pipeListener) Accept() (net.Conn, error) {
	c, ok := <-l.conns
	if !ok {
		return nil, net.ErrClosed
	}
	return c, nil
}
func (l pipeListener) Close() error   { return nil }
func (l pipeListener) Addr() net.Addr { return &net.UnixAddr{} }

func TestStreamEndsWhenItsClientStopsReading(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, readUntil string }{
		{"before the headers", ""},
		{"after it connected", ": connected\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			run := liveRun(func() {})
			h := &SSEHandler{
				caller: func(context.Context, http.Header) (auth.Caller, error) { return testCaller, nil },
				feed:   &sessionFeed{run: run},
				changed: func(context.Context, string, string, string) ([]string, string, error) {
					return []string{"one"}, "1:1:", nil
				},
				readable: func(_ context.Context, _ auth.Caller, _ bool, sessions []string) ([]string, error) {
					return sessions, nil
				},
				writeLimit: 50 * time.Millisecond,
			}
			ended := make(chan struct{})
			client, server := net.Pipe()
			conns := make(chan net.Conn, 1)
			conns <- server
			srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(ended)
				h.ServeHTTP(w, r)
			})}
			go func() { _ = srv.Serve(pipeListener{conns: conns}) }()
			t.Cleanup(func() {
				close(conns)
				_ = client.Close()
				_ = srv.Close()
			})

			_, err := io.WriteString(client, "GET / HTTP/1.1\r\nHost: prosa\r\nAuthorization: Admin admin-token\r\nProsa-Email: "+testOwner+"\r\n\r\n")
			require.NoError(t, err)
			if tc.readUntil != "" {
				in := bufio.NewReader(client)
				for line := ""; line != tc.readUntil; {
					line, err = in.ReadString('\n')
					require.NoError(t, err)
				}
				select {
				case <-ended:
					t.Fatal("a quiet stream stays open")
				case <-time.After(2 * h.writeLimit):
				}
				h.feed.wake(run)
			}
			select {
			case <-ended:
			case <-time.After(5 * time.Second):
				t.Fatal("the stream is still waiting for its client")
			}
		})
	}
}

// Someone who comes back after a long time gets many batches, and may lose their
// access between two of them.
func TestStreamLooksAgainAtEachBatch(t *testing.T) {
	t.Parallel()
	looks := 0
	batch := make([]string, feedBatch)
	for i := range batch {
		batch[i] = "seen"
	}
	h := &SSEHandler{
		caller: func(context.Context, http.Header) (auth.Caller, error) {
			if looks++; looks > 2 {
				return auth.Caller{}, auth.ErrNoOrganization
			}
			return testCaller, nil
		},
		feed: &sessionFeed{run: liveRun(func() {})},
		changed: func(context.Context, string, string, string) ([]string, string, error) {
			return batch, "1:1:", nil
		},
		readable: func(_ context.Context, _ auth.Caller, _ bool, sessions []string) ([]string, error) {
			return sessions, nil
		},
		writeLimit: time.Second,
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, feedBatch, strings.Count(w.Body.String(), "data: seen"), "one batch, and nothing after the access ended")
}
