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
		// Nobody shares with someone they were not told of. Changes to the rules wait
		// for the lock.
		if !req.Msg.Private {
			now, err := audience(ctx, tx, caller.Organization, caller.Person)
			if err != nil {
				return err
			}
			if now != req.Msg.Audience {
				return refuse(connect.CodeAborted, "Who sees your sessions has just changed. Look again before you share.")
			}
		}
		first := `organization_id = $2 AND person_id = $3 AND started_at < $1`
		if !req.Msg.Private {
			// Some stay as they are: the families that began here later, and those whose
			// beginning is Only you in another organization.
			first += ` AND id NOT IN (` + familyOf(`organization_id = $2 AND person_id = $3
				AND NOT EXISTS (SELECT 1 FROM sessions o WHERE `+startedBy+` AND o.organization_id = s.organization_id)
				AND (started_at >= $1 OR EXISTS (SELECT 1 FROM sessions o WHERE `+startedBy+` AND o.private))`, true) + `SELECT id FROM family)`
		}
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
			// A private session has nothing below it that others read. When two here name
			// each other as the one that started them, either one shares both.
			var inside bool
			if err := tx.QueryRow(ctx, familyOf(`id = $1`, true)+`SELECT EXISTS (SELECT 1 FROM sessions s JOIN sessions o ON `+startedBy+`
				WHERE s.id = $1 AND o.private AND o.id NOT IN (SELECT id FROM family))`, req.Msg.Id).Scan(&inside); err != nil {
				return err
			}
			if inside && !req.Msg.Private {
				return refuse(connect.CodeFailedPrecondition, "The session that started this one is Only you. Share that one.")
			}
			first, args[0] = `id = $1`, req.Msg.Id
		}
		// Only you goes with the family wherever it is. Sharing is for here.
		in, err := markPrivate(ctx, tx, familyOf(first, !req.Msg.Private)+`UPDATE sessions s SET private = $4 FROM family f
			WHERE s.id = f.id AND (s.organization_id = $2 OR $4) AND s.person_id = $3 AND s.private <> $4`, args...)
		if err != nil {
			return err
		}
		out.Changed = int32(len(in))
		if req.Msg.Id == "" && !req.Msg.Private {
			if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM sessions WHERE organization_id = $1 AND person_id = $2 AND private AND started_at < $3`,
				caller.Organization, caller.Person, tsToTime(req.Msg.StartedBefore)).Scan(&out.Kept); err != nil {
				return err
			}
		}
		return bumpAll(ctx, tx, in)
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

// bumpAll takes the organizations in one order, so that no two wait for each other.
func bumpAll(ctx context.Context, tx pgx.Tx, organizations []string) error {
	for _, one := range unique(organizations) {
		if err := bumpSeen(ctx, tx, one); err != nil {
			return err
		}
	}
	return nil
}

// asConnect keeps the code of an error that has one.
func asConnect(err error) error {
	var known *connect.Error
	if errors.As(err, &known) {
		return known
	}
	return connect.NewError(connect.CodeInternal, err)
}
