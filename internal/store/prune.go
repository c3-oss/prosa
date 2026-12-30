package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// RecordPushed marks the server-confirmed push state for a session. Plain
// UPDATE, not upsert: the sync_state row is created by WriteSession, so a
// missing row means the session was never imported and there is nothing to
// mark. An empty remoteURI keeps the previously recorded one (the server
// omits raw_uri on idempotent skips).
func (s *Store) RecordPushed(ctx context.Context, sessionID, pushedHash, remoteURI string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE sync_state SET
			pushed_at   = ?,
			pushed_hash = ?,
			remote_uri  = COALESCE(NULLIF(?, ''), remote_uri)
		WHERE session_id = ?
	`, formatTime(time.Now()), pushedHash, remoteURI, sessionID)
	if err != nil {
		return fmt.Errorf("record pushed %s: %w", sessionID, err)
	}
	return nil
}

// ForgetPushed takes back the push state of a hash that the server does not have anymore.
func (s *Store) ForgetPushed(ctx context.Context, sessionID, hash string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE sync_state SET pushed_at = NULL, pushed_hash = NULL
		WHERE session_id = ? AND pushed_hash = ?
	`, sessionID, hash)
	if err != nil {
		return fmt.Errorf("forget pushed %s: %w", sessionID, err)
	}
	return nil
}

// PushedBackfill is one manifest-confirmed push to record locally.
// At is when the server says it stored the raw, not when this process
// noticed. The sync advisory hides pushes younger than a week, so stamping
// a historical backfill with time.Now would hide the whole backlog.
type PushedBackfill struct {
	Hash string
	At   time.Time
}

