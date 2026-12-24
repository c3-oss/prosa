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
	"crypto/subtle"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// SSEHandler streams session-changed events to authorized callers
// (panel). Callers prove authority with `Authorization: Admin <token>`
// — same scheme used by Connect's owner-mode interceptor.
type SSEHandler struct {
	AdminToken string
	feed       *sessionFeed
	runs       *runFeed // nil sends no news of runs
	changed    func(ctx context.Context, since, until, after string) (sessions []string, now string, err error)
	writeLimit time.Duration
	pause      time.Duration // between two reads of a stream
}

func NewSSEHandler(pool *pgxpool.Pool, adminToken string) *SSEHandler {
	feed := newSessionFeed(pool)
	return &SSEHandler{AdminToken: adminToken, feed: feed, changed: feed.changed, writeLimit: 10 * time.Second, pause: time.Second}
}

// WithRuns also sends run.changed and card.changed events. They carry no id: a page that lost
// some reads its runs again.
func (h *SSEHandler) WithRuns(r *RunsHandler) *SSEHandler {
	h.runs = r.feed
	return h
}

// Close ends every stream and the connection behind them.
func (h *SSEHandler) Close() { h.feed.close() }

func (h *SSEHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.authorized(r) {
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
		for {
			sessions, now, err := h.changed(r.Context(), seen, moment, last)
			if err != nil {
				slog.Warn("sse: changes not read", "err", err)
				return false
			}
			moment = cmp.Or(moment, now) // of the first batch
			for _, id := range sessions {
				text += "event: session.changed\ndata: " + id + "\n\n"
			}
			if len(sessions) < feedBatch {
				seen = moment
				return send(text + "id: " + seen + "\n\n")
			}
			if !send(text) {
				return false
			}
			text, last = "", sessions[len(sessions)-1]
		}
	}
	if !pass(": connected\n") {
		return
	}

	var runs, cards <-chan string
	if h.runs != nil {
		news, leave := h.runs.join("run")
		defer leave()
		more, leaveMore := h.runs.join("card")
		defer leaveMore()
		runs, cards = news, more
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
			for rest := time.After(h.pause); rest != nil; { // a sync pushes many sessions in a row
				select {
				case <-rest:
					rest = nil
				case id := <-runs:
					if !send("event: run.changed\ndata: " + id + "\n\n") {
						return
					}
				case id := <-cards:
					if !send("event: card.changed\ndata: " + id + "\n\n") {
						return
					}
				case <-r.Context().Done():
					return
				}
			}
		case id := <-runs:
			if !send("event: run.changed\ndata: " + id + "\n\n") {
				return
			}
		case id := <-cards:
			if !send("event: card.changed\ndata: " + id + "\n\n") {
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

// authorized accepts callers with `Authorization: Admin <token>`
// matching the configured admin token.
func (h *SSEHandler) authorized(r *http.Request) bool {
	const prefix = "admin "
	auth := r.Header.Get("Authorization")
	if len(auth) <= len(prefix) {
		return false
	}
	// The scheme prefix isn't secret, so a plain case-insensitive compare
	// is fine; only the token comparison below needs to be constant-time.
	if !strings.EqualFold(auth[:len(prefix)], prefix) {
		return false
	}
	tok := auth[len(prefix):]
	if h.AdminToken == "" {
		// Mirrors auth.Service.IsAdminToken: a request presented an Admin
		// token but the server has none configured. Log loudly so the
		// misconfiguration is diagnosable instead of a silent 401.
		slog.Error("sse: admin auth attempted but PROSA_ADMIN_TOKEN is not configured")
		return false
	}
	return subtle.ConstantTimeCompare([]byte(tok), []byte(h.AdminToken)) == 1
}
