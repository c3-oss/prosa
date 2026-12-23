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
		if err := auth.Hold(ctx, tx, caller.Organization, caller.Person); err != nil {
			return err
		}
		if err := lockPerson(ctx, tx, caller.Person); err != nil {
			return err
		}
		// All until a moment are those that began a family here by then. One whose
		// family began in another organization follows that when it is private.
		first := `organization_id = $2 AND person_id = $3 AND started_at < $1
			AND NOT EXISTS (SELECT 1 FROM sessions o WHERE ` + startedBy + ` AND (o.organization_id = s.organization_id OR (o.private AND NOT $4)))`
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
			// A private session has nothing below it that others read.
			var inside bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sessions s JOIN sessions o ON `+startedBy+` WHERE s.id = $1 AND o.private)`,
				req.Msg.Id).Scan(&inside); err != nil {
				return err
			}
			if inside && !req.Msg.Private {
				return refuse(connect.CodeFailedPrecondition, "The session that started this one is Only you. Share that one.")
			}
			first, args[0] = `id = $1`, req.Msg.Id
		}
		// Only you goes with the family wherever it is. Sharing is for here.
		var err error
		out.Changed, err = markPrivate(ctx, tx, familyOf(first, !req.Msg.Private)+`UPDATE sessions s SET private = $4 FROM family f
			WHERE s.id = f.id AND (s.organization_id = $2 OR $4) AND s.person_id = $3 AND s.private <> $4`, args...)
		return err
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
