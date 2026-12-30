package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/sessiontext"
	"github.com/c3-oss/prosa/pkg/session"
)

// escapeLikePattern escapes the SQLite LIKE meta-characters % and _
// in a literal prefix so a value like "foo_bar" matches verbatim.
// Uses backslash as the escape character (callers must append the
// "%" wildcard themselves).
func escapeLikePattern(s string) string {
	r := strings.NewReplacer(
		`\`, `\\`,
		`%`, `\%`,
		`_`, `\_`,
	)
	return r.Replace(s)
}

// UpsertSession writes (or replaces) a session row plus its normalized
// session_tools rows in a single transaction. Existing session_tools rows
// for the same session id are deleted first so the post-condition matches
// the input slice exactly.
func (s *Store) UpsertSession(ctx context.Context, sess session.Session, tools []session.ToolUsage) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := upsertSessionTx(ctx, tx, sess, tools); err != nil {
		return err
	}
	return tx.Commit()
}

// upsertSessionTx writes the session row, session_usage, and session_tools
// inside an existing transaction. UpsertSession wraps it in its own tx;
// WriteSession reuses it so the whole projection commits atomically.
func upsertSessionTx(ctx context.Context, tx *sql.Tx, sess session.Session, tools []session.ToolUsage) error {
	if sess.RequestCoverage == "" {
		sess.RequestCoverage = session.RequestCoverageNone
	}
	if sess.ProjectionVersion == 0 {
		sess.ProjectionVersion = session.ProjectionVersion
	}
	if _, err := tx.ExecContext(
		ctx, `
		INSERT INTO sessions (
			id, agent, device_id, project_path,
			project_remote, project_marker,
			started_at, last_activity_at,
			first_prompt, model,
			raw_path, raw_hash, raw_size,
			parent_session_id, profile, request_coverage, projection_version
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			agent             = excluded.agent,
			device_id         = excluded.device_id,
			project_path      = excluded.project_path,
			project_remote    = excluded.project_remote,
			project_marker    = excluded.project_marker,
			started_at        = excluded.started_at,
			last_activity_at  = excluded.last_activity_at,
			first_prompt      = excluded.first_prompt,
			model             = excluded.model,
			raw_path          = excluded.raw_path,
			raw_hash          = excluded.raw_hash,
			raw_size          = excluded.raw_size,
			parent_session_id = excluded.parent_session_id,
			profile           = excluded.profile,
			request_coverage  = excluded.request_coverage,
			projection_version = excluded.projection_version,
			pruned_at         = NULL
	`,
		sess.ID, sess.Agent, sess.DeviceID, nullableString(sess.ProjectPath),
		nullableString(sess.ProjectRemote), nullableString(sess.ProjectMarker),
		formatTime(sess.StartedAt), formatTime(sess.LastActivityAt),
		nullableString(sess.FirstPrompt), nullableString(sess.Model),
		sess.RawPath, sess.RawHash, sess.RawSize,
		nullableString(sess.ParentSessionID), session.ProfileOrDefault(sess.Profile),
		sess.RequestCoverage, sess.ProjectionVersion,
	); err != nil {
		return fmt.Errorf("upsert session %s: %w", sess.ID, err)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM session_tools WHERE session_id = ?`, sess.ID); err != nil {
		return fmt.Errorf("clear session_tools %s: %w", sess.ID, err)
	}

	if sess.Usage == nil {
		if _, err := tx.ExecContext(ctx, `DELETE FROM session_usage WHERE session_id = ?`, sess.ID); err != nil {
			return fmt.Errorf("clear session_usage %s: %w", sess.ID, err)
		}
	} else if _, err := tx.ExecContext(
		ctx, `
		INSERT INTO session_usage (
			session_id, total_tokens, input_tokens, output_tokens,
			cached_tokens, cache_read_tokens, cache_creation_tokens
		) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id) DO UPDATE SET
			total_tokens          = excluded.total_tokens,
			input_tokens          = excluded.input_tokens,
			output_tokens         = excluded.output_tokens,
			cached_tokens         = excluded.cached_tokens,
			cache_read_tokens     = excluded.cache_read_tokens,
			cache_creation_tokens = excluded.cache_creation_tokens
	`, sess.ID,
		sess.Usage.TotalTokens, sess.Usage.InputTokens, sess.Usage.OutputTokens,
		sess.Usage.CachedTokens, sess.Usage.CacheReadTokens, sess.Usage.CacheCreationTokens,
	); err != nil {
		return fmt.Errorf("upsert session_usage %s: %w", sess.ID, err)
	}
	if err := replaceRequestsTx(ctx, tx, sess); err != nil {
		return err
	}

	// Direct Exec rather than a prepared statement: tool counts are a
	// handful of rows per session, so the prepare cost isn't amortized, and
	// it avoids a stmt.Close() whose error could interact with the deferred
	// rollback/commit.
	for _, t := range tools {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO session_tools(session_id, name, count) VALUES (?, ?, ?)`,
			sess.ID, t.Name, t.Count,
		); err != nil {
			return fmt.Errorf("insert session_tools(%s,%s): %w", sess.ID, t.Name, err)
		}
	}

	// session_kinds mirrors session_tools: delete-then-insert so the
	// post-condition matches sess.Kinds exactly. The orchestrator kind is
	// edge-dependent and reconciled separately (RefreshOrchestratorKinds).
	if _, err := tx.ExecContext(ctx, `DELETE FROM session_kinds WHERE session_id = ?`, sess.ID); err != nil {
		return fmt.Errorf("clear session_kinds %s: %w", sess.ID, err)
	}
	for _, k := range sess.Kinds {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO session_kinds(session_id, kind) VALUES (?, ?)`,
			sess.ID, k,
		); err != nil {
			return fmt.Errorf("insert session_kinds(%s,%s): %w", sess.ID, k, err)
		}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM session_refs WHERE session_id = ?`, sess.ID); err != nil {
		return fmt.Errorf("clear session_refs %s: %w", sess.ID, err)
	}
	for _, group := range []struct {
		kind string
		refs []string
	}{{"branch", sess.Branches}, {"pr", sess.PullRequests}} {
		for _, ref := range group.refs {
			if _, err := tx.ExecContext(ctx, `INSERT INTO session_refs(session_id, kind, ref) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, sess.ID, group.kind, ref); err != nil {
				return fmt.Errorf("insert session_refs %s: %w", sess.ID, err)
			}
		}
	}
	return nil
}

