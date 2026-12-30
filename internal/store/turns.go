package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/c3-oss/prosa/pkg/session"
)

// InsertTurns replaces the turn set for a session in one transaction.
// Old rows are deleted first to keep re-imports idempotent. The FTS5
// virtual table is kept in sync by the AFTER INSERT / AFTER DELETE
// triggers defined in the migration; kind and tool_name live on the
// base table and are joined into search results when needed.
//
// Empty Turn.Kind defaults to "message" so importers that haven't
// learned the new shape yet still insert valid rows.
func (s *Store) InsertTurns(ctx context.Context, sessionID string, turns []session.Turn) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := insertTurnsTx(ctx, tx, sessionID, turns); err != nil {
		return err
	}
	return tx.Commit()
}

// insertTurnsTx replaces the turn set for a session inside an existing
// transaction. InsertTurns wraps it in its own tx; WriteSession reuses it
// so the session row, turns, and sync_state all commit together.
func insertTurnsTx(ctx context.Context, tx *sql.Tx, sessionID string, turns []session.Turn) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM turns WHERE session_id = ?`, sessionID); err != nil {
		return fmt.Errorf("delete prior turns for %s: %w", sessionID, err)
	}

	if len(turns) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO turns(session_id, role, content, ts, kind, tool_name) VALUES (?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("prepare turns for %s: %w", sessionID, err)
	}
	defer stmt.Close()

	for i, t := range turns {
		kind := t.Kind
		if kind == "" {
			kind = session.KindMessage
		}
		var toolName any
		if t.ToolName != "" {
			toolName = t.ToolName
		}
		if _, err := stmt.ExecContext(ctx, sessionID, t.Role, t.Content, formatTime(t.Timestamp), kind, toolName); err != nil {
			return fmt.Errorf("insert turn %d for %s: %w", i, sessionID, err)
		}
	}

	return nil
}

// GetTurns returns every turn for sessionID in insertion (ts) order.
// Used by the push pipeline to mirror the local store onto the server,
// and by show to render the human view.
func (s *Store) GetTurns(ctx context.Context, sessionID string) ([]session.Turn, error) {
	return s.queryTurns(ctx, sessionID,
		`SELECT 0, role, content, ts, kind, tool_name FROM turns WHERE session_id = ? ORDER BY ts ASC, id ASC`)
}

// GetTurnsAround reads a search hit and up to radius neighbors on each side.
func (s *Store) GetTurnsAround(ctx context.Context, sessionID string, turnID int64, radius int) ([]session.Turn, error) {
	if turnID <= 0 || radius < 0 {
		return nil, fmt.Errorf("invalid turn window")
	}
	// Seek both ways from the same anchor, reading bodies only for the selected IDs.
	turns, err := s.queryTurns(ctx, sessionID, `
		WITH anchor AS (
			SELECT ts, id FROM turns WHERE session_id = ?1 AND id = ?2
		), earlier AS (
			SELECT id FROM turns WHERE session_id = ?1 AND (ts, id) < (SELECT ts, id FROM anchor)
			ORDER BY ts DESC, id DESC LIMIT ?3
		), later AS (
			SELECT id FROM turns WHERE session_id = ?1 AND (ts, id) > (SELECT ts, id FROM anchor)
			ORDER BY ts, id LIMIT ?3
		)
		SELECT id, role, content, ts, kind, tool_name FROM turns
		WHERE id IN (SELECT id FROM earlier UNION ALL SELECT id FROM anchor UNION ALL SELECT id FROM later)
		ORDER BY ts, id`, turnID, radius)
	if err == nil && len(turns) == 0 {
		return nil, sql.ErrNoRows
	}
	return turns, err
}

func (s *Store) queryTurns(ctx context.Context, sessionID, query string, args ...any) ([]session.Turn, error) {
	rows, err := s.db.QueryContext(ctx, query, append([]any{sessionID}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("query turns %s: %w", sessionID, err)
	}
	defer func() { _ = rows.Close() }()

	var out []session.Turn
	for rows.Next() {
		var (
			t        session.Turn
			ts       string
			toolName sql.NullString
		)
		if err := rows.Scan(&t.ID, &t.Role, &t.Content, &ts, &t.Kind, &toolName); err != nil {
			return nil, fmt.Errorf("scan turn: %w", err)
		}
		if tt, ok := parseTime(ts); ok {
			t.Timestamp = tt
		}
		if toolName.Valid {
			t.ToolName = toolName.String
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// TimelineTools keeps the three most-used named tools per session for the terminal.
func (s *Store) TimelineTools(ctx context.Context, list []session.Session) (map[string][]session.ToolUsage, error) {
	byID := make(map[string][]session.ToolUsage, len(list))
	for batch := range slices.Chunk(list, 500) {
		args := make([]any, len(batch))
		for i := range batch {
			args[i] = batch[i].ID
		}
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")
		rows, err := s.db.QueryContext(ctx, `
			SELECT session_id, name, count FROM session_tools
			WHERE session_id IN (`+placeholders+`) AND name <> ''
			ORDER BY session_id, count DESC, name ASC`, args...)
		if err != nil {
			return nil, fmt.Errorf("query timeline tools: %w", err)
		}
		for rows.Next() {
			var id string
			var tool session.ToolUsage
			if err := rows.Scan(&id, &tool.Name, &tool.Count); err != nil {
				rows.Close()
				return nil, fmt.Errorf("scan timeline tool: %w", err)
			}
			if len(byID[id]) < 3 {
				byID[id] = append(byID[id], tool)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return byID, nil
}

// GetSessionTools returns the (name, count) tool-usage rows for sessionID.
func (s *Store) GetSessionTools(ctx context.Context, sessionID string) ([]session.ToolUsage, error) {
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT name, count FROM session_tools WHERE session_id = ? ORDER BY count DESC, name ASC`,
		sessionID,
	)
	if err != nil {
		return nil, fmt.Errorf("query session_tools %s: %w", sessionID, err)
	}
	defer func() { _ = rows.Close() }()

	var out []session.ToolUsage
	for rows.Next() {
		var t session.ToolUsage
		if err := rows.Scan(&t.Name, &t.Count); err != nil {
			return nil, fmt.Errorf("scan tool: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
