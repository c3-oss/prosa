package hermes

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/importers/importerutil"
	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/sessiontext"
	"github.com/c3-oss/prosa/pkg/session"
)

// hermesMessage is the loose shape carried by JSONL lines, snapshot
// `messages[]` entries, and state.db `messages` rows. Fields absent in a
// given shape stay zero-valued. The omitempty tags on every field keep
// the marshaled JSONL projection compact and stable: state.db sessions
// project to JSONL through json.Marshal of this struct, so absent
// columns must not appear as `null` in the output (it would break
// idempotency hashes across Hermes builds whose `messages` schema lacks
// the newer reasoning/codex columns).
type hermesMessage struct {
	Role                string          `json:"role,omitempty"`
	Content             json.RawMessage `json:"content,omitempty"`
	Timestamp           json.RawMessage `json:"timestamp,omitempty"` // float seconds or ISO string
	Model               string          `json:"model,omitempty"`
	SessionID           string          `json:"session_id,omitempty"`
	ParentID            string          `json:"parent_session_id,omitempty"`
	ToolCalls           json.RawMessage `json:"tool_calls,omitempty"`
	TokenCount          *int64          `json:"token_count,omitempty"`
	ToolCallID          string          `json:"tool_call_id,omitempty"`
	ToolName            string          `json:"tool_name,omitempty"`
	FinishReason        string          `json:"finish_reason,omitempty"`
	Reasoning           string          `json:"reasoning,omitempty"`
	ReasoningContent    string          `json:"reasoning_content,omitempty"`
	ReasoningDetails    json.RawMessage `json:"reasoning_details,omitempty"`
	CodexReasoningItems json.RawMessage `json:"codex_reasoning_items,omitempty"`
	CodexMessageItems   json.RawMessage `json:"codex_message_items,omitempty"`
}

// snapshotEnvelope is the session_<id>.json shape.
type snapshotEnvelope struct {
	SessionID    string          `json:"session_id"`
	SessionStart string          `json:"session_start"`
	LastUpdated  string          `json:"last_updated"`
	Platform     string          `json:"platform"`
	Model        string          `json:"model"`
	ParentID     string          `json:"parent_session_id"`
	SystemPrompt string          `json:"system_prompt"`
	Messages     []hermesMessage `json:"messages"`
}

// stateDBRow is one row from state.db's `sessions` table — only the
// columns the projection needs are scanned.
type stateDBRow struct {
	id           string
	model        sql.NullString
	parentID     sql.NullString
	startedAt    sql.NullFloat64
	startedAtStr sql.NullString
	messageCount sql.NullInt64
	usage        stateDBUsage
}

// stateDBUsage mirrors the token counters Hermes keeps on the `sessions`
// row. Field order and JSON keys are the projected `session_usage` line's
// schema, so they must stay stable.
type stateDBUsage struct {
	Input      int64 `json:"input_tokens"`
	Output     int64 `json:"output_tokens"`
	CacheRead  int64 `json:"cache_read_tokens"`
	CacheWrite int64 `json:"cache_write_tokens"`
	Reasoning  int64 `json:"reasoning_tokens"`
}

// toTokenUsage maps Hermes's counters onto the canonical aggregate.
//
// Hermes stores uncached input in `input_tokens`, so InputTokens is the
// cache-inclusive sum — the same convention the Claude Code importer uses,
// and exactly how Hermes derives its own `prompt_tokens`. `reasoning_tokens`
// is already inside `output_tokens` and is provenance only; adding it would
// double count.
//
// ok is false when every counter is zero, mirroring Hermes's own has_usage
// flag. That keeps a session with no counters classified Unknown rather than
// ExplicitZero, which the import policy would drop.
func (u stateDBUsage) toTokenUsage() (*session.TokenUsage, bool) {
	if u.Input == 0 && u.Output == 0 && u.CacheRead == 0 && u.CacheWrite == 0 {
		return nil, false
	}
	input := u.Input + u.CacheRead + u.CacheWrite
	return &session.TokenUsage{
		TotalTokens:         input + u.Output,
		InputTokens:         input,
		OutputTokens:        u.Output,
		CachedTokens:        u.CacheRead,
		CacheReadTokens:     u.CacheRead,
		CacheCreationTokens: u.CacheWrite,
	}, true
}