// SessionFilter narrows ListSessions and Search. Since/Until are
// required; the pointer fields are optional and combine with AND
// semantics. ProjectExact is the cwd-anchored auto-filter (exact
// equality on project_path); ProjectMatch is substring (used by the
// --project flag) and ORs across project_path / project_remote /
// project_marker so `--project movaincentivo` finds sessions stored
// under any of the three columns. Agent matches the canonical agent
// string ("claude-code" | "codex"). DeviceName matches against
// sessions.device_id or devices.friendly_name. Limit > 0 caps the returned rows.
type SessionFilter struct {
	Since, Until time.Time
	ProjectExact *string // exact match on sessions.project_path
	// ProjectMatch is the substring filter from --project. It matches when
	// any of project_path / project_remote / project_marker contains the
	// value as a substring, so the leading wildcard can defeat the project
	// indexes. Prefer the exact fields when the caller has a full path,
	// remote, or marker.
	ProjectMatch *string
	// ProjectRemote matches sessions.project_remote exactly. Used by
	// the git-remote-anchored auto-detect (INTENT §5 step 1).
	ProjectRemote *string
	// ProjectMarker matches sessions.project_marker exactly. Used by
	// the .prosa.yaml-anchored auto-detect (INTENT §5 step 2).
	ProjectMarker *string
	Agent         *string
	DeviceName    *string
	// Profile matches sessions.profile exactly. Drives the --profile filter.
	Profile *string
	// Kinds restricts results to sessions carrying at least one of the
	// listed session_kinds (OR semantics). Empty means no kind filter.
	Kinds               []string
	Branch, PullRequest string
	// NativeSessions maps native IDs to agent names in JSON, scoped to NativeDevice.
	// An empty object matches nothing. An empty string disables this filter.
	NativeSessions, NativeDevice string
	// Limit caps the number of rows returned. 0 means no limit.
	Limit int
}

