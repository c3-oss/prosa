package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/c3-oss/prosa/pkg/session"
)

func replaceRequestsTx(ctx context.Context, tx *sql.Tx, sess session.Session) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM session_requests WHERE session_id = ?`, sess.ID); err != nil {
		return fmt.Errorf("clear requests for %s: %w", sess.ID, err)
	}
	if len(sess.Requests) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO session_requests(session_id, ordinal, payload) VALUES (?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("prepare requests for %s: %w", sess.ID, err)
	}
	defer stmt.Close()

	for i, request := range sess.Requests {
		payload, err := json.Marshal(request)
		if err != nil {
			return fmt.Errorf("encode request %d for %s: %w", i, sess.ID, err)
		}
		if _, err := stmt.ExecContext(ctx, sess.ID, i, string(payload)); err != nil {
			return fmt.Errorf("insert request %d for %s: %w", i, sess.ID, err)
		}
	}
	return nil
}

// dropCopiedRequestsTx leaves out the requests that another session has already: a
// forked Claude Code session begins with a copy of the transcript it came from. The usage
// of the session is what remains.
func dropCopiedRequestsTx(ctx context.Context, tx *sql.Tx, sess *session.Session) error {
	if sess.Agent != "claude-code" || len(sess.Requests) == 0 {
		return nil
	}
	// These rows are replaced anyway. Doing it before the reads below takes the write lock
	// first, because SQLite cannot upgrade a read that another process wrote after.
	if _, err := tx.ExecContext(ctx, `DELETE FROM session_requests WHERE session_id = ?`, sess.ID); err != nil {
		return fmt.Errorf("clear requests for %s: %w", sess.ID, err)
	}
	var own []session.RequestUsage
	var usage session.TokenUsage
	for batch := range slices.Chunk(sess.Requests, 500) {
		held, err := heldRequestsTx(ctx, tx, batch)
		if err != nil {
			return fmt.Errorf("find copied requests of %s: %w", sess.ID, err)
		}
		for _, request := range batch {
			if !held[keyOf(request)] {
				own = append(own, request)
				usage.Add(request.Usage)
			}
		}
	}
	if len(own) == len(sess.Requests) {
		return nil
	}
	sess.Requests, sess.Usage = own, nil
	if session.HasTokenUsage(&usage) {
		sess.Usage = &usage
	}
	if len(own) == 0 {
		sess.RequestCoverage = session.RequestCoverageNone
	}
	return nil
}

// requestKey has the time as well, which a copy keeps, because a proxy may give the same
// id to every answer.
type requestKey struct{ id, at string }

func keyOf(r session.RequestUsage) requestKey {
	key := requestKey{id: r.ID}
	if r.Timestamp != nil {
		key.at = r.Timestamp.Format(time.RFC3339Nano)
	}
	return key
}

func heldRequestsTx(ctx context.Context, tx *sql.Tx, requests []session.RequestUsage) (map[requestKey]bool, error) {
	ids := make([]any, len(requests))
	for i, request := range requests {
		ids[i] = request.ID
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT json_extract(payload, '$.ID'), COALESCE(json_extract(payload, '$.Timestamp'), '')
		FROM session_requests
		WHERE json_extract(payload, '$.ID') IN (?`+strings.Repeat(",?", len(ids)-1)+`)`, ids...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	held := map[requestKey]bool{}
	for rows.Next() {
		var key requestKey
		if err := rows.Scan(&key.id, &key.at); err != nil {
			return nil, err
		}
		held[key] = !strings.HasPrefix(key.id, "line:") // a position in the file, not an id
	}
	return held, rows.Err()
}

func attachRequests(ctx context.Context, db *sql.DB, list []session.Session) error {
	const batchSize = 500
	for start := 0; start < len(list); start += batchSize {
		end := min(start+batchSize, len(list))
		batch := list[start:end]
		args := make([]any, len(batch))
		byID := make(map[string]int, len(batch))
		for i := range batch {
			args[i] = batch[i].ID
			byID[batch[i].ID] = i
			batch[i].Requests = nil
		}
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")
		rows, err := db.QueryContext(ctx,
			`SELECT session_id, payload FROM session_requests WHERE session_id IN (`+placeholders+`) ORDER BY session_id, ordinal`,
			args...)
		if err != nil {
			return fmt.Errorf("query requests: %w", err)
		}
		for rows.Next() {
			var id, payload string
			if err := rows.Scan(&id, &payload); err != nil {
				rows.Close()
				return fmt.Errorf("scan request: %w", err)
			}
			var request session.RequestUsage
			if err := json.Unmarshal([]byte(payload), &request); err != nil {
				rows.Close()
				return fmt.Errorf("decode request for %s: %w", id, err)
			}
			i := byID[id]
			batch[i].Requests = append(batch[i].Requests, request)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("read requests: %w", err)
		}
	}
	return nil
}
