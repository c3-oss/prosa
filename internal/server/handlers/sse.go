// Package handlers ships a plain HTTP SSE endpoint /sse/events that
// forwards Postgres NOTIFY events on channel "prosa.session.changed".
// This lives outside Connect because Connect's streaming surface isn't
// SSE-friendly enough to justify the wrapper; raw HTTP + EventSource
// on the browser side is simpler.
package handlers

import (
	"crypto/subtle"
	"fmt"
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
}

func NewSSEHandler(pool *pgxpool.Pool, adminToken string) *SSEHandler {
	return &SSEHandler{AdminToken: adminToken, feed: &sessionFeed{pool: pool}}
}

func (h *SSEHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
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

	// Ending the response makes the browser connect again. An error status
	// would make it give up.
	changes, leave, err := h.feed.join(r.Context())
	if err != nil {
		return
	}
	defer leave()

	_, _ = fmt.Fprintln(w, ": connected")
	flusher.Flush()

	// Tick periodically so flaky proxies don't drop the connection.
	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case payload, ok := <-changes:
			if !ok {
				return
			}
			_, _ = fmt.Fprintf(w, "event: session.changed\ndata: %s\n\n", payload)
			flusher.Flush()
		case <-heartbeat.C:
			_, _ = fmt.Fprintln(w, ": heartbeat")
			flusher.Flush()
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
