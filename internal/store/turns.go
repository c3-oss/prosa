package store

import (
	"context"
	"database/sql"
	"fmt"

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

	// Direct Exec rather than a prepared statement: most sessions have well
	// under a hundred turns, so the prepare cost isn't amortized on the sync
	// hot path, and it avoids a stmt.Close() whose error could interact with
	// the deferred rollback/commit.
	for i, t := range turns {
		kind := t.Kind
		if kind == "" {
			kind = session.KindMessage
		}
		var toolName any
		if t.ToolName != "" {
			toolName = t.ToolName
		}
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO turns(session_id, role, content, ts, kind, tool_name) VALUES (?, ?, ?, ?, ?, ?)`,
			sessionID, t.Role, t.Content, formatTime(t.Timestamp), kind, toolName,
		); err != nil {
			return fmt.Errorf("insert turn %d for %s: %w", i, sessionID, err)
		}
	}

	return nil
}

// GetTurns returns every turn for sessionID in insertion (ts) order.
// Used by the push pipeline to mirror the local store onto the server,
// and by show to render the human view.
func (s *Store) GetTurns(ctx context.Context, sessionID string) ([]session.Turn, error) {
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT role, content, ts, kind, tool_name FROM turns WHERE session_id = ? ORDER BY ts ASC, id ASC`,
		sessionID,
	)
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
		if err := rows.Scan(&t.Role, &t.Content, &ts, &t.Kind, &toolName); err != nil {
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

// NumberHits fills in the Turn of every hit: the place of its turn in GetTurns, from 1.
func (s *Store) NumberHits(ctx context.Context, hits []SearchHit) error {
	for i := range hits {
		err := s.db.QueryRowContext(ctx, `
			SELECT count(*) FROM turns hit
			JOIN turns t ON t.session_id = hit.session_id AND (t.ts < hit.ts OR (t.ts = hit.ts AND t.id <= hit.id))
			WHERE hit.id = ?`, hits[i].TurnID).Scan(&hits[i].Turn)
		if err != nil {
			return fmt.Errorf("number of turn %d: %w", hits[i].TurnID, err)
		}
	}
	return nil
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
