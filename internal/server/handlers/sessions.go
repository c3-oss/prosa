package handlers

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/server/storage"
)

// SessionsHandler implements the SessionsService Connect interface.
type SessionsHandler struct {
	prosav1connect.UnimplementedSessionsServiceHandler
	Pool *pgxpool.Pool
	Obj  *storage.ObjectStore

	closing context.Context
	close   context.CancelFunc
}

func NewSessionsHandler(pool *pgxpool.Pool, obj *storage.ObjectStore) *SessionsHandler {
	h := &SessionsHandler{Pool: pool, Obj: obj}
	h.closing, h.close = context.WithCancel(context.Background())
	return h
}

// Close ends the pushes that go on without their client.
func (h *SessionsHandler) Close() { h.close() }