// toolCall is one entry of a Hermes `tool_calls` array.
type toolCall struct {
	Name string `json:"name"`
}

// peekSnapshotID returns the session id from a snapshot file, falling back
// to the filename stem with the leading `session_` stripped.
func peekSnapshotID(path string) (string, error) {
	data, err := paths.ReadRegular(path)
	if err != nil {
		return "", err
	}
	var env snapshotEnvelope
	if err := json.Unmarshal(data, &env); err == nil && env.SessionID != "" {
		return env.SessionID, nil
	}
	base := strings.TrimSuffix(filepath.Base(path), ".json")
	return strings.TrimPrefix(base, "session_"), nil
}

// parseJSONL streams one JSON object per line and projects the canonical session.
func parseJSONL(ctx context.Context, path string) (session.Session, []session.Turn, []session.ToolUsage, session.UsageState, error) {
	f, err := paths.OpenRegular(path)
	if err != nil {
		return session.Session{}, nil, nil, session.UsageStateUnknown, err
	}
	defer func() { _ = f.Close() }()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, importerutil.ScanBufferInitial), importerutil.ScanBufferMax)

	var msgs []hermesMessage
	for sc.Scan() {
		if err := ctx.Err(); err != nil {
			return session.Session{}, nil, nil, session.UsageStateUnknown, err
		}
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var m hermesMessage
		if err := json.Unmarshal(line, &m); err != nil {
			continue
		}
		msgs = append(msgs, m)
	}
	if err := sc.Err(); err != nil {
		return session.Session{}, nil, nil, session.UsageStateUnknown, fmt.Errorf("scan jsonl: %w", err)
	}
	sess, turns, tools, state := projectMessagesWithDefaults(msgs, time.Time{}, time.Time{}, "")
	return sess, turns, tools, state, nil
}

func parseSnapshot(ctx context.Context, path string) (session.Session, []session.Turn, []session.ToolUsage, session.UsageState, error) {
	if err := ctx.Err(); err != nil {
		return session.Session{}, nil, nil, session.UsageStateUnknown, err
	}
	data, err := paths.ReadRegular(path)
	if err != nil {
		return session.Session{}, nil, nil, session.UsageStateUnknown, err
	}
	var env snapshotEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return session.Session{}, nil, nil, session.UsageStateUnknown, fmt.Errorf("decode snapshot json: %w", err)
	}

	envStart, _ := importerutil.ParseRFC3339(env.SessionStart)
	envEnd, _ := importerutil.ParseRFC3339(env.LastUpdated)
	sess, turns, tools, state := projectMessagesWithDefaults(env.Messages, envStart, envEnd, env.Model)
	if sess.ID == "" {
		sess.ID = env.SessionID
	}
	if parentID := strings.TrimSpace(env.ParentID); parentID != "" {
		sess.ParentSessionID = &parentID
	}
	return sess, turns, tools, state, nil
}

