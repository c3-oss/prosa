package handlers

import (
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/server/rawstore"
)

// SessionsHandler implements the SessionsService Connect interface.
type SessionsHandler struct {
	prosav1connect.UnimplementedSessionsServiceHandler
	Pool *pgxpool.Pool
	Raw  *rawstore.Files
}

func NewSessionsHandler(pool *pgxpool.Pool, raw *rawstore.Files) *SessionsHandler {
	return &SessionsHandler{Pool: pool, Raw: raw}
}
