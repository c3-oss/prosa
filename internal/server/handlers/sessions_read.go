package handlers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/server/auth"
)

func (h *SessionsHandler) Get(ctx context.Context, req *connect.Request[prosav1.GetRequest]) (*connect.Response[prosav1.GetResponse], error) {
	if req.Msg.Id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, missingFields("id"))
	}
	out := &prosav1.GetResponse{}
	err := readAtOnce(ctx, h.Pool, nil, func(db auth.Reader) (err error) {
		out.Session, err = scanSessionRow(db.QueryRow(ctx, `
			SELECT `+sessionColumns+`
			FROM sessions s
			LEFT JOIN session_usage su ON su.session_id = s.id
			WHERE s.id = $1 AND s.readable
		`, req.Msg.Id))
		if err != nil {
			return err
		}
		if err := attachSessionKinds(ctx, db, []*prosav1.Session{out.Session}); err != nil {
			return err
		}
		if err := attachSessionCosts(ctx, db, []*prosav1.Session{out.Session}); err != nil {
			return err
		}
		if out.TotalTurns, out.MessageTurns, err = selectTurnCounts(ctx, db, req.Msg.Id); err != nil {
			return err
		}
		window := turnWindow{limit: req.Msg.TurnLimit, offset: req.Msg.TurnOffset, tail: req.Msg.TurnTail, total: out.TotalTurns}
		if out.Turns, err = selectTurns(ctx, db, req.Msg.Id, window); err != nil {
			return err
		}
		if out.Tools, err = selectTools(ctx, db, req.Msg.Id); err != nil {
			return err
		}
		return db.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM sessions o WHERE o.id = s.parent_session_id AND o.readable),
			       NOT EXISTS (SELECT 1 FROM sessions o WHERE `+startedBy+`)
			       OR EXISTS (WITH RECURSIVE above AS (
			           SELECT s.parent_session_id AS id
			           UNION
			           SELECT o.parent_session_id FROM sessions o JOIN above ON o.id = above.id WHERE o.person_id = s.person_id
			       ) SELECT 1 FROM above WHERE above.id = s.id)
			FROM sessions s WHERE s.id = $1`, req.Msg.Id).Scan(&out.ParentHere, &out.BeginsFamily)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, noSession(req.Msg.Id)
	}
	if err != nil {
		return nil, asConnect(err)
	}
	hidePlace(auth.CallerFrom(ctx), out.Session)
	trouble, err := h.Raw.Trouble(ctx, req.Msg.Id)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if trouble != nil {
		out.RawProblem = problemProto(*trouble)
		if !auth.CallerFrom(ctx).Founder { // where it is concerns who runs the server
			out.RawProblem = &prosav1.StorageProblem{SessionId: trouble.SessionID, Kind: trouble.Kind, AcceptedAt: whenProto(trouble.Accepted)}
		}
	}
	return connect.NewResponse(out), nil
}

func (h *SessionsHandler) Manifest(ctx context.Context, req *connect.Request[prosav1.ManifestRequest]) (*connect.Response[prosav1.ManifestResponse], error) {
	caller := auth.CallerFrom(ctx)
	limit := req.Msg.Limit
	if limit <= 0 {
		limit = 1000
	}
	if limit > 5000 {
		limit = 5000
	}
	if len(req.Msg.AskIds) > 0 {
		return h.takenByOthers(ctx, caller, req.Msg.AskIds)
	}

	held, err := h.Raw.Held(ctx, h.Pool)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	rows, err := h.Pool.Query(
		ctx, `
		SELECT s.id, s.raw_uri,
		       COALESCE(ss.last_hash, ''),
		       COALESCE(ss.last_synced_at, to_timestamp(0)),
		       COALESCE(ss.projection_version, 0),
		       s.organization_id <> $5
		FROM sessions s
		LEFT JOIN sync_state ss ON ss.session_id = s.id AND s.organization_id = $5
		WHERE s.person_id = $4 AND s.id > $2 AND s.device_id IN (
			SELECT other.id FROM devices d JOIN devices other ON other.machine_id = d.machine_id AND other.person_id = d.person_id
			WHERE d.id = $1
		)
		ORDER BY s.id ASC
		LIMIT $3
	`, caller.Device, req.Msg.AfterId, limit, caller.Person, caller.Organization,
	)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("manifest query: %w", err))
	}
	defer rows.Close()

	var lacking []string // the sessions whose files the device hears to send again
	out := &prosav1.ManifestResponse{}
	for rows.Next() {
		var (
			id, uri, hash string
			synced        time.Time
			version       int32
			away          bool
		)
		if err := rows.Scan(&id, &uri, &hash, &synced, &version, &away); err != nil {
			return nil, connect.NewError(connect.CodeInternal, err)
		}
		if !held(uri) {
			hash = "" // the device keeps its copy, and sends it again
		}
		if hash == "" && !away { // one that is elsewhere is not asked for
			lacking = append(lacking, id)
		}
		out.Entries = append(out.Entries, &prosav1.ManifestEntry{
			Id:                id,
			RawHash:           hash,
			LastSyncedAt:      timestamppb.New(synced),
			ProjectionVersion: version,
			Elsewhere:         away,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	// next_after_id is the last id on this page only when the page filled
	// to limit; if the caller got fewer rows, they've reached the end.
	if int32(len(out.Entries)) == limit && len(out.Entries) > 0 {
		out.NextAfterId = out.Entries[len(out.Entries)-1].Id
	}
	if !req.Msg.OnlyCompares {
		if err := h.Raw.Tell(ctx, lacking); err != nil {
			slog.WarnContext(ctx, "manifest: not noted what the device was told", "device", caller.Device, "err", err)
		}
	}
	return connect.NewResponse(out), nil
}

// takenByOthers names the sessions, of those a device has, that are here from
// another login. It cannot send them, and need not try. To ask tells it no more
// than to push one, which is refused.
func (h *SessionsHandler) takenByOthers(ctx context.Context, caller auth.Caller, ids []string) (*connect.Response[prosav1.ManifestResponse], error) {
	if len(ids) > 5000 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("more than 5000 ask_ids"))
	}
	entries, err := collect(ctx, h.Pool, func(row pgx.CollectableRow) (*prosav1.ManifestEntry, error) {
		e := &prosav1.ManifestEntry{Elsewhere: true}
		return e, row.Scan(&e.Id)
	}, `
		SELECT s.id
		FROM sessions s
		WHERE s.id = ANY($1) AND (s.person_id <> $2 OR s.organization_id <> $3)
		ORDER BY s.id`, ids, caller.Person, caller.Organization)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("manifest of others: %w", err))
	}
	return connect.NewResponse(&prosav1.ManifestResponse{Entries: entries}), nil
}

// ListChildren returns every session whose parent_session_id matches
// the request id, ordered started_at ASC so the panel can render them
// in spawn order.
func (h *SessionsHandler) ListChildren(ctx context.Context, req *connect.Request[prosav1.ListChildrenRequest]) (*connect.Response[prosav1.ListChildrenResponse], error) {
	if req.Msg.ParentId == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, missingFields("parent_id"))
	}

	out := &prosav1.ListChildrenResponse{}
	err := readAtOnce(ctx, h.Pool, nil, func(db auth.Reader) error {
		rows, err := db.Query(ctx, `
			SELECT `+sessionColumns+`
			FROM sessions s
			LEFT JOIN session_usage su ON su.session_id = s.id
			WHERE s.parent_session_id = $1
			  AND NOT EXISTS (SELECT 1 FROM sessions p WHERE p.id = $1 AND p.person_id <> s.person_id)
			ORDER BY s.started_at ASC`, req.Msg.ParentId)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			s, err := scanSessionRow(rows)
			if err != nil {
				return err
			}
			out.Sessions = append(out.Sessions, s)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if err := attachSessionKinds(ctx, db, out.Sessions); err != nil {
			return err
		}
		return attachSessionCosts(ctx, db, out.Sessions)
	})
	if err != nil {
		return nil, asConnect(err)
	}
	hidePlace(auth.CallerFrom(ctx), out.Sessions...)
	return connect.NewResponse(out), nil
}

func attachChildCounts(ctx context.Context, db auth.Reader, parents []*prosav1.Session) error {
	if len(parents) == 0 {
		return nil
	}
	ids := make([]string, len(parents))
	byID := make(map[string]*prosav1.Session, len(parents))
	for i, parent := range parents {
		ids[i] = parent.Id
		byID[parent.Id] = parent
	}
	rows, err := db.Query(ctx, `
		SELECT p.id, COUNT(*)
		FROM sessions s
		JOIN sessions p ON p.id = s.parent_session_id AND p.person_id = s.person_id
		WHERE p.id = ANY($1)
		GROUP BY p.id`, ids)
	if err != nil {
		return fmt.Errorf("count subagents: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var count int64
		if err := rows.Scan(&id, &count); err != nil {
			return err
		}
		byID[id].ChildCount = count
	}
	return rows.Err()
}

// attachSessionKinds batch-loads session_kinds for every session in the
// slice and assigns them onto Session.Kinds. One query (no per-row N+1);
// a no-op for an empty slice.
func attachSessionKinds(ctx context.Context, db auth.Reader, sessions []*prosav1.Session) error {
	if len(sessions) == 0 {
		return nil
	}
	ids := make([]string, len(sessions))
	for i, s := range sessions {
		ids[i] = s.Id
	}
	rows, err := db.Query(ctx,
		`SELECT session_id, kind FROM session_kinds WHERE session_id = ANY($1) ORDER BY session_id, kind`,
		ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	byID := make(map[string][]string, len(sessions))
	for rows.Next() {
		var id, kind string
		if err := rows.Scan(&id, &kind); err != nil {
			return err
		}
		byID[id] = append(byID[id], kind)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, s := range sessions {
		s.Kinds = byID[s.Id]
	}
	return nil
}

// turnWindow describes which slice of a session's chronological turn
// stream to return. A non-positive limit means "everything". tail
// anchors the window at the end of the stream; total (the session's
// full turn count) is what tail resolves against.
type turnWindow struct {
	limit  int32
	offset int64
	tail   bool
	total  int64
}

// resolve returns the effective (offset, limit) pair, or all=true when
// the window spans the whole stream.
func (w turnWindow) resolve() (offset, limit int64, all bool) {
	if w.limit <= 0 {
		return 0, 0, true
	}
	limit = int64(w.limit)
	if w.tail {
		offset = w.total - limit
	} else {
		offset = w.offset
	}
	if offset < 0 {
		offset = 0
	}
	return offset, limit, false
}

// selectTurnCounts returns the session's full turn count alongside the
// conversational subset (kind not in tool_result/operational — the
// panel's "turns" KPI definition).
func selectTurnCounts(ctx context.Context, db auth.Reader, sessionID string) (total, messages int64, err error) {
	err = db.QueryRow(
		ctx,
		`SELECT COUNT(*), COUNT(*) FILTER (WHERE kind NOT IN ('tool_result', 'operational'))
		 FROM turns WHERE session_id = $1`,
		sessionID,
	).Scan(&total, &messages)
	return total, messages, err
}

func selectTurns(ctx context.Context, db auth.Reader, sessionID string, window turnWindow) ([]*prosav1.Turn, error) {
	q := `SELECT role, content, ts, kind, tool_name FROM turns WHERE session_id = $1 ORDER BY ts ASC, id ASC`
	args := []any{sessionID}
	if offset, limit, all := window.resolve(); !all {
		q += ` OFFSET $2 LIMIT $3`
		args = append(args, offset, limit)
	}
	rows, err := db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*prosav1.Turn
	for rows.Next() {
		var (
			role, content, kind string
			ts                  time.Time
			toolName            *string
		)
		if err := rows.Scan(&role, &content, &ts, &kind, &toolName); err != nil {
			return nil, err
		}
		turn := &prosav1.Turn{
			Role:    role,
			Content: content,
			Ts:      timestamppb.New(ts),
			Kind:    kind,
		}
		if toolName != nil {
			turn.ToolName = *toolName
		}
		out = append(out, turn)
	}
	return out, rows.Err()
}

func selectTools(ctx context.Context, db auth.Reader, sessionID string) ([]*prosav1.ToolUsage, error) {
	rows, err := db.Query(
		ctx,
		`SELECT name, count FROM session_tools WHERE session_id = $1 ORDER BY count DESC, name ASC`,
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*prosav1.ToolUsage
	for rows.Next() {
		var (
			name  string
			count int32
		)
		if err := rows.Scan(&name, &count); err != nil {
			return nil, err
		}
		out = append(out, &prosav1.ToolUsage{Name: name, Count: count})
	}
	return out, rows.Err()
}