// projectMessagesWithDefaults projects a slice of hermesMessage into the
// canonical session/turns/tools triple. envStart / envEnd / envModel are
// envelope-level fallbacks; the JSONL path passes zero values.
func projectMessagesWithDefaults(msgs []hermesMessage, envStart, envEnd time.Time, envModel string) (session.Session, []session.Turn, []session.ToolUsage, session.UsageState) {
	var (
		sess           session.Session
		turns          []session.Turn
		toolCounts     = map[string]int{}
		tokenTotal     int64
		tokenSet       bool
		firstPromptSet bool
	)
	if !envStart.IsZero() {
		sess.StartedAt = envStart
	}
	if !envEnd.IsZero() {
		sess.LastActivityAt = envEnd
	}

	for _, m := range msgs {
		if sess.ParentSessionID == nil {
			if parentID := strings.TrimSpace(m.ParentID); parentID != "" {
				sess.ParentSessionID = &parentID
			}
		}
		if m.TokenCount != nil {
			tokenTotal += *m.TokenCount
			tokenSet = true
		}
		ts := messageTime(m.Timestamp)
		if !ts.IsZero() {
			if sess.StartedAt.IsZero() || ts.Before(sess.StartedAt) {
				sess.StartedAt = ts
			}
			if ts.After(sess.LastActivityAt) {
				sess.LastActivityAt = ts
			}
		}

		for _, name := range extractToolCallNames(m.ToolCalls) {
			toolCounts[name]++
		}

		if sess.Model == nil && m.Role == "assistant" && m.Model != "" {
			mm := m.Model
			sess.Model = &mm
		}

		text := extractText(m.Content)
		if text == "" {
			continue
		}
		switch m.Role {
		case "user":
			if !firstPromptSet {
				if prompt, ok := sessiontext.BuildFirstPrompt(text, importerutil.FirstPromptMaxRunes); ok {
					sess.FirstPrompt = &prompt
					firstPromptSet = true
				}
			}
			turns = append(turns, session.Turn{Role: "user", Content: text, Timestamp: ts})
		case "assistant":
			turns = append(turns, session.Turn{Role: "assistant", Content: text, Timestamp: ts})
		}
	}

	if sess.Model == nil && envModel != "" {
		mm := envModel
		sess.Model = &mm
	}

	tools := make([]session.ToolUsage, 0, len(toolCounts))
	for name, count := range toolCounts {
		tools = append(tools, session.ToolUsage{Name: name, Count: count})
	}
	if tokenSet {
		sess.Usage = &session.TokenUsage{TotalTokens: tokenTotal}
	}
	state := session.ClassifyUsage(tokenSet, sess.Usage)
	return sess, turns, tools, state
}

