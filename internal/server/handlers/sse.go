// Package handlers ships a plain HTTP SSE endpoint /sse/events that
// lists the sessions pushed, each time Postgres notifies the channel
// "prosa.session.changed".
// This lives outside Connect because Connect's streaming surface isn't
// SSE-friendly enough to justify the wrapper; raw HTTP + EventSource
// on the browser side is simpler.
package handlers

import (
	"cmp"
	"context"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/c3-oss/prosa/internal/server/auth"
)

// SSEHandler streams session-changed events to the panel, each time only for the
// sessions that the person it speaks for may read, or with ?mine=1 their own.
type SSEHandler struct {
	caller     func(ctx context.Context, h http.Header) (auth.Caller, error)
	feed       *sessionFeed
	changed    func(ctx context.Context, since, until, after string) (sessions []string, now string, err error)
	readable   func(ctx context.Context, scope auth.Scope, sessions []string) ([]string, error)
	writeLimit time.Duration
	pause      time.Duration // between two reads of a stream
}

func NewSSEHandler(svc *auth.Service) *SSEHandler {
	feed := newSessionFeed(svc.Pool)
	return &SSEHandler{
		caller: func(ctx context.Context, h http.Header) (auth.Caller, error) {
			return svc.Caller(ctx, "/sse/events", h)
		},
		feed: feed, changed: feed.changed, readable: feed.readable, writeLimit: 10 * time.Second, pause: time.Second,
	}
}

// Close ends every stream and the connection behind them.
func (h *SSEHandler) Close() { h.feed.close() }

func (h *SSEHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, err := h.caller(r.Context(), r.Header); err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if _, ok := w.(http.Flusher); !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	// Keep these SSE headers aligned with the panel proxy
	// (internal/panel handleSSE): no-cache + private so intermediaries
	// don't cache the per-user stream, and X-Accel-Buffering: no so an
	// nginx-class front doesn't buffer it.
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, private")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	// A client that stopped reading must not hold the stream. The limit is
	// lifted after each write, because it also ends an idle HTTP/2 stream.
	out := http.NewResponseController(w)
	send := func(text string) bool {
		_ = out.SetWriteDeadline(time.Now().Add(h.writeLimit))
		_, err := io.WriteString(w, text)
		if err == nil {
			err = out.Flush()
		}
		_ = out.SetWriteDeadline(time.Time{})
		return err == nil
	}

	// The headers go first. If the join fails the response just ends, which
	// makes the browser connect again. An error status would make it give up.
	if !send("") {
		return
	}
	wake, leave, err := h.feed.join(r.Context())
	if err != nil {
		return
	}
	defer leave()

	// Every id names a moment up to which the client has all changes. A browser
	// that connects again sends its last one. pass sends what came after it.
	seen := r.Header.Get("Last-Event-ID")
	pass := func(text string) bool {
		moment, last := "", ""
		quiet := text == "" // so as not to tell when others are at work
		for {
			sessions, now, err := h.changed(r.Context(), seen, moment, last)
			if err != nil {
				slog.Warn("sse: changes not read", "err", err)
				return false
			}
			moment = cmp.Or(moment, now) // of the first batch
			// Someone may lose their access while the stream is open.
			caller, err := h.caller(r.Context(), r.Header)
			if err != nil {
				return false
			}
			if r.URL.Query().Get("mine") != "" {
				caller.Scope.Read = nil
			}
			mine, err := h.readable(r.Context(), caller.Scope, sessions)
			if err != nil {
				slog.Warn("sse: changes not read", "err", err)
				return false
			}
			for _, id := range mine {
				quiet = false
				text += "event: session.changed\ndata: " + id + "\n\n"
			}
			if len(sessions) < feedBatch {
				seen = moment
				if quiet {
					return true
				}
				// The page keeps the moment for when the browser brings it back.
				return send(text + "id: " + seen + "\nevent: moment\ndata: " + seen + "\n\n")
			}
			if text != "" && !send(text) {
				return false
			}
			text, last = "", sessions[len(sessions)-1]
		}
	}
	if !pass(": connected\n") {
		return
	}

	// Tick periodically so flaky proxies don't drop the connection.
	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case _, open := <-wake:
			if !open || !pass("") {
				return
			}
			select { // a sync pushes many sessions in a row
			case <-time.After(h.pause):
			case <-r.Context().Done():
				return
			}
		case <-heartbeat.C:
			if !send(": heartbeat\n\n") {
				return
			}
		case <-r.Context().Done():
			return
		}
	}
}
