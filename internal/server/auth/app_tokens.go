package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const appTokenPrefix = "prosa_app_"

// AppTokenRecord is the database projection used by the owner management RPCs.
type AppTokenRecord struct {
	ID         string
	Name       string
	CreatedAt  time.Time
	LastUsedAt *time.Time
	RevokedAt  *time.Time
}

// CreateAppToken makes a token that reads the caller's own sessions, and returns
// its plaintext secret once.
func (s *Service) CreateAppToken(ctx context.Context, caller Caller, name string) (AppTokenRecord, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return AppTokenRecord{}, "", errors.New("name required")
	}
	id, err := newAppTokenID()
	if err != nil {
		return AppTokenRecord{}, "", err
	}
	secret, hash, err := newAppTokenSecret()
	if err != nil {
		return AppTokenRecord{}, "", err
	}
	createdAt := time.Now().UTC()
	if err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := Hold(ctx, tx, caller.Organization, caller.Person); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO app_tokens(id, name, token_hash, created_at, organization_id, person_id)
			VALUES ($1, $2, $3, $4, $5, $6)
		`, id, name, hash, createdAt, caller.Organization, caller.Person)
		return err
	}); err != nil {
		return AppTokenRecord{}, "", fmt.Errorf("insert app token: %w", err)
	}
	return AppTokenRecord{
		ID:        id,
		Name:      name,
		CreatedAt: createdAt,
	}, secret, nil
}

// ListAppTokens returns the caller's app tokens newest first, including revoked rows.
func (s *Service) ListAppTokens(ctx context.Context, caller Caller) ([]AppTokenRecord, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id, name, created_at, last_used_at, revoked_at
		FROM app_tokens
		WHERE organization_id = $1 AND person_id = $2
		ORDER BY created_at DESC
	`, caller.Organization, caller.Person)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []AppTokenRecord
	for rows.Next() {
		var tok AppTokenRecord
		if err := rows.Scan(&tok.ID, &tok.Name, &tok.CreatedAt, &tok.LastUsedAt, &tok.RevokedAt); err != nil {
			return nil, err
		}
		out = append(out, tok)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// RevokeAppToken marks a token of the caller revoked. Others are treated as no-ops.
func (s *Service) RevokeAppToken(ctx context.Context, caller Caller, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("id required")
	}
	_, err := s.Pool.Exec(ctx, `
		UPDATE app_tokens
		SET revoked_at = COALESCE(revoked_at, NOW())
		WHERE id = $1 AND organization_id = $2 AND person_id = $3
	`, id, caller.Organization, caller.Person)
	return err
}

func newAppTokenID() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func newAppTokenSecret() (raw, hash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	raw = appTokenPrefix + hex.EncodeToString(b)
	hash = HashBearer(raw)
	return raw, hash, nil
}