// extractText handles the two content shapes Hermes emits: a plain
// string body, or an array of typed items where `text` items carry the
// projection text.
func extractText(content json.RawMessage) string {
	if len(content) == 0 {
		return ""
	}
	var asString string
	if err := json.Unmarshal(content, &asString); err == nil {
		return asString
	}
	var items []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(content, &items); err != nil {
		return ""
	}
	var parts []string
	for _, it := range items {
		if it.Text != "" {
			parts = append(parts, it.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func extractToolCallNames(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var calls []toolCall
	if err := json.Unmarshal(raw, &calls); err != nil {
		return nil
	}
	out := make([]string, 0, len(calls))
	for _, c := range calls {
		if c.Name != "" {
			out = append(out, c.Name)
		}
	}
	return out
}

// messageTime parses a Hermes message timestamp. Hermes writes epoch
// seconds as a JSON number, but older transcripts shipped ISO 8601
// strings; both shapes are accepted.
func messageTime(raw json.RawMessage) time.Time {
	if len(raw) == 0 {
		return time.Time{}
	}
	var asFloat float64
	if err := json.Unmarshal(raw, &asFloat); err == nil {
		return floatToTime(asFloat)
	}
	var asString string
	if err := json.Unmarshal(raw, &asString); err == nil {
		t, _ := importerutil.ParseRFC3339(asString)
		return t
	}
	return time.Time{}
}

func floatToTime(t float64) time.Time {
	sec := int64(t)
	nsec := int64((t - float64(sec)) * 1e9)
	return time.Unix(sec, nsec).UTC()
}

// readStateDBSessions returns one row per Hermes session, ordered by
// started_at ascending. Timestamp columns can be REAL or TEXT in the
// wild so both are queried.
func readStateDBSessions(ctx context.Context, path string) ([]stateDBRow, error) {
	db, err := importerutil.OpenSQLiteReadOnly(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()

	cols, err := columnSet(ctx, db, "sessions")
	if err != nil {
		return nil, err
	}
	// Optional columns: `parent_session_id` and the token counters were each
	// added by a later Hermes build. A missing one becomes a `NULL AS <name>`
	// placeholder so the scan targets stay fixed. The order here matches the
	// Scan target order below — keep them in sync.
	optional := []string{
		"parent_session_id",
		"input_tokens",
		"output_tokens",
		"cache_read_tokens",
		"cache_write_tokens",
		"reasoning_tokens",
	}
	exprs := make([]string, 0, len(optional))
	for _, name := range optional {
		if cols[name] {
			exprs = append(exprs, name)
		} else {
			exprs = append(exprs, "NULL AS "+name)
		}
	}
	query := "SELECT id, model, started_at, message_count, " + strings.Join(exprs, ", ") +
		" FROM sessions ORDER BY started_at"
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query sessions: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []stateDBRow
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var (
			id           string
			model        sql.NullString
			parentID     sql.NullString
			startedAt    any
			messageCount sql.NullInt64
			usage        [5]sql.NullInt64 // input, output, cache read, cache write, reasoning
		)
		if err := rows.Scan(
			&id, &model, &startedAt, &messageCount, &parentID,
			&usage[0], &usage[1], &usage[2], &usage[3], &usage[4],
		); err != nil {
			return nil, fmt.Errorf("scan session: %w", err)
		}
		row := stateDBRow{
			id:           id,
			model:        model,
			parentID:     parentID,
			messageCount: messageCount,
			usage: stateDBUsage{
				Input:      usage[0].Int64,
				Output:     usage[1].Int64,
				CacheRead:  usage[2].Int64,
				CacheWrite: usage[3].Int64,
				Reasoning:  usage[4].Int64,
			},
		}
		switch v := startedAt.(type) {
		case float64:
			row.startedAt = sql.NullFloat64{Float64: v, Valid: true}
		case int64:
			row.startedAt = sql.NullFloat64{Float64: float64(v), Valid: true}
		case string:
			row.startedAtStr = sql.NullString{String: v, Valid: true}
		case []byte:
			row.startedAtStr = sql.NullString{String: string(v), Valid: true}
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate sessions: %w", err)
	}
	return out, nil
}

// projectStateDBSession projects one state.db session row into the canonical
// triple. The returned []hermesMessage carries every column we can populate —
// callers that persist the per-session JSONL raw use it directly.
func projectStateDBSession(ctx context.Context, path string, row stateDBRow) (session.Session, []session.Turn, []session.ToolUsage, session.UsageState, []hermesMessage, error) {
	db, err := importerutil.OpenSQLiteReadOnly(path)
	if err != nil {
		return session.Session{}, nil, nil, session.UsageStateUnknown, nil, err
	}
	defer func() { _ = db.Close() }()

	cols, err := columnSet(ctx, db, "messages")
	if err != nil {
		return session.Session{}, nil, nil, session.UsageStateUnknown, nil, err
	}

	// Always project these — required for the canonical session
	// (role/content/timestamp) and tool aggregation (tool_calls).
	const required = "role, content, tool_calls, timestamp"
	// Optional columns: each one becomes a real SELECT projection when
	// the column exists on this Hermes build, or a `NULL AS <name>`
	// placeholder so the scan target stays the same. The order here
	// matches the Scan target order below — keep them in sync.
	optional := []string{
		"token_count",
		"tool_call_id",
		"tool_name",
		"finish_reason",
		"reasoning",
		"reasoning_content",
		"reasoning_details",
		"codex_reasoning_items",
		"codex_message_items",
	}
	exprs := make([]string, 0, len(optional))
	for _, name := range optional {
		if cols[name] {
			exprs = append(exprs, name)
		} else {
			exprs = append(exprs, "NULL AS "+name)
		}
	}
	query := "SELECT " + required + ", " + strings.Join(exprs, ", ") +
		" FROM messages WHERE session_id = ? ORDER BY id"
	rows, err := db.QueryContext(ctx, query, row.id)
	if err != nil {
		return session.Session{}, nil, nil, session.UsageStateUnknown, nil, fmt.Errorf("query messages: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var msgs []hermesMessage
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return session.Session{}, nil, nil, session.UsageStateUnknown, nil, err
		}
		var (
			role                sql.NullString
			content             sql.NullString
			toolCalls           sql.NullString
			ts                  any
			tokenCount          sql.NullInt64
			toolCallID          sql.NullString
			toolName            sql.NullString
			finishReason        sql.NullString
			reasoning           sql.NullString
			reasoningContent    sql.NullString
			reasoningDetails    sql.NullString
			codexReasoningItems sql.NullString
			codexMessageItems   sql.NullString
		)
		if err := rows.Scan(
			&role, &content, &toolCalls, &ts,
			&tokenCount, &toolCallID, &toolName, &finishReason,
			&reasoning, &reasoningContent, &reasoningDetails,
			&codexReasoningItems, &codexMessageItems,
		); err != nil {
			return session.Session{}, nil, nil, session.UsageStateUnknown, nil, fmt.Errorf("scan message: %w", err)
		}
		m := hermesMessage{Role: role.String}
		if tokenCount.Valid {
			v := tokenCount.Int64
			m.TokenCount = &v
		}
		if content.Valid {
			m.Content = json.RawMessage(rawStringToJSON(content.String))
		}
		if toolCalls.Valid && toolCalls.String != "" {
			m.ToolCalls = jsonOrString(toolCalls.String)
		}
		switch v := ts.(type) {
		case float64:
			m.Timestamp = json.RawMessage(fmt.Sprintf("%g", v))
		case int64:
			m.Timestamp = json.RawMessage(fmt.Sprintf("%d", v))
		case string:
			if b, err := json.Marshal(v); err == nil {
				m.Timestamp = b
			}
		case []byte:
			if b, err := json.Marshal(string(v)); err == nil {
				m.Timestamp = b
			}
		}
		if toolCallID.Valid {
			m.ToolCallID = toolCallID.String
		}
		if toolName.Valid {
			m.ToolName = toolName.String
		}
		if finishReason.Valid {
			m.FinishReason = finishReason.String
		}
		if reasoning.Valid {
			m.Reasoning = reasoning.String
		}
		if reasoningContent.Valid {
			m.ReasoningContent = reasoningContent.String
		}
		if reasoningDetails.Valid && reasoningDetails.String != "" {
			m.ReasoningDetails = jsonOrString(reasoningDetails.String)
		}
		if codexReasoningItems.Valid && codexReasoningItems.String != "" {
			m.CodexReasoningItems = jsonOrString(codexReasoningItems.String)
		}
		if codexMessageItems.Valid && codexMessageItems.String != "" {
			m.CodexMessageItems = jsonOrString(codexMessageItems.String)
		}
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return session.Session{}, nil, nil, session.UsageStateUnknown, nil, fmt.Errorf("iterate messages: %w", err)
	}

	var envStart time.Time
	if row.startedAt.Valid {
		envStart = floatToTime(row.startedAt.Float64)
	} else if row.startedAtStr.Valid {
		envStart, _ = importerutil.ParseRFC3339(row.startedAtStr.String)
	}
	envModel := ""
	if row.model.Valid {
		envModel = row.model.String
	}

	sess, turns, tools, state := projectMessagesWithDefaults(msgs, envStart, time.Time{}, envModel)
	// The session row's counters are the authoritative usage signal: Hermes
	// tracks tokens per session, and `messages.token_count` has been NULL
	// since the counters landed. Fall back to the message-derived state when
	// the row carries none.
	if usage, ok := row.usage.toTokenUsage(); ok {
		sess.Usage = usage
		state = session.UsageStatePresent
	}
	sess.ID = row.id
	if row.parentID.Valid {
		if parentID := strings.TrimSpace(row.parentID.String); parentID != "" {
			sess.ParentSessionID = &parentID
		}
	}
	return sess, turns, tools, state, msgs, nil
}

// columnSet returns the set of column names declared on `table`. Used to
// build dynamic SELECT lists that tolerate Hermes builds whose `messages`
// schema lacks the newer reasoning/codex columns.
func columnSet(ctx context.Context, db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return nil, fmt.Errorf("inspect %s schema: %w", table, err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var (
			cid     int
			name    string
			ctype   string
			notNull int
			dflt    any
			pk      int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err != nil {
			return nil, err
		}
		out[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// jsonOrString returns the input bytes verbatim when they parse as JSON
// (so opaque blobs like reasoning_details / codex_* survive byte-for-byte
// into the projected JSONL), or the input wrapped as a JSON string when
// it doesn't. Mirrors rawStringToJSON but always returns json.RawMessage.
func jsonOrString(s string) json.RawMessage {
	t := strings.TrimSpace(s)
	if t == "" {
		return nil
	}
	if json.Valid([]byte(t)) {
		return json.RawMessage(s)
	}
	if b, err := json.Marshal(s); err == nil {
		return json.RawMessage(b)
	}
	return nil
}

// rawStringToJSON wraps an arbitrary content string as a JSON string so
// projectMessages' RawMessage parser sees a valid value. If the string is a
// single complete JSON array or object it's passed through verbatim so the
// array-of-typed-items branch keeps working. The first-byte check alone is
// not enough: Hermes tool results sometimes store a JSON object followed by
// trailing prose (e.g. `{...}\n\n[Hint: ...]`), which leads with `{`/`[` but
// is not a single JSON value — passing it through would make the state.db
// JSONL projection's re-marshal (json.RawMessage.MarshalJSON) reject it with
// "invalid character after top-level value". Validate before trusting it.
func rawStringToJSON(s string) string {
	t := strings.TrimSpace(s)
	if t == "" {
		return `""`
	}
	if (t[0] == '[' || t[0] == '{') && json.Valid([]byte(t)) {
		return s
	}
	b, err := json.Marshal(s)
	if err != nil {
		return `""`
	}
	return string(b)
}

// siblingHasMore reports whether a sibling transcript exists with more
// messages than the state.db row claims. Used to defer to the dedicated
// .jsonl / .json Import call when present.
func siblingHasMore(ctx context.Context, sessionsDir, id string, claimed sql.NullInt64) bool {
	jsonlPath := filepath.Join(sessionsDir, id+".jsonl")
	if n, ok := countJSONLLines(ctx, jsonlPath); ok {
		if !claimed.Valid || int64(n) > claimed.Int64 {
			return true
		}
	}
	snapPath := filepath.Join(sessionsDir, "session_"+id+".json")
	if n, ok := countSnapshotMessages(ctx, snapPath); ok {
		if !claimed.Valid || int64(n) > claimed.Int64 {
			return true
		}
	}
	return false
}

func countJSONLLines(ctx context.Context, path string) (int, bool) {
	f, err := paths.OpenRegular(path)
	if err != nil {
		return 0, false
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, importerutil.ScanBufferInitial), importerutil.ScanBufferMax)
	n := 0
	for sc.Scan() {
		if ctx.Err() != nil {
			return 0, false
		}
		if len(bytes.TrimSpace(sc.Bytes())) > 0 {
			n++
		}
	}
	if err := sc.Err(); err != nil {
		return 0, false
	}
	return n, true
}

func countSnapshotMessages(ctx context.Context, path string) (int, bool) {
	f, err := paths.OpenRegular(path)
	if err != nil {
		return 0, false
	}
	defer func() { _ = f.Close() }()
	dec := json.NewDecoder(f)
	tok, err := dec.Token()
	if err != nil {
		return 0, false
	}
	if tok == nil { // A JSON null decodes to the zero-value envelope.
		return snapshotEOF(dec)
	}
	if tok != json.Delim('{') {
		return 0, false
	}
	n := 0
	for dec.More() {
		if ctx.Err() != nil {
			return 0, false
		}
		key, err := dec.Token()
		if err != nil {
			return 0, false
		}
		if key != "messages" {
			var ignored json.RawMessage
			if err := dec.Decode(&ignored); err != nil {
				return 0, false
			}
			continue
		}
		tok, err := dec.Token()
		if err != nil {
			return 0, false
		}
		if tok == nil {
			n = 0
			continue
		}
		if tok != json.Delim('[') {
			return 0, false
		}
		n = 0
		for dec.More() {
			if ctx.Err() != nil {
				return 0, false
			}
			var ignored json.RawMessage
			if err := dec.Decode(&ignored); err != nil {
				return 0, false
			}
			n++
		}
		if tok, err := dec.Token(); err != nil || tok != json.Delim(']') {
			return 0, false
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return 0, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return 0, false
	}
	return n, true
}

func snapshotEOF(dec *json.Decoder) (int, bool) {
	if _, err := dec.Token(); err != io.EOF {
		return 0, false
	}
	return 0, true
}
