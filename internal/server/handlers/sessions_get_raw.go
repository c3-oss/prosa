package handlers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/minio/minio-go/v7"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/server/auth"
)

const (
	getRawDefaultLimit = 64 * 1024   // 64 KiB
	getRawMaxLimit     = 1024 * 1024 // 1 MiB
)

// GetRaw streams a byte-range window of the session's raw transcript
// from S3.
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
		var missing minio.ErrorResponse
		if errors.As(err, &missing) && missing.Code == minio.NoSuchKey && rawURI != gone {
			gone = rawURI // a push may have replaced it meanwhile
			continue
		}
		if err != nil {
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("session %s: %w", req.Msg.Id, err))
		}
		return connect.NewResponse(out), nil
	}
}

func (h *SessionsHandler) readRaw(ctx context.Context, uri string, offset, limit int64) (*prosav1.GetRawResponse, error) {
	bucket, key, err := parseS3URI(uri)
	if err != nil {
		return nil, err
	}
	if bucket != h.Obj.Bucket {
		return nil, fmt.Errorf("raw_uri bucket mismatch: got %s want %s", bucket, h.Obj.Bucket)
	}

	// Total size first so the response can carry it without a second
	// round-trip on the client.
	stat, err := h.Obj.Client.StatObject(ctx, h.Obj.Bucket, key, minio.StatObjectOptions{})
	if err != nil {
		return nil, fmt.Errorf("stat object: %w", err)
	}
	total := stat.Size

	// EOF short-circuit: offset already past end.
	if offset >= total {
		return &prosav1.GetRawResponse{TotalSize: total, Eof: true}, nil
	}

	opts := minio.GetObjectOptions{}
	if err := opts.SetRange(offset, min(offset+limit, total)-1); err != nil {
		return nil, fmt.Errorf("set range: %w", err)
	}
	obj, err := h.Obj.Client.GetObject(ctx, h.Obj.Bucket, key, opts)
	if err != nil {
		return nil, fmt.Errorf("get object: %w", err)
	}
	defer func() { _ = obj.Close() }()

	chunk, err := io.ReadAll(obj)
	if err != nil {
		return nil, fmt.Errorf("read chunk: %w", err)
	}
	return &prosav1.GetRawResponse{
		Chunk:     chunk,
		TotalSize: total,
		Eof:       offset+int64(len(chunk)) >= total,
	}, nil
}

// parseS3URI splits "s3://<bucket>/<key>" into its parts.
func parseS3URI(uri string) (bucket, key string, err error) {
	const prefix = "s3://"
	if !strings.HasPrefix(uri, prefix) {
		return "", "", fmt.Errorf("not an s3 uri: %q", uri)
	}
	rest := uri[len(prefix):]
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 || slash == len(rest)-1 {
		return "", "", fmt.Errorf("malformed s3 uri: %q", uri)
	}
	return rest[:slash], rest[slash+1:], nil
}