// RecordPushedBatch backfills pushed state for sessions the server manifest
// confirmed holding. One transaction; remote_uri is left untouched (the
// manifest does not carry it).
func (s *Store) RecordPushedBatch(ctx context.Context, stamps map[string]PushedBackfill) error {
	if len(stamps) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for id, stamp := range stamps {
		at := stamp.At
		if at.IsZero() {
			at = time.Unix(0, 0)
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE sync_state SET pushed_at = ?, pushed_hash = ?
			WHERE session_id = ?
		`, formatTime(at), stamp.Hash, id); err != nil {
			return fmt.Errorf("record pushed %s: %w", id, err)
		}
	}
	return tx.Commit()
}

// PruneCandidate is one session eligible for local raw pruning: pushed to
// the server with the current raw_hash, not yet pruned, and inactive for
// longer than the caller's cutoff.
type PruneCandidate struct {
	ID             string
	Agent          string
	RawPath        string
	RawHash        string
	RawSize        int64
	LastActivityAt time.Time
	// ProjectionVersion is the projection the local row was imported at.
	ProjectionVersion int
}

// PruneScope narrows a prune. An empty field does not filter.
type PruneScope struct {
	Agent, Profile string
	Project        string // as SessionFilter.ProjectMatch
}

func (p PruneScope) where(args []any) (string, []any) {
	var conds []string
	if p.Agent != "" {
		conds, args = append(conds, "s.agent = ?"), append(args, p.Agent)
	}
	if p.Profile != "" {
		conds, args = append(conds, "s.profile = ?"), append(args, p.Profile)
	}
	if p.Project != "" {
		conds, args = applyProjectMatch(conds, args, p.Project)
	}
	if len(conds) == 0 {
		return "", args
	}
	return " AND " + strings.Join(conds, " AND "), args
}

// ListPruneCandidates returns prunable sessions for a device: not pruned,
// server-confirmed push of the current raw_hash, and last activity before
// the cutoff. Ordered oldest activity first; limit <= 0 returns all.
func (s *Store) ListPruneCandidates(ctx context.Context, deviceID string, before time.Time, scope PruneScope, limit int) ([]PruneCandidate, error) {
	where, args := scope.where([]any{deviceID, formatTime(before)})
	q := `
		SELECT s.id, s.agent, s.raw_path, s.raw_hash, s.raw_size, s.last_activity_at, s.projection_version
		FROM sessions s
		JOIN sync_state ss ON ss.session_id = s.id
		WHERE s.device_id = ?
		  AND s.pruned_at IS NULL
		  AND ss.pushed_hash = s.raw_hash
		  AND s.last_activity_at < ?` + where + `
		ORDER BY s.last_activity_at ASC`
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PruneCandidate
	for rows.Next() {
		var (
			c       PruneCandidate
			lastAct string
		)
		if err := rows.Scan(&c.ID, &c.Agent, &c.RawPath, &c.RawHash, &c.RawSize, &lastAct, &c.ProjectionVersion); err != nil {
			return nil, err
		}
		if t, ok := parseTime(lastAct); ok {
			c.LastActivityAt = t
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// DiskSession is a session as `prosa disk` looks at it: where its raw copy is, and
// whether the server has the same bytes.
type DiskSession struct {
	PruneCandidate
	Profile    string
	ParentID   string
	PushedHash string
	Pruned     bool
}

// Synced reports whether the server confirmed the current bytes of the session.
func (d DiskSession) Synced() bool { return d.RawHash != "" && d.PushedHash == d.RawHash }

// ListDiskSessions returns every session in the store, those with a pruned copy too.
func (s *Store) ListDiskSessions(ctx context.Context) ([]DiskSession, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT s.id, s.agent, s.raw_path, s.raw_hash, s.raw_size, s.last_activity_at, s.projection_version,
		       s.profile, COALESCE(s.parent_session_id, ''), COALESCE(ss.pushed_hash, ''), s.pruned_at IS NOT NULL
		FROM sessions s
		LEFT JOIN sync_state ss ON ss.session_id = s.id
		ORDER BY s.id`)
	if err != nil {
		return nil, fmt.Errorf("list sessions on disk: %w", err)
	}
	defer rows.Close()
	var out []DiskSession
	for rows.Next() {
		var (
			d       DiskSession
			lastAct string
		)
		if err := rows.Scan(&d.ID, &d.Agent, &d.RawPath, &d.RawHash, &d.RawSize, &lastAct, &d.ProjectionVersion,
			&d.Profile, &d.ParentID, &d.PushedHash, &d.Pruned); err != nil {
			return nil, fmt.Errorf("list sessions on disk: %w", err)
		}
		if t, ok := parseTime(lastAct); ok {
			d.LastActivityAt = t
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// CountOldUnconfirmed counts sessions on deviceID that are inactive before
// the cutoff, not pruned, and not confirmed: pushed_hash is NULL or differs
// from raw_hash. ListPruneCandidates leaves these rows out.
func (s *Store) CountOldUnconfirmed(ctx context.Context, deviceID string, before time.Time, scope PruneScope) (int, error) {
	where, args := scope.where([]any{deviceID, formatTime(before)})
	var n int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM sessions s
		JOIN sync_state ss ON ss.session_id = s.id
		WHERE s.device_id = ?
		  AND s.pruned_at IS NULL
		  AND s.last_activity_at < ?
		  AND (ss.pushed_hash IS NULL OR ss.pushed_hash != s.raw_hash)`+where, args...).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count unconfirmed sessions: %w", err)
	}
	return n, nil
}

// MarkPruned flips a session to pruned, guarded by the raw hash observed at
// candidate time and by not being pruned already. Returns false when the
// guard failed (raw changed or a concurrent prune won) — the caller must
// then leave the file alone.
func (s *Store) MarkPruned(ctx context.Context, sessionID, rawHash string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE sessions SET pruned_at = ?
		WHERE id = ? AND raw_hash = ? AND pruned_at IS NULL
	`, formatTime(time.Now()), sessionID, rawHash)
	if err != nil {
		return false, fmt.Errorf("mark pruned %s: %w", sessionID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ClearPruned reverts MarkPruned when the raw file deletion failed and the
// local copy is still intact.
func (s *Store) ClearPruned(ctx context.Context, sessionID string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET pruned_at = NULL WHERE id = ?`, sessionID)
	if err != nil {
		return fmt.Errorf("clear pruned %s: %w", sessionID, err)
	}
	return nil
}

// PruneAdvisory counts prunable sessions and their raw bytes for the sync
// summary: not pruned, pushed hash matches, pushed before pushedBefore, and
// last activity before before. Purely local, so the advisory also works
// offline.
func (s *Store) PruneAdvisory(ctx context.Context, deviceID string, before, pushedBefore time.Time) (int, int64, error) {
	var (
		count int
		bytes int64
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(SUM(s.raw_size), 0)
		FROM sessions s
		JOIN sync_state ss ON ss.session_id = s.id
		WHERE s.device_id = ?
		  AND s.pruned_at IS NULL
		  AND ss.pushed_hash = s.raw_hash
		  AND ss.pushed_at < ?
		  AND s.last_activity_at < ?
	`, deviceID, formatTime(pushedBefore), formatTime(before)).Scan(&count, &bytes)
	if err != nil {
		return 0, 0, fmt.Errorf("prune advisory: %w", err)
	}
	return count, bytes, nil
}