// applyProjectMatch appends the OR-chain WHERE fragment for a ProjectMatch
// filter. Centralized so ListSessions and Search stay in lockstep; exact
// identity filters remain indexable.
func applyProjectMatch(conds []string, args []any, match string) ([]string, []any) {
	conds = append(conds, `(s.project_path LIKE ? ESCAPE '\' OR s.project_remote LIKE ? ESCAPE '\' OR s.project_marker LIKE ? ESCAPE '\')`)
	pattern := "%" + escapeLikePattern(match) + "%"
	args = append(args, pattern, pattern, pattern)
	return conds, args
}

// applyKindsFilter appends an EXISTS subquery restricting results to
// sessions carrying at least one of kinds. EXISTS (not a JOIN) keeps the
// row count stable, so it composes cleanly with the FTS join and LIMIT.
func applyKindsFilter(conds []string, args []any, kinds []string) ([]string, []any) {
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(kinds)), ",")
	conds = append(conds,
		"EXISTS (SELECT 1 FROM session_kinds sk WHERE sk.session_id = s.id AND sk.kind IN ("+placeholders+"))")
	for _, k := range kinds {
		args = append(args, k)
	}
	return conds, args
}

func applyRefFilters(conds []string, args []any, f SessionFilter) ([]string, []any) {
	if f.NativeSessions != "" {
		conds = append(conds, "s.device_id = ? AND (s.id, s.agent) IN (SELECT key, value FROM json_each(?))")
		args = append(args, f.NativeDevice, f.NativeSessions)
	}
	if f.Branch != "" {
		conds = append(conds, "s.id IN (SELECT session_id FROM session_refs WHERE kind = 'branch' AND ref = ?)")
		args = append(args, f.Branch)
	}
	if f.PullRequest != "" {
		conds = append(conds, "s.id IN (SELECT session_id FROM session_refs WHERE kind = 'pr' AND ref = ?)")
		args = append(args, strings.ToLower(f.PullRequest))
	}
	return conds, args
}

