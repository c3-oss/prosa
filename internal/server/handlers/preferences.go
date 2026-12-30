package handlers

import (
	"context"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/server/auth"
)

// PreferencesHandler implements the PreferencesService Connect interface.
// The rows belong to the address that the panel speaks for, whatever the request
// says in owner_email.
type PreferencesHandler struct {
	prosav1connect.UnimplementedPreferencesServiceHandler
	Pool *pgxpool.Pool
}

func NewPreferencesHandler(pool *pgxpool.Pool) *PreferencesHandler {
	return &PreferencesHandler{Pool: pool}
}

// Get returns every stored preference for the owner as a key/value map.
func (h *PreferencesHandler) Get(ctx context.Context, _ *connect.Request[prosav1.PreferencesServiceGetRequest]) (*connect.Response[prosav1.PreferencesServiceGetResponse], error) {
	rows, err := h.Pool.Query(
		ctx,
		`SELECT pref_key, pref_value FROM panel_preferences WHERE owner_email = $1`,
		auth.CallerFrom(ctx).Email,
	)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer rows.Close()

	prefs := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, connect.NewError(connect.CodeInternal, err)
		}
		prefs[k] = v
	}
	if err := rows.Err(); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&prosav1.PreferencesServiceGetResponse{Preferences: prefs}), nil
}

// Set upserts one preference for the owner. The panel validates the value
// against its own catalog before calling; the server stores it verbatim.
func (h *PreferencesHandler) Set(ctx context.Context, req *connect.Request[prosav1.PreferencesServiceSetRequest]) (*connect.Response[prosav1.PreferencesServiceSetResponse], error) {
	var missing []string
	if req.Msg.Key == "" {
		missing = append(missing, "key")
	}
	if req.Msg.Value == "" {
		missing = append(missing, "value")
	}
	if len(missing) > 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, missingFields(missing...))
	}
	if _, err := h.Pool.Exec(
		ctx,
		`INSERT INTO panel_preferences (owner_email, pref_key, pref_value, updated_at)
		 VALUES ($1, $2, $3, NOW())
		 ON CONFLICT (owner_email, pref_key) DO UPDATE SET
		   pref_value = EXCLUDED.pref_value,
		   updated_at = NOW()`,
		auth.CallerFrom(ctx).Email, req.Msg.Key, req.Msg.Value,
	); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&prosav1.PreferencesServiceSetResponse{}), nil
}

func (h *PreferencesHandler) Delete(ctx context.Context, req *connect.Request[prosav1.PreferencesServiceDeleteRequest]) (*connect.Response[prosav1.PreferencesServiceDeleteResponse], error) {
	var missing []string
	if req.Msg.Key == "" {
		missing = append(missing, "key")
	}
	if len(missing) > 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, missingFields(missing...))
	}
	if _, err := h.Pool.Exec(
		ctx,
		`DELETE FROM panel_preferences WHERE owner_email = $1 AND pref_key = $2`,
		auth.CallerFrom(ctx).Email, req.Msg.Key,
	); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&prosav1.PreferencesServiceDeleteResponse{}), nil
}
