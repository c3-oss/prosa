package handlers

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/server/auth"
)

// SetPrivate changes who sees sessions of the caller: only them, or whoever the
// rules allow.
func (h *SessionsHandler) SetPrivate(ctx context.Context, req *connect.Request[prosav1.SetPrivateRequest]) (*connect.Response[prosav1.SetPrivateResponse], error) {
	caller := auth.CallerFrom(ctx)
	if (req.Msg.Id == "") == (req.Msg.StartedBefore == nil) {
		return nil, connect.NewError(connect.CodeInvalidArgument, missingFields("id or started_before"))
	}
	out := &prosav1.SetPrivateResponse{}
	err := pgx.BeginFunc(ctx, h.Pool, func(tx pgx.Tx) error {
		query := `UPDATE sessions SET private = $4 WHERE organization_id = $2 AND person_id = $3 AND private <> $4 AND started_at < $1`
		args := []any{tsToTime(req.Msg.StartedBefore), caller.Organization, caller.Person, req.Msg.Private}
		if req.Msg.Id != "" {
			var found bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sessions WHERE id = $1 AND organization_id = $2 AND person_id = $3)`,
				req.Msg.Id, caller.Organization, caller.Person).Scan(&found); err != nil {
				return err
			}
			if !found {
				return noSession(req.Msg.Id)
			}
			// A push of a subagent reads this of its parent.
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(1, hashtext($1))`, req.Msg.Id); err != nil {
				return err
			}
			query = family + `UPDATE sessions s SET private = $4 FROM family f
				WHERE s.id = f.id AND s.organization_id = $2 AND s.person_id = $3 AND s.private <> $4`
			args[0] = req.Msg.Id
		}
		tag, err := tx.Exec(ctx, query, args...)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		out.Changed = int32(tag.RowsAffected())
		return bumpSeen(ctx, tx, caller.Organization)
	})
	if err != nil {
		return nil, asConnect(err)
	}
	return connect.NewResponse(out), nil
}

// bumpSeen tells the panel that what it remembers of an organization is old.
func bumpSeen(ctx context.Context, tx pgx.Tx, organization string) error {
	_, err := tx.Exec(ctx, `UPDATE organizations SET seen_version = seen_version + 1 WHERE id = $1`, organization)
	return err
}

// asConnect keeps the code of an error that has one.
func asConnect(err error) error {
	var known *connect.Error
	if errors.As(err, &known) {
		return known
	}
	return connect.NewError(connect.CodeInternal, err)
}
