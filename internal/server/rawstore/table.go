package rawstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// table keeps files in Postgres, cut into rows of blobPart bytes.
type table struct{ pool *pgxpool.Pool }

const blobPart = 1 << 20

func newTable(pool *pgxpool.Pool) *table { return &table{pool: pool} }

func (t *table) Prepare(context.Context, bool) error { return nil }

func (t *table) Put(ctx context.Context, key string, body io.ReadSeeker, size int64) error {
	return t.put(ctx, key, body, size, `DELETE FROM storage_blobs WHERE key = $1`)
}

func (t *table) Create(ctx context.Context, key string, body []byte) error {
	return t.put(ctx, key, bytes.NewReader(body), int64(len(body)), ``)
}

func (t *table) put(ctx context.Context, key string, body io.ReadSeeker, size int64, first string) error {
	return explainPG(pgx.BeginFunc(ctx, t.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('storage_blobs'), hashtext($1))`, key); err != nil {
			return err
		}
		if first != "" {
			if _, err := tx.Exec(ctx, first, key); err != nil {
				return err
			}
		}
		buf, total := make([]byte, min(blobPart, size)), int64(0)
		for part := 0; part == 0 || total < size; part++ {
			n, err := io.ReadFull(body, buf[:min(int64(len(buf)), size-total)])
			if err != nil {
				return fmt.Errorf("%d bytes came instead of %d: %w", total+int64(n), size, err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO storage_blobs(key, part, size, data) VALUES ($1, $2, $3, $4)`, key, part, size, buf[:n]); err != nil {
				return err
			}
			total += int64(n)
		}
		if n, _ := body.Read(make([]byte, 1)); n > 0 {
			return fmt.Errorf("more than %d bytes came", size)
		}
		return nil
	}))
}

func (t *table) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	size, err := t.Size(ctx, key)
	if err != nil {
		return nil, err
	}
	end := size
	if length >= 0 {
		end = min(size, offset+length)
	}
	return &tableReader{ctx: ctx, pool: t.pool, key: key, at: offset, end: end}, nil
}

func (t *table) Size(ctx context.Context, key string) (size int64, err error) {
	err = t.pool.QueryRow(ctx, `SELECT size FROM storage_blobs WHERE key = $1 AND part = 0`, key).Scan(&size)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	return size, explainPG(err)
}

func (t *table) Remove(ctx context.Context, key string) error {
	_, err := t.pool.Exec(ctx, `DELETE FROM storage_blobs WHERE key = $1`, key)
	return explainPG(err)
}

func (t *table) Close() error { return nil }

type tableReader struct {
	ctx     context.Context
	pool    *pgxpool.Pool
	key     string
	at, end int64
	buf     []byte
}

func (r *tableReader) Read(p []byte) (int, error) {
	if len(r.buf) == 0 {
		if r.at >= r.end {
			return 0, io.EOF
		}
		from := r.at % blobPart
		err := r.pool.QueryRow(r.ctx, `SELECT substring(data FROM $3 FOR $4) FROM storage_blobs WHERE key = $1 AND part = $2`,
			r.key, r.at/blobPart, from+1, min(blobPart-from, r.end-r.at)).Scan(&r.buf)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && len(r.buf) == 0) {
			return 0, ErrNotFound // replaced or removed meanwhile
		}
		if err != nil {
			return 0, explainPG(err)
		}
		r.at += int64(len(r.buf))
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

func (r *tableReader) Close() error { return nil }

func explainPG(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case "53100":
			return &Problem{Kind: Full, Say: "The disk of Postgres is full.", Fix: "Free some space there, or move the files to another place.", Err: err}
		case "25006":
			return &Problem{Kind: ReadOnly, Say: "Postgres takes no changes now.", Fix: "Check that the server is connected to the primary.", Err: err}
		}
	}
	return err
}
