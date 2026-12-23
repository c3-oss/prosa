package handlers

import (
	"context"
	"errors"
	"fmt"
	"io"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/server/auth"
	"github.com/c3-oss/prosa/internal/server/rawstore"
)

const (
	getRawDefaultLimit = 64 * 1024   // 64 KiB
	getRawMaxLimit     = 1024 * 1024 // 1 MiB
)

// GetRaw streams a byte-range window of the session's raw transcript
// from wherever it is kept.
func (h *SessionsHandler) GetRaw(ctx context.Context, req *connect.Request[prosav1.GetRawRequest]) (*connect.Response[prosav1.GetRawResponse], error) {
	_, isDevice := auth.DeviceFromContext(ctx)
	if !isDevice && !auth.IsOwner(ctx) {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("missing device or owner context"))
	}
	if req.Msg.Id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, missingFields("id"))
	}
	if req.Msg.Offset < 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("offset must be >= 0"))
	}

	limit := int64(req.Msg.Limit)
	if limit <= 0 {
		limit = getRawDefaultLimit
	}
	if limit > getRawMaxLimit {
		limit = getRawMaxLimit
	}
	var gone string
	for {
		var rawURI string
		err := h.Pool.QueryRow(
			ctx,
			`SELECT raw_uri FROM sessions WHERE id = $1`, req.Msg.Id,
		).Scan(&rawURI)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("no session %s", req.Msg.Id))
		}
		if err != nil {
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("lookup session: %w", err))
		}
		out, err := h.readRaw(ctx, rawURI, req.Msg.Offset, limit)
		if errors.Is(err, rawstore.ErrNotFound) && rawURI != gone {
			gone = rawURI // a push or a move may have replaced it meanwhile
			continue
		}
		if err != nil {
			return nil, storageError("read the raw file", err)
		}
		return connect.NewResponse(out), nil
	}
}

func (h *SessionsHandler) ConfirmRaw(ctx context.Context, req *connect.Request[prosav1.ConfirmRawRequest]) (*connect.Response[prosav1.ConfirmRawResponse], error) {
	if _, isDevice := auth.DeviceFromContext(ctx); !isDevice && !auth.IsOwner(ctx) {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("missing device or owner context"))
	}
	held, err := h.Raw.Confirm(ctx, req.Msg.Id, req.Msg.RawHash)
	if errors.Is(err, rawstore.ErrUnproven) {
		return connect.NewResponse(&prosav1.ConfirmRawResponse{Unproven: true}), nil
	}
	if err != nil {
		return nil, storageError("read the raw file", err)
	}
	return connect.NewResponse(&prosav1.ConfirmRawResponse{Held: held}), nil
}

func (h *SessionsHandler) readRaw(ctx context.Context, uri string, offset, limit int64) (*prosav1.GetRawResponse, error) {
	raw, total, err := h.Raw.ReadURI(ctx, uri, offset, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = raw.Close() }()
	chunk, err := io.ReadAll(raw)
	if err != nil {
		return nil, fmt.Errorf("read chunk: %w", err)
	}
	return &prosav1.GetRawResponse{
		Chunk:     chunk,
		TotalSize: total,
		Eof:       offset+int64(len(chunk)) >= total,
	}, nil
}