// attachSessionMetadata loads kinds and Git references in the same bounded batches.
func attachSessionMetadata(ctx context.Context, db *sql.DB, list []session.Session) error {
	const batchSize = 500
	for start := 0; start < len(list); start += batchSize {
		end := min(start+batchSize, len(list))
		batch := list[start:end]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")
		args := make([]any, len(batch))
		byID := make(map[string]*session.Session, len(batch))
		for i := range batch {
			args[i] = batch[i].ID
			byID[batch[i].ID] = &batch[i]
		}
		rows, err := db.QueryContext(ctx,
			`SELECT session_id, 'kind', kind FROM session_kinds WHERE session_id IN (`+placeholders+`)
			 UNION ALL
			 SELECT session_id, kind, ref FROM session_refs WHERE session_id IN (`+placeholders+`)
			 ORDER BY 1, 2, 3`,
			append(args, args...)...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, kind, value string
			if err := rows.Scan(&id, &kind, &value); err != nil {
				rows.Close()
				return err
			}
			sess := byID[id]
			switch kind {
			case "kind":
				sess.Kinds = append(sess.Kinds, value)
			case "branch":
				sess.Branches = append(sess.Branches, value)
			case "pr":
				sess.PullRequests = append(sess.PullRequests, value)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

// ListSessionsByRange is a thin convenience wrapper preserving the cut-1
// signature for callers that don't need the additional filter dimensions.
func (s *Store) ListSessionsByRange(ctx context.Context, since, until time.Time) ([]session.Session, error) {
	return s.ListSessions(ctx, SessionFilter{Since: since, Until: until})
}

// ListSessions includes per-request usage for cost calculations.
func (s *Store) ListSessions(ctx context.Context, f SessionFilter) ([]session.Session, error) {
	list, err := s.ListSessionSummaries(ctx, f)
	if err != nil {
		return nil, err
	}
	if err := attachRequests(ctx, s.db, list); err != nil {
		return nil, err
	}
	return list, nil
}

// clauses keeps the search, count and timeline filters in sync. Sessions are aliased as s.
func (f SessionFilter) clauses() (join, where string, args []any) {
	conds := []string{"s.started_at >= ?", "s.started_at <= ?"}
	args = []any{formatTime(f.Since), formatTime(f.Until)}

	if f.ProjectExact != nil {
		conds = append(conds, "s.project_path = ?")
		args = append(args, *f.ProjectExact)
	}
	if f.ProjectMatch != nil {
		conds, args = applyProjectMatch(conds, args, *f.ProjectMatch)
	}
	if f.ProjectRemote != nil {
		conds = append(conds, "s.project_remote = ?")
		args = append(args, *f.ProjectRemote)
	}
	if f.ProjectMarker != nil {
		conds = append(conds, "s.project_marker = ?")
		args = append(args, *f.ProjectMarker)
	}
	if f.Agent != nil {
		conds = append(conds, "s.agent = ?")
		args = append(args, *f.Agent)
	}
	if f.Profile != nil {
		conds = append(conds, "s.profile = ?")
		args = append(args, *f.Profile)
	}
	conds, args = applyRefFilters(conds, args, f)
	if len(f.Kinds) > 0 {
		conds, args = applyKindsFilter(conds, args, f.Kinds)
	}

	if f.DeviceName != nil {
		join = " JOIN devices d ON d.id = s.device_id"
		conds = append(conds, "(s.device_id = ? OR d.friendly_name = ?)")
		args = append(args, *f.DeviceName, *f.DeviceName)
	}

	return join, strings.Join(conds, " AND "), args
}

// CountSessions counts the sessions in scope before applying any result limit.
func (s *Store) CountSessions(ctx context.Context, f SessionFilter) (int, error) {
	join, where, args := f.clauses()
	var count int
	err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM sessions s"+join+" WHERE "+where, args...).Scan(&count)
	return count, err
}

// ListSessionSummaries returns session metadata, aggregate usage and kinds, newest first.
func (s *Store) ListSessionSummaries(ctx context.Context, f SessionFilter) ([]session.Session, error) {
	join, where, args := f.clauses()
	query := `
		SELECT s.id, s.agent, s.device_id, s.project_path,
		       s.project_remote, s.project_marker,
		       s.started_at, s.last_activity_at,
		       s.first_prompt, s.model,
		       s.raw_path, s.raw_hash, s.raw_size,
		       s.parent_session_id, s.profile, s.pruned_at,
		       s.request_coverage, s.projection_version,
		       su.session_id, su.total_tokens, su.input_tokens, su.output_tokens,
		       su.cached_tokens, su.cache_read_tokens, su.cache_creation_tokens
		FROM sessions s
		LEFT JOIN session_usage su ON su.session_id = s.id` + join + `
		WHERE ` + where + `
		ORDER BY s.started_at DESC
	`
	if f.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, f.Limit)
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list, err := scanSessions(rows)
	if err != nil {
		return nil, err
	}
	if err := attachSessionMetadata(ctx, s.db, list); err != nil {
		return nil, err
	}
	return list, nil
}

// DistinctProjectPaths returns every non-null project_path stored. Used
// by the CLI to drive auto-detection of the current project from cwd.
func (s *Store) DistinctProjectPaths(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT DISTINCT project_path FROM sessions WHERE project_path IS NOT NULL AND project_path != ''`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ProjectRemoteExists reports whether at least one session has a
// project_remote equal to url. Used by DetectProject to confirm the
// store already knows the current cwd's remote before asking the
// timeline to scope by it.
func (s *Store) ProjectRemoteExists(ctx context.Context, url string) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM sessions WHERE project_remote = ? LIMIT 1`,
		url,
	).Scan(&n); err != nil {
		return false, fmt.Errorf("count project_remote: %w", err)
	}
	return n > 0, nil
}

// ProjectMarkerExists reports whether at least one session has a
// project_marker equal to name. Same role as ProjectRemoteExists but
// for the .prosa.yaml-anchored identity.
func (s *Store) ProjectMarkerExists(ctx context.Context, name string) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM sessions WHERE project_marker = ? LIMIT 1`,
		name,
	).Scan(&n); err != nil {
		return false, fmt.Errorf("count project_marker: %w", err)
	}
	return n > 0, nil
}

// ListChildren returns every session whose parent_session_id matches
// parentID, ordered started_at ascending so the panel can show them
// in the order they were spawned. Empty parentID returns an empty
// slice (callers shouldn't ask for "children of nothing").
func (s *Store) ListChildren(ctx context.Context, parentID string) ([]session.Session, error) {
	if parentID == "" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT s.id, s.agent, s.device_id, s.project_path,
		       s.project_remote, s.project_marker,
		       s.started_at, s.last_activity_at,
		       s.first_prompt, s.model,
		       s.raw_path, s.raw_hash, s.raw_size,
		       s.parent_session_id, s.profile, s.pruned_at,
		       s.request_coverage, s.projection_version,
		       su.session_id, su.total_tokens, su.input_tokens, su.output_tokens,
		       su.cached_tokens, su.cache_read_tokens, su.cache_creation_tokens
		FROM sessions s
		LEFT JOIN session_usage su ON su.session_id = s.id
		WHERE s.parent_session_id = ?
		ORDER BY s.started_at ASC
	`, parentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list, err := scanSessions(rows)
	if err != nil {
		return nil, err
	}
	if err := attachSessionMetadata(ctx, s.db, list); err != nil {
		return nil, err
	}
	if err := attachRequests(ctx, s.db, list); err != nil {
		return nil, err
	}
	return list, nil
}

// GetSession returns a single session by id, or sql.ErrNoRows if missing.
func (s *Store) GetSession(ctx context.Context, id string) (session.Session, error) {
	return s.getSession(ctx, id, true)
}

// GetSessionSummary includes aggregate usage and kinds, but skips per-request usage.
func (s *Store) GetSessionSummary(ctx context.Context, id string) (session.Session, error) {
	return s.getSession(ctx, id, false)
}

func (s *Store) getSession(ctx context.Context, id string, withRequests bool) (session.Session, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT s.id, s.agent, s.device_id, s.project_path,
		       s.project_remote, s.project_marker,
		       s.started_at, s.last_activity_at,
		       s.first_prompt, s.model,
		       s.raw_path, s.raw_hash, s.raw_size,
		       s.parent_session_id, s.profile, s.pruned_at,
		       s.request_coverage, s.projection_version,
		       su.session_id, su.total_tokens, su.input_tokens, su.output_tokens,
		       su.cached_tokens, su.cache_read_tokens, su.cache_creation_tokens
		FROM sessions s
		LEFT JOIN session_usage su ON su.session_id = s.id
		WHERE s.id = ?
	`, id)
	if err != nil {
		return session.Session{}, err
	}
	defer rows.Close()
	list, err := scanSessions(rows)
	if err != nil {
		return session.Session{}, err
	}
	if len(list) == 0 {
		return session.Session{}, sql.ErrNoRows
	}
	if err := attachSessionMetadata(ctx, s.db, list); err != nil {
		return session.Session{}, err
	}
	if withRequests {
		if err := attachRequests(ctx, s.db, list); err != nil {
			return session.Session{}, err
		}
	}
	return list[0], nil
}

// SessionIDs returns the ids that begin with prefix, newest session first, up to limit.
func (s *Store) SessionIDs(ctx context.Context, prefix string, limit int) ([]string, error) {
	rows, err := s.db.QueryContext(
		ctx, `SELECT id FROM sessions WHERE substr(id, 1, length(?1)) = ?1 ORDER BY started_at DESC, id LIMIT ?2`, prefix, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("query session ids: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan session id: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ProfileCount is one (agent, profile) group with its session count.
type ProfileCount struct {
	Agent   string
	Profile string
	Count   int
}

// ProfileCounts returns the session count per (agent, profile).
func (s *Store) ProfileCounts(ctx context.Context) ([]ProfileCount, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT agent, profile, COUNT(*)
		FROM sessions
		GROUP BY agent, profile
		ORDER BY agent ASC, profile ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProfileCount
	for rows.Next() {
		var pc ProfileCount
		if err := rows.Scan(&pc.Agent, &pc.Profile, &pc.Count); err != nil {
			return nil, err
		}
		out = append(out, pc)
	}
	return out, rows.Err()
}

// ManifestRow is the minimal projection used by the catch-up reconcile
// path: enough to ask "does the server already have this id with this
// hash?" and locate the raw on disk if we need to re-push it.
type ManifestRow struct {
	ID      string
	RawHash string
	RawPath string
	// Pruned marks rows whose local raw copy was deleted; reconcile must
	// never queue them for a push.
	Pruned bool
	// PushedHash is the raw hash the server last confirmed holding, empty
	// when no push was recorded locally.
	PushedHash        string
	ProjectionVersion int
}

// BoilerplateCandidate is one row returned by
// ListSessionsWithBoilerplatePrompt: the bits the denoise pass needs
// to reopen the raw and update the row.
type BoilerplateCandidate struct {
	ID      string
	RawPath string
}

// ListSessionsWithBoilerplatePrompt returns rows whose stored
// first_prompt starts with one of the known agent-injected meta
// prefixes. Used by `prosa sync` to one-shot denoise legacy data
// without forcing a full reimport.
//
// The pattern list is sourced from internal/sessiontext.Prefixes so
// adding a new wrapper in one place automatically extends both the
// importer-time classifier and the SQL denoise sweep — no silent
// drift between Go and SQL anymore.
func (s *Store) ListSessionsWithBoilerplatePrompt(ctx context.Context, limit int) ([]BoilerplateCandidate, error) {
	if len(sessiontext.Prefixes) == 0 {
		return nil, nil
	}
	clauses := make([]string, 0, len(sessiontext.Prefixes))
	args := make([]any, 0, len(sessiontext.Prefixes)+1)
	for _, p := range sessiontext.Prefixes {
		clauses = append(clauses, `first_prompt LIKE ? ESCAPE '\'`)
		args = append(args, escapeLikePattern(p)+"%")
	}
	q := `SELECT id, raw_path FROM sessions
		WHERE first_prompt IS NOT NULL AND pruned_at IS NULL AND (` +
		strings.Join(clauses, " OR ") + `)`
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BoilerplateCandidate
	for rows.Next() {
		var c BoilerplateCandidate
		if err := rows.Scan(&c.ID, &c.RawPath); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// UpdateFirstPrompt rewrites just the first_prompt column for a
// session. Used by the denoise pass; everything else stays untouched.
func (s *Store) UpdateFirstPrompt(ctx context.Context, sessionID, prompt string) error {
	_, err := s.db.ExecContext(
		ctx,
		`UPDATE sessions SET first_prompt = ? WHERE id = ?`,
		prompt, sessionID,
	)
	return err
}

// ListSessionsManifest paginates every session for a given device by id
// ASC. afterID = "" starts the scan; limit <= 0 means "all rows in one
// page" (used by the CLI which holds the whole local set in memory
// during reconcile). The composite (device_id, id) index from migration
// 0003 makes this an index-only walk.
func (s *Store) ListSessionsManifest(ctx context.Context, deviceID, afterID string, limit int) ([]ManifestRow, error) {
	q := `
		SELECT s.id, s.raw_hash, s.raw_path,
		       s.pruned_at IS NOT NULL,
		       COALESCE(ss.pushed_hash, ''), s.projection_version
		FROM sessions s
		LEFT JOIN sync_state ss ON ss.session_id = s.id
		WHERE s.device_id = ? AND s.id > ?
		ORDER BY s.id ASC`
	args := []any{deviceID, afterID}
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ManifestRow
	for rows.Next() {
		var r ManifestRow
		if err := rows.Scan(&r.ID, &r.RawHash, &r.RawPath, &r.Pruned, &r.PushedHash, &r.ProjectionVersion); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func scanSessions(rows *sql.Rows) ([]session.Session, error) {
	var out []session.Session
	for rows.Next() {
		var (
			sess          session.Session
			projectPath   sql.NullString
			projectRemote sql.NullString
			projectMarker sql.NullString
			firstPrompt   sql.NullString
			model         sql.NullString
			parentID      sql.NullString
			prunedAt      sql.NullString
			usageSession  sql.NullString
			totalTokens   sql.NullInt64
			inputTokens   sql.NullInt64
			outputTokens  sql.NullInt64
			cachedTokens  sql.NullInt64
			cacheRead     sql.NullInt64
			cacheCreate   sql.NullInt64
			startedAt     string
			lastAct       string
		)
		if err := rows.Scan(
			&sess.ID, &sess.Agent, &sess.DeviceID, &projectPath,
			&projectRemote, &projectMarker,
			&startedAt, &lastAct,
			&firstPrompt, &model,
			&sess.RawPath, &sess.RawHash, &sess.RawSize,
			&parentID, &sess.Profile, &prunedAt,
			&sess.RequestCoverage, &sess.ProjectionVersion,
			&usageSession, &totalTokens, &inputTokens, &outputTokens,
			&cachedTokens, &cacheRead, &cacheCreate,
		); err != nil {
			return nil, err
		}
		if projectPath.Valid {
			v := projectPath.String
			sess.ProjectPath = &v
		}
		if projectRemote.Valid {
			v := projectRemote.String
			sess.ProjectRemote = &v
		}
		if projectMarker.Valid {
			v := projectMarker.String
			sess.ProjectMarker = &v
		}
		if firstPrompt.Valid {
			v := firstPrompt.String
			sess.FirstPrompt = &v
		}
		if model.Valid {
			v := model.String
			sess.Model = &v
		}
		if parentID.Valid && parentID.String != "" {
			v := parentID.String
			sess.ParentSessionID = &v
		}
		if prunedAt.Valid {
			if t, ok := parseTime(prunedAt.String); ok {
				sess.PrunedAt = &t
			}
		}
		if t, ok := parseTime(startedAt); ok {
			sess.StartedAt = t
		}
		if t, ok := parseTime(lastAct); ok {
			sess.LastActivityAt = t
		}
		if usageSession.Valid {
			sess.Usage = &session.TokenUsage{
				TotalTokens:         totalTokens.Int64,
				InputTokens:         inputTokens.Int64,
				OutputTokens:        outputTokens.Int64,
				CachedTokens:        cachedTokens.Int64,
				CacheReadTokens:     cacheRead.Int64,
				CacheCreationTokens: cacheCreate.Int64,
			}
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(s string) (time.Time, bool) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	return time.Time{}, false
}

func nullableString(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

// ErrSessionNotFound is returned by helpers that want a typed miss; thin
// alias so callers don't import database/sql just to compare.
var ErrSessionNotFound = errors.New("session not found")
