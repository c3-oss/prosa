package hermes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/importers/importertest"
	"github.com/c3-oss/prosa/pkg/importer"
)

const (
	jsonlSessionID    = "sess-jsonl-1"
	snapshotSessionID = "sess-snap-1"
)

func newSink() *importertest.Sink {
	return importertest.NewSink()
}

func ptrInt64(v int64) *int64 {
	return &v
}

func writeJSONLFixture(t *testing.T, path string, records []map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	for _, r := range records {
		b, err := json.Marshal(r)
		require.NoError(t, err)
		buf.Write(b)
		buf.WriteByte('\n')
	}
	require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o644))
}

func writeSnapshotFixture(t *testing.T, path string, env map[string]any) {
	t.Helper()
	b, err := json.MarshalIndent(env, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, b, 0o644))
}

type hermesStateRow struct {
	id        string
	parentID  string
	model     string
	startedAt float64
	messages  []hermesStateMessage

	// Session-level token counters. Hermes stores uncached input in
	// inputTokens; cacheRead/cacheWrite are the rest of the prompt.
	inputTokens  int64
	outputTokens int64
	cacheRead    int64
	cacheWrite   int64
	reasoning    int64
}

type hermesStateMessage struct {
	role       string
	content    string
	toolCalls  string
	timestamp  float64
	tokenCount *int64

	// Optional fields populated only by tests that exercise the JSONL
	// projection's preservation of message-level hidden columns. Zero
	// values stay NULL in the inserted row.
	toolCallID          string
	toolName            string
	finishReason        string
	reasoning           string
	reasoningContent    string
	reasoningDetails    string
	codexReasoningItems string
	codexMessageItems   string
}

// buildHermesStateDB writes a state.db with the current Hermes schema,
// session-level token counters included. Optional message-level columns land
// as NULL when the field is zero.
func buildHermesStateDB(t *testing.T, dir string, rows []hermesStateRow) string {
	t.Helper()
	return buildStateDB(t, dir, rows, true)
}

// buildLegacyHermesStateDB writes a state.db from a Hermes build predating
// the session-level token counters, so the importer's NULL-placeholder
// projection stays covered.
func buildLegacyHermesStateDB(t *testing.T, dir string, rows []hermesStateRow) string {
	t.Helper()
	return buildStateDB(t, dir, rows, false)
}

func buildStateDB(t *testing.T, dir string, rows []hermesStateRow, withUsage bool) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	dbPath := filepath.Join(dir, "state.db")

	db, err := sql.Open("sqlite", dbPath)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	usageColumns := ""
	if withUsage {
		usageColumns = `
  input_tokens INTEGER DEFAULT 0,
  output_tokens INTEGER DEFAULT 0,
  cache_read_tokens INTEGER DEFAULT 0,
  cache_write_tokens INTEGER DEFAULT 0,
  reasoning_tokens INTEGER DEFAULT 0,`
	}

	_, err = db.Exec(`
CREATE TABLE sessions (
  id TEXT PRIMARY KEY,
  source TEXT NOT NULL,
  model TEXT,
  model_config TEXT,
  system_prompt TEXT,
  parent_session_id TEXT,
  started_at REAL NOT NULL,
  ended_at REAL,
  end_reason TEXT,
  message_count INTEGER,
  tool_call_count INTEGER,` + usageColumns + `
  title TEXT
);
CREATE TABLE messages (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id TEXT NOT NULL,
  role TEXT NOT NULL,
  content TEXT,
  tool_call_id TEXT,
  tool_calls TEXT,
  tool_name TEXT,
  timestamp REAL NOT NULL,
  token_count INTEGER,
  finish_reason TEXT,
  reasoning TEXT,
  reasoning_content TEXT,
  reasoning_details TEXT,
  codex_reasoning_items TEXT,
  codex_message_items TEXT
);`)
	require.NoError(t, err)

	for _, r := range rows {
		if withUsage {
			_, err = db.Exec(
				`INSERT INTO sessions(
					id, source, model, parent_session_id, started_at, message_count,
					input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				r.id, "cli", r.model, r.parentID, r.startedAt, len(r.messages),
				r.inputTokens, r.outputTokens, r.cacheRead, r.cacheWrite, r.reasoning,
			)
		} else {
			_, err = db.Exec(
				`INSERT INTO sessions(id, source, model, parent_session_id, started_at, message_count) VALUES (?, ?, ?, ?, ?, ?)`,
				r.id, "cli", r.model, r.parentID, r.startedAt, len(r.messages),
			)
		}
		require.NoError(t, err)
		for _, m := range r.messages {
			_, err = db.Exec(
				`INSERT INTO messages(
					session_id, role, content, tool_call_id, tool_calls, tool_name,
					timestamp, token_count, finish_reason, reasoning,
					reasoning_content, reasoning_details,
					codex_reasoning_items, codex_message_items
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				r.id, m.role, m.content,
				nullableString(m.toolCallID), nullableString(m.toolCalls), nullableString(m.toolName),
				m.timestamp, m.tokenCount,
				nullableString(m.finishReason), nullableString(m.reasoning),
				nullableString(m.reasoningContent), nullableString(m.reasoningDetails),
				nullableString(m.codexReasoningItems), nullableString(m.codexMessageItems),
			)
			require.NoError(t, err)
		}
	}
	return dbPath
}

// nullableString returns nil for empty strings so the column lands as SQL
// NULL; modernc.org/sqlite treats a nil any as NULL.
func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func TestWalkFindsAllFlavors(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	hermesHome := filepath.Join(root, ".hermes")
	sessionsDir := filepath.Join(hermesHome, "sessions")
	savedDir := filepath.Join(sessionsDir, "saved")
	require.NoError(t, os.MkdirAll(savedDir, 0o755))

	stateDB := filepath.Join(hermesHome, "state.db")
	require.NoError(t, os.WriteFile(stateDB, []byte("dbbytes"), 0o644))

	jsonlPath := filepath.Join(sessionsDir, "sess-1.jsonl")
	require.NoError(t, os.WriteFile(jsonlPath, []byte("{}\n"), 0o644))

	snapPath := filepath.Join(sessionsDir, "session_sess-2.json")
	require.NoError(t, os.WriteFile(snapPath, []byte("{}"), 0o644))

	// Skipped files / dirs:
	require.NoError(t, os.WriteFile(filepath.Join(sessionsDir, "sessions.json"), []byte("{}"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(sessionsDir, "garbage.txt"), []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(savedDir, "foo.jsonl"), []byte("{}"), 0o644))

	imp := New()
	got, err := imp.Walk(context.Background(), sessionsDir)
	require.NoError(t, err)

	sort.Strings(got)
	want := []string{stateDB, jsonlPath, snapPath}
	sort.Strings(want)
	require.Equal(t, want, got)
}

func TestWalkMissingRootReturnsEmpty(t *testing.T) {
	t.Parallel()
	imp := New()
	got, err := imp.Walk(context.Background(), filepath.Join(t.TempDir(), "nope"))
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestImportJSONL(t *testing.T) {
	ctx := context.Background()
	t.Setenv("PROSA_HOME", filepath.Join(t.TempDir(), "prosa-home"))

	sessionsDir := filepath.Join(t.TempDir(), ".hermes", "sessions")
	require.NoError(t, os.MkdirAll(sessionsDir, 0o755))
	src := filepath.Join(sessionsDir, jsonlSessionID+".jsonl")

	base := time.Date(2026, 3, 14, 12, 0, 0, 0, time.UTC)
	writeJSONLFixture(t, src, []map[string]any{
		{
			"role":              "user",
			"content":           "explain quantum entanglement",
			"timestamp":         float64(base.Unix()),
			"parent_session_id": "parent-jsonl-1",
			"token_count":       5,
		},
		{
			"role":        "assistant",
			"content":     "two particles share state",
			"timestamp":   float64(base.Add(10 * time.Second).Unix()),
			"model":       "claude-sonnet-4-6",
			"token_count": 17,
			"tool_calls": []map[string]any{
				{"name": "Read"},
				{"name": "Bash"},
				{"name": "Read"},
			},
		},
	})

	sink := newSink()
	imp := New()

	res, err := imp.Import(ctx, src, sink, importer.ImportOptions{})
	require.NoError(t, err)
	require.False(t, res.Skipped)
	require.Equal(t, jsonlSessionID, res.SessionID)
	require.NotEmpty(t, res.RawHash)
	require.Greater(t, res.RawSize, int64(0))
	require.FileExists(t, res.RawPath)

	s := sink.Sessions[jsonlSessionID]
	require.Equal(t, Name, s.Agent)
	require.NotEmpty(t, s.DeviceID)
	require.NotEqual(t, "local", s.DeviceID)
	require.NotNil(t, s.FirstPrompt)
	require.Equal(t, "explain quantum entanglement", *s.FirstPrompt)
	require.NotNil(t, s.Model)
	require.Equal(t, "claude-sonnet-4-6", *s.Model)
	require.NotNil(t, s.ParentSessionID)
	require.Equal(t, "parent-jsonl-1", *s.ParentSessionID)
	require.NotNil(t, s.Usage)
	require.Equal(t, int64(22), s.Usage.TotalTokens)
	require.Equal(t, 2026, s.StartedAt.Year())
	require.Equal(t, time.March, s.StartedAt.Month())
	require.True(t, s.LastActivityAt.After(s.StartedAt))

	turns := sink.Turns[jsonlSessionID]
	require.Len(t, turns, 2)
	require.Equal(t, "user", turns[0].Role)
	require.Equal(t, "explain quantum entanglement", turns[0].Content)
	require.Equal(t, "assistant", turns[1].Role)
	require.Equal(t, "two particles share state", turns[1].Content)

	tools := sink.Tools[jsonlSessionID]
	require.Len(t, tools, 2)
	byName := map[string]int{}
	for _, tl := range tools {
		byName[tl.Name] = tl.Count
	}
	require.Equal(t, 2, byName["Read"])
	require.Equal(t, 1, byName["Bash"])

	res2, err := imp.Import(ctx, src, sink, importer.ImportOptions{})
	require.NoError(t, err)
	require.True(t, res2.Skipped)
}

func TestImportSnapshot(t *testing.T) {
	ctx := context.Background()
	t.Setenv("PROSA_HOME", filepath.Join(t.TempDir(), "prosa-home"))

	sessionsDir := filepath.Join(t.TempDir(), ".hermes", "sessions")
	require.NoError(t, os.MkdirAll(sessionsDir, 0o755))
	src := filepath.Join(sessionsDir, "session_"+snapshotSessionID+".json")

	base := time.Date(2026, 4, 1, 9, 30, 0, 0, time.UTC)
	writeSnapshotFixture(t, src, map[string]any{
		"session_id":        snapshotSessionID,
		"session_start":     base.Format(time.RFC3339Nano),
		"last_updated":      base.Add(time.Minute).Format(time.RFC3339Nano),
		"platform":          "anthropic",
		"model":             "claude-opus-4-7",
		"parent_session_id": "parent-snapshot-1",
		"system_prompt":     "you are helpful",
		"messages": []map[string]any{
			{"role": "user", "content": "hello world"},
			{
				"role": "assistant", "content": "hi there", "token_count": 17,
				"tool_calls": []map[string]any{{"name": "Edit"}},
			},
		},
	})

	sink := newSink()
	imp := New()

	res, err := imp.Import(ctx, src, sink, importer.ImportOptions{})
	require.NoError(t, err)
	require.False(t, res.Skipped)
	require.Equal(t, snapshotSessionID, res.SessionID)
	require.NotEmpty(t, res.RawHash)
	require.FileExists(t, res.RawPath)

	s := sink.Sessions[snapshotSessionID]
	require.Equal(t, Name, s.Agent)
	require.NotEmpty(t, s.DeviceID)
	require.NotEqual(t, "local", s.DeviceID)
	require.NotNil(t, s.FirstPrompt)
	require.Equal(t, "hello world", *s.FirstPrompt)
	require.NotNil(t, s.Model)
	require.Equal(t, "claude-opus-4-7", *s.Model)
	require.NotNil(t, s.ParentSessionID)
	require.Equal(t, "parent-snapshot-1", *s.ParentSessionID)
	require.Equal(t, base.UTC(), s.StartedAt)
	require.Equal(t, base.Add(time.Minute).UTC(), s.LastActivityAt)

	turns := sink.Turns[snapshotSessionID]
	require.Len(t, turns, 2)
	require.Equal(t, "user", turns[0].Role)
	require.Equal(t, "assistant", turns[1].Role)

	tools := sink.Tools[snapshotSessionID]
	require.Len(t, tools, 1)
	require.Equal(t, "Edit", tools[0].Name)
	require.Equal(t, 1, tools[0].Count)

	res2, err := imp.Import(ctx, src, sink, importer.ImportOptions{})
	require.NoError(t, err)
	require.True(t, res2.Skipped)
}

func TestImportStateDB(t *testing.T) {
	ctx := context.Background()
	t.Setenv("PROSA_HOME", filepath.Join(t.TempDir(), "prosa-home"))

	hermesHome := filepath.Join(t.TempDir(), ".hermes")
	require.NoError(t, os.MkdirAll(filepath.Join(hermesHome, "sessions"), 0o755))

	base := time.Date(2026, 5, 30, 6, 0, 0, 0, time.UTC)
	rows := []hermesStateRow{
		{
			id:        "state-1",
			parentID:  "parent-state-1",
			model:     "claude-sonnet-4-6",
			startedAt: float64(base.Unix()),
			messages: []hermesStateMessage{
				{role: "user", content: "first prompt one", timestamp: float64(base.Unix())},
				{
					role: "assistant", content: "answer one",
					timestamp:  float64(base.Add(5 * time.Second).Unix()),
					toolCalls:  `[{"name":"Read"}]`,
					tokenCount: ptrInt64(17),
				},
			},
		},
		{
			id:        "state-2",
			model:     "claude-opus-4-7",
			startedAt: float64(base.Add(time.Hour).Unix()),
			messages: []hermesStateMessage{
				{role: "user", content: "second prompt", timestamp: float64(base.Add(time.Hour).Unix())},
				{
					role: "assistant", content: "second answer",
					timestamp:  float64(base.Add(time.Hour + 5*time.Second).Unix()),
					tokenCount: ptrInt64(19),
				},
			},
		},
	}
	dbPath := buildHermesStateDB(t, hermesHome, rows)

	sink := newSink()
	imp := New()

	res, err := imp.Import(ctx, dbPath, sink, importer.ImportOptions{})
	require.NoError(t, err)
	require.False(t, res.Skipped)
	require.NotEmpty(t, res.RawHash)

	// File-level idempotency marker for state.db lives in import_skips,
	// not sync_state — it has no matching row in the sessions table.
	synthetic := "hermes-state-" + res.RawHash[:12]
	require.Equal(t, res.RawHash, sink.Skips[synthetic][importer.SkipReasonStateSeen])
	require.NotContains(t, sink.Hashes, synthetic)

	// SessionID is the synthetic marker, not a store row — the CLI must flag
	// it so the inline push is skipped (the real sessions converge via the
	// catch-up reconcile phase).
	require.Equal(t, synthetic, res.SessionID)
	require.True(t, res.Synthetic)

	require.Contains(t, sink.Sessions, "state-1")
	require.Contains(t, sink.Sessions, "state-2")

	s1 := sink.Sessions["state-1"]
	require.Equal(t, Name, s1.Agent)
	require.NotEmpty(t, s1.DeviceID)
	require.NotEqual(t, "local", s1.DeviceID)
	require.NotNil(t, s1.FirstPrompt)
	require.Equal(t, "first prompt one", *s1.FirstPrompt)
	require.NotNil(t, s1.Model)
	require.Equal(t, "claude-sonnet-4-6", *s1.Model)
	require.NotNil(t, s1.ParentSessionID)
	require.Equal(t, "parent-state-1", *s1.ParentSessionID)
	require.Len(t, sink.Turns["state-1"], 2)
	require.Len(t, sink.Tools["state-1"], 1)
	require.Equal(t, "Read", sink.Tools["state-1"][0].Name)

	s2 := sink.Sessions["state-2"]
	require.NotNil(t, s2.Model)
	require.Equal(t, "claude-opus-4-7", *s2.Model)
	require.Len(t, sink.Turns["state-2"], 2)

	res2, err := imp.Import(ctx, dbPath, sink, importer.ImportOptions{})
	require.NoError(t, err)
	require.True(t, res2.Skipped)
	// Seen-skip path is already gated on Skipped; it does not set Synthetic.
	require.False(t, res2.Synthetic)
}

func TestStateDBMergeYieldsToTranscript(t *testing.T) {
	ctx := context.Background()
	t.Setenv("PROSA_HOME", filepath.Join(t.TempDir(), "prosa-home"))

	hermesHome := filepath.Join(t.TempDir(), ".hermes")
	sessionsDir := filepath.Join(hermesHome, "sessions")
	require.NoError(t, os.MkdirAll(sessionsDir, 0o755))

	base := time.Date(2026, 5, 30, 7, 0, 0, 0, time.UTC)
	rows := []hermesStateRow{
		{
			id:        "S",
			model:     "claude-sonnet-4-6",
			startedAt: float64(base.Unix()),
			messages: []hermesStateMessage{
				{role: "user", content: "state truncated", timestamp: float64(base.Unix())},
			},
		},
	}
	dbPath := buildHermesStateDB(t, hermesHome, rows)

	jsonlPath := filepath.Join(sessionsDir, "S.jsonl")
	writeJSONLFixture(t, jsonlPath, []map[string]any{
		{"role": "user", "content": "richer first prompt", "timestamp": float64(base.Unix())},
		{
			"role": "assistant", "content": "richer reply",
			"timestamp":   float64(base.Add(5 * time.Second).Unix()),
			"model":       "claude-sonnet-4-6",
			"token_count": 17,
		},
		{
			"role": "user", "content": "follow-up",
			"timestamp": float64(base.Add(10 * time.Second).Unix()),
		},
	})

	sink := newSink()
	imp := New()

	// state.db import must skip S because the sibling jsonl has more messages.
	res, err := imp.Import(ctx, dbPath, sink, importer.ImportOptions{})
	require.NoError(t, err)
	require.False(t, res.Skipped)
	require.NotContains(t, sink.Sessions, "S", "state.db Import must defer to sibling transcript")

	res2, err := imp.Import(ctx, jsonlPath, sink, importer.ImportOptions{})
	require.NoError(t, err)
	require.False(t, res2.Skipped)
	require.Equal(t, "S", res2.SessionID)

	s := sink.Sessions["S"]
	require.Equal(t, Name, s.Agent)
	require.NotNil(t, s.FirstPrompt)
	require.Equal(t, "richer first prompt", *s.FirstPrompt)
	require.Len(t, sink.Turns["S"], 3) // user + assistant + user
}

// TestImportStateDBProjectsJSONL verifies that state.db sessions land as
// per-session JSONL raws (not duplicated .db snapshots), and that the
// hidden message-level columns the canonical Turn projection ignores
// (`tool_call_id`, `tool_name`, `finish_reason`, `reasoning*`, `codex_*`)
// survive into the projected JSONL byte-for-byte so a future cut can
// recover them without re-reading the original state.db.
func TestImportStateDBProjectsJSONL(t *testing.T) {
	ctx := context.Background()
	prosaHome := filepath.Join(t.TempDir(), "prosa-home")
	t.Setenv("PROSA_HOME", prosaHome)

	hermesHome := filepath.Join(t.TempDir(), ".hermes")
	require.NoError(t, os.MkdirAll(filepath.Join(hermesHome, "sessions"), 0o755))

	base := time.Date(2026, 5, 30, 6, 0, 0, 0, time.UTC)
	rows := []hermesStateRow{
		{
			id:        "rich-1",
			parentID:  "parent-rich-1",
			model:     "claude-sonnet-4-6",
			startedAt: float64(base.Unix()),
			messages: []hermesStateMessage{
				{
					role:      "user",
					content:   "rich prompt one",
					timestamp: float64(base.Unix()),
				},
				{
					role:                "assistant",
					content:             "rich reply one",
					timestamp:           float64(base.Add(5 * time.Second).Unix()),
					toolCalls:           `[{"name":"Read"}]`,
					toolCallID:          "call-abc",
					toolName:            "Read",
					tokenCount:          ptrInt64(17),
					finishReason:        "stop",
					reasoning:           "internal scratchpad",
					reasoningContent:    "more detailed reasoning",
					reasoningDetails:    `{"steps":["a","b"]}`,
					codexReasoningItems: `[{"id":1,"text":"hmm"}]`,
					codexMessageItems:   `[{"type":"final"}]`,
				},
			},
		},
		{
			id:        "plain-2",
			model:     "claude-opus-4-7",
			startedAt: float64(base.Add(time.Hour).Unix()),
			messages: []hermesStateMessage{
				{role: "user", content: "plain prompt", timestamp: float64(base.Add(time.Hour).Unix())},
				{
					role: "assistant", content: "plain reply",
					timestamp:  float64(base.Add(time.Hour + 5*time.Second).Unix()),
					tokenCount: ptrInt64(19),
				},
			},
		},
	}
	dbPath := buildHermesStateDB(t, hermesHome, rows)

	sink := newSink()
	res, err := New().Import(ctx, dbPath, sink, importer.ImportOptions{})
	require.NoError(t, err)
	require.False(t, res.Skipped)
	require.True(t, res.Synthetic)

	rich := sink.Sessions["rich-1"]
	require.NotEmpty(t, rich.RawPath, "state.db session must persist a per-session raw artifact")
	require.True(t, strings.HasSuffix(rich.RawPath, ".jsonl"),
		"state.db raw must be a projected JSONL, got %q", rich.RawPath)
	require.NotContains(t, rich.RawPath, ".db",
		"state.db raw must not be a copied SQLite file")
	require.FileExists(t, rich.RawPath)
	require.Equal(t, "hermes", filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(rich.RawPath)))),
		"raw lives under raw/hermes/<YYYY>/<MM>/<id>.jsonl")

	// raw_hash / raw_size now describe the projected JSONL, not the state.db.
	contents, err := os.ReadFile(rich.RawPath)
	require.NoError(t, err)
	require.Equal(t, int64(len(contents)), rich.RawSize)
	sum := sha256.Sum256(contents)
	require.Equal(t, hex.EncodeToString(sum[:]), rich.RawHash)

	// Two messages → two JSONL lines, no trailing newline.
	lines := strings.Split(strings.TrimRight(string(contents), "\n"), "\n")
	require.Len(t, lines, 2)

	// The assistant line must preserve every hidden column verbatim so a
	// future cut can read them back without the original state.db.
	var assistant map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &assistant))
	require.Equal(t, `"assistant"`, string(assistant["role"]))
	require.Equal(t, `"call-abc"`, string(assistant["tool_call_id"]))
	require.Equal(t, `"Read"`, string(assistant["tool_name"]))
	require.Equal(t, `"stop"`, string(assistant["finish_reason"]))
	require.Equal(t, `"internal scratchpad"`, string(assistant["reasoning"]))
	require.Equal(t, `"more detailed reasoning"`, string(assistant["reasoning_content"]))
	require.JSONEq(t, `{"steps":["a","b"]}`, string(assistant["reasoning_details"]))
	require.JSONEq(t, `[{"id":1,"text":"hmm"}]`, string(assistant["codex_reasoning_items"]))
	require.JSONEq(t, `[{"type":"final"}]`, string(assistant["codex_message_items"]))
	require.JSONEq(t, `[{"name":"Read"}]`, string(assistant["tool_calls"]))

	// The plain session must NOT carry the hidden columns (omitempty keeps
	// the JSONL compact and stable across Hermes builds whose schema
	// lacks those columns at all).
	plain := sink.Sessions["plain-2"]
	plainContents, err := os.ReadFile(plain.RawPath)
	require.NoError(t, err)
	plainLines := strings.Split(strings.TrimRight(string(plainContents), "\n"), "\n")
	require.Len(t, plainLines, 2)
	var plainAssistant map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(plainLines[1]), &plainAssistant))
	require.NotContains(t, plainAssistant, "tool_call_id")
	require.NotContains(t, plainAssistant, "reasoning")
	require.NotContains(t, plainAssistant, "codex_reasoning_items")
}

// TestImportStateDBUsesSessionTokenCounters pins the mapping from Hermes's
// session-level counters onto the canonical aggregate. Two things are easy to
// get wrong and both are asserted here: InputTokens is the cache-inclusive
// sum, because Hermes stores uncached input only, and reasoning_tokens stays
// out of OutputTokens, because Hermes already counts it there.
func TestImportStateDBUsesSessionTokenCounters(t *testing.T) {
	ctx := context.Background()
	t.Setenv("PROSA_HOME", filepath.Join(t.TempDir(), "prosa-home"))

	hermesHome := filepath.Join(t.TempDir(), ".hermes")
	require.NoError(t, os.MkdirAll(filepath.Join(hermesHome, "sessions"), 0o755))

	base := time.Date(2026, 8, 1, 9, 0, 0, 0, time.UTC)
	dbPath := buildHermesStateDB(t, hermesHome, []hermesStateRow{{
		id: "usage-1", model: "gpt-5.5", startedAt: float64(base.Unix()),
		inputTokens: 100, outputTokens: 20, cacheRead: 1000, cacheWrite: 50, reasoning: 7,
		messages: []hermesStateMessage{
			{role: "user", content: "prompt", timestamp: float64(base.Unix())},
			{
				role: "assistant", content: "answer",
				timestamp: float64(base.Add(time.Second).Unix()),
				// A stale per-message count must lose to the session row.
				tokenCount: ptrInt64(3),
			},
		},
	}})

	sink := newSink()
	_, err := New().Import(ctx, dbPath, sink, importer.ImportOptions{})
	require.NoError(t, err)

	usage := sink.Sessions["usage-1"].Usage
	require.NotNil(t, usage)
	require.Equal(t, int64(1150), usage.InputTokens, "input must include cache read and cache write")
	require.Equal(t, int64(20), usage.OutputTokens, "reasoning is already inside output")
	require.Equal(t, int64(1000), usage.CacheReadTokens)
	require.Equal(t, int64(1000), usage.CachedTokens)
	require.Equal(t, int64(50), usage.CacheCreationTokens)
	require.Equal(t, int64(1170), usage.TotalTokens)
}

// TestImportStateDBProjectsUsageProvenance covers the raw side of the same
// change: the counters prosa derives usage from must be visible in the
// preserved artifact, so the projection leads with a session_usage line.
func TestImportStateDBProjectsUsageProvenance(t *testing.T) {
	ctx := context.Background()
	t.Setenv("PROSA_HOME", filepath.Join(t.TempDir(), "prosa-home"))

	hermesHome := filepath.Join(t.TempDir(), ".hermes")
	require.NoError(t, os.MkdirAll(filepath.Join(hermesHome, "sessions"), 0o755))

	base := time.Date(2026, 8, 2, 9, 0, 0, 0, time.UTC)
	dbPath := buildHermesStateDB(t, hermesHome, []hermesStateRow{{
		id: "prov-1", model: "gpt-5.5", startedAt: float64(base.Unix()),
		inputTokens: 11, outputTokens: 22, cacheRead: 33, cacheWrite: 44, reasoning: 55,
		messages: []hermesStateMessage{
			{role: "user", content: "prompt", timestamp: float64(base.Unix())},
		},
	}})

	sink := newSink()
	_, err := New().Import(ctx, dbPath, sink, importer.ImportOptions{})
	require.NoError(t, err)

	sess := sink.Sessions["prov-1"]
	contents, err := os.ReadFile(sess.RawPath)
	require.NoError(t, err)
	lines := strings.Split(string(contents), "\n")
	require.Len(t, lines, 2, "one usage line then one message line")
	require.JSONEq(t,
		`{"type":"session_usage","data":{"input_tokens":11,"output_tokens":22,`+
			`"cache_read_tokens":33,"cache_write_tokens":44,"reasoning_tokens":55}}`,
		lines[0],
	)
	require.Contains(t, lines[1], `"role":"user"`)

	// The hash must still describe the bytes actually written.
	require.Equal(t, int64(len(contents)), sess.RawSize)
	sum := sha256.Sum256(contents)
	require.Equal(t, hex.EncodeToString(sum[:]), sess.RawHash)
}

// TestImportStateDBZeroCountersStayAdmitted guards the sessions that carry no
// usage at all. Claiming a usage event was seen would classify them
// ExplicitZero, and the import policy drops those outright — so a session
// that exists today would silently vanish from the store.
func TestImportStateDBZeroCountersStayAdmitted(t *testing.T) {
	ctx := context.Background()
	t.Setenv("PROSA_HOME", filepath.Join(t.TempDir(), "prosa-home"))

	hermesHome := filepath.Join(t.TempDir(), ".hermes")
	require.NoError(t, os.MkdirAll(filepath.Join(hermesHome, "sessions"), 0o755))

	base := time.Date(2026, 8, 3, 9, 0, 0, 0, time.UTC)
	dbPath := buildHermesStateDB(t, hermesHome, []hermesStateRow{{
		id: "zero-1", model: "gpt-5.5", startedAt: float64(base.Unix()),
		messages: []hermesStateMessage{
			{role: "user", content: "prompt", timestamp: float64(base.Unix())},
		},
	}})

	sink := newSink()
	_, err := New().Import(ctx, dbPath, sink, importer.ImportOptions{})
	require.NoError(t, err)

	sess, ok := sink.Sessions["zero-1"]
	require.True(t, ok, "a session with no counters must still be imported")
	require.Nil(t, sess.Usage)

	contents, err := os.ReadFile(sess.RawPath)
	require.NoError(t, err)
	require.NotContains(t, string(contents), "session_usage",
		"no counters means no provenance line to project")
}

// TestImportStateDBWithoutUsageColumns exercises the NULL-placeholder
// projection: a Hermes build predating the session counters must still
// import, falling back to the per-message token_count it does have.
func TestImportStateDBWithoutUsageColumns(t *testing.T) {
	ctx := context.Background()
	t.Setenv("PROSA_HOME", filepath.Join(t.TempDir(), "prosa-home"))

	hermesHome := filepath.Join(t.TempDir(), ".hermes")
	require.NoError(t, os.MkdirAll(filepath.Join(hermesHome, "sessions"), 0o755))

	base := time.Date(2026, 8, 4, 9, 0, 0, 0, time.UTC)
	dbPath := buildLegacyHermesStateDB(t, hermesHome, []hermesStateRow{{
		id: "legacy-1", model: "claude-opus-4-7", startedAt: float64(base.Unix()),
		messages: []hermesStateMessage{
			{role: "user", content: "prompt", timestamp: float64(base.Unix()), tokenCount: ptrInt64(9)},
		},
	}})

	sink := newSink()
	_, err := New().Import(ctx, dbPath, sink, importer.ImportOptions{})
	require.NoError(t, err)

	sess, ok := sink.Sessions["legacy-1"]
	require.True(t, ok)
	require.NotNil(t, sess.Usage)
	require.Equal(t, int64(9), sess.Usage.TotalTokens)
	require.Zero(t, sess.Usage.InputTokens, "the old column carries no input/output split")
}

// TestImportStateDBNoLongerCopiesFullDB is the explicit regression guard
// for issue #235: after importing a state.db, no `.db` files may exist
// anywhere under the prosa raw tree.
func TestImportStateDBNoLongerCopiesFullDB(t *testing.T) {
	ctx := context.Background()
	prosaHome := filepath.Join(t.TempDir(), "prosa-home")
	t.Setenv("PROSA_HOME", prosaHome)

	hermesHome := filepath.Join(t.TempDir(), ".hermes")
	require.NoError(t, os.MkdirAll(filepath.Join(hermesHome, "sessions"), 0o755))

	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	rows := []hermesStateRow{
		{
			id: "no-db-1", model: "claude-sonnet-4-6", startedAt: float64(base.Unix()),
			messages: []hermesStateMessage{
				{role: "user", content: "hi", timestamp: float64(base.Unix())},
				{role: "assistant", content: "hello", timestamp: float64(base.Add(time.Second).Unix()), tokenCount: ptrInt64(2)},
			},
		},
	}
	dbPath := buildHermesStateDB(t, hermesHome, rows)

	sink := newSink()
	_, err := New().Import(ctx, dbPath, sink, importer.ImportOptions{})
	require.NoError(t, err)

	rawRoot := filepath.Join(prosaHome, "raw", "hermes")
	var dbFiles []string
	err = filepath.WalkDir(rawRoot, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() && filepath.Ext(p) == ".db" {
			dbFiles = append(dbFiles, p)
		}
		return nil
	})
	require.NoError(t, err)
	require.Empty(t, dbFiles, "state.db must not be copied into the raw tree")
}

// TestImportStateDBProjectionDeterministic guards against accidental
// non-determinism in the JSONL projection (e.g. swapping a tagged
// struct for a map[string]any would randomize key order and break
// idempotency-by-hash). Importing the same state.db into two separate
// prosa homes must produce byte-identical projected JSONL.
func TestImportStateDBProjectionDeterministic(t *testing.T) {
	hermesHome := filepath.Join(t.TempDir(), ".hermes")
	require.NoError(t, os.MkdirAll(filepath.Join(hermesHome, "sessions"), 0o755))

	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	rows := []hermesStateRow{
		{
			id: "det-1", model: "claude-sonnet-4-6", startedAt: float64(base.Unix()),
			inputTokens: 12, outputTokens: 3, cacheRead: 400, cacheWrite: 5, reasoning: 1,
			messages: []hermesStateMessage{
				{
					role: "assistant", content: "answer",
					timestamp:        float64(base.Unix()),
					toolCalls:        `[{"name":"Read"}]`,
					reasoning:        "scratchpad",
					reasoningContent: "longer reasoning",
					reasoningDetails: `{"k":1}`,
					tokenCount:       ptrInt64(7),
				},
			},
		},
	}
	dbPath := buildHermesStateDB(t, hermesHome, rows)

	importAndReadRaw := func() ([]byte, string, int64) {
		ctx := context.Background()
		t.Setenv("PROSA_HOME", filepath.Join(t.TempDir(), "prosa-home"))
		sink := newSink()
		_, err := New().Import(ctx, dbPath, sink, importer.ImportOptions{})
		require.NoError(t, err)
		sess := sink.Sessions["det-1"]
		raw, err := os.ReadFile(sess.RawPath)
		require.NoError(t, err)
		return raw, sess.RawHash, sess.RawSize
	}

	rawA, hashA, sizeA := importAndReadRaw()
	rawB, hashB, sizeB := importAndReadRaw()
	require.Equal(t, rawA, rawB, "projected JSONL must be byte-identical across runs")
	require.Equal(t, hashA, hashB)
	require.Equal(t, sizeA, sizeB)
}

// TestImportStateDBContentWithTrailingNonJSON is the regression guard for
// the marshal failure that broke `prosa sync` after the per-session JSONL
// projection landed: Hermes tool results sometimes store a JSON object/array
// followed by trailing prose (e.g. `{...}\n\n[Hint: ...]`). That value leads
// with `{`/`[` but is not a single JSON value, so passing it through as a
// json.RawMessage made the projection's re-marshal abort the whole state.db
// import with "invalid character '[' after top-level value". The import must
// instead complete, store the message content as a valid JSON string, and
// leave the canonical session/turns untouched.
func TestImportStateDBContentWithTrailingNonJSON(t *testing.T) {
	ctx := context.Background()
	prosaHome := filepath.Join(t.TempDir(), "prosa-home")
	t.Setenv("PROSA_HOME", prosaHome)

	hermesHome := filepath.Join(t.TempDir(), ".hermes")
	require.NoError(t, os.MkdirAll(filepath.Join(hermesHome, "sessions"), 0o755))

	// A real shape from the homebox: a JSON object then a blank line then a
	// `[Hint: ...]` line. Leads with `{`, but is not a single JSON value.
	trailing := "{\"total_count\": 50, \"truncated\": true}\n\n" +
		"[Hint: Results truncated. Use offset=50 to see more.]"
	// And the array-leading variant, to cover the `[` branch too.
	arrayTrailing := "[1, 2, 3] trailing words"

	base := time.Date(2026, 5, 14, 21, 24, 54, 0, time.UTC)
	rows := []hermesStateRow{
		{
			id: "trailing-1", model: "claude-sonnet-4-6", startedAt: float64(base.Unix()),
			messages: []hermesStateMessage{
				{role: "user", content: "do the search", timestamp: float64(base.Unix())},
				{role: "tool", content: trailing, timestamp: float64(base.Add(time.Second).Unix())},
				{role: "tool", content: arrayTrailing, timestamp: float64(base.Add(2 * time.Second).Unix())},
				{
					role: "assistant", content: "done",
					timestamp:  float64(base.Add(3 * time.Second).Unix()),
					tokenCount: ptrInt64(11),
				},
			},
		},
	}
	dbPath := buildHermesStateDB(t, hermesHome, rows)

	sink := newSink()
	// The whole-file import must not abort on the malformed rows.
	_, err := New().Import(ctx, dbPath, sink, importer.ImportOptions{})
	require.NoError(t, err)

	sess := sink.Sessions["trailing-1"]
	require.NotEmpty(t, sess.RawPath)

	contents, err := os.ReadFile(sess.RawPath)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimRight(string(contents), "\n"), "\n")
	require.Len(t, lines, 4)

	// Every projected line is a single valid JSON object that round-trips.
	for i, line := range lines {
		require.True(t, json.Valid([]byte(line)), "line %d is not valid JSON: %s", i, line)
	}

	// The malformed content survives as a JSON string carrying the original
	// bytes verbatim — recoverable, just not parsed as structured JSON.
	var objTool map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &objTool))
	var gotContent string
	require.NoError(t, json.Unmarshal(objTool["content"], &gotContent))
	require.Equal(t, trailing, gotContent)

	var arrTool map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(lines[2]), &arrTool))
	var gotArray string
	require.NoError(t, json.Unmarshal(arrTool["content"], &gotArray))
	require.Equal(t, arrayTrailing, gotArray)

	// Canonical projection is unaffected: only the user/assistant turns land,
	// the tool rows contribute nothing.
	turns := sink.Turns["trailing-1"]
	require.Len(t, turns, 2)
	require.Equal(t, "user", turns[0].Role)
	require.Equal(t, "assistant", turns[1].Role)
}

// TestImportJSONLSanitizesFirstPrompt covers the bug where hermes user
// records carrying ANSI escapes and/or <local-command-stdout> wrappers
// leaked into FirstPrompt as garbled bytes.
func TestImportJSONLSanitizesFirstPrompt(t *testing.T) {
	ctx := context.Background()
	t.Setenv("PROSA_HOME", filepath.Join(t.TempDir(), "prosa-home"))

	sessionsDir := filepath.Join(t.TempDir(), ".hermes", "sessions")
	require.NoError(t, os.MkdirAll(sessionsDir, 0o755))
	src := filepath.Join(sessionsDir, "sess-dirty.jsonl")

	base := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	dirtyText := "<local-command-stdout>Set model to \x1b[1mclaude\x1b[22m</local-command-stdout>\n" +
		"now refactor the sync"
	writeJSONLFixture(t, src, []map[string]any{
		{"role": "user", "content": dirtyText, "timestamp": float64(base.Unix()), "token_count": 5},
		{"role": "assistant", "content": "ok", "timestamp": float64(base.Add(time.Second).Unix()), "model": "claude-sonnet-4-6", "token_count": 1},
	})

	sink := newSink()
	res, err := New().Import(ctx, src, sink, importer.ImportOptions{})
	require.NoError(t, err)
	require.False(t, res.Skipped)
	s := sink.Sessions["sess-dirty"]
	require.NotNil(t, s.FirstPrompt)
	require.Equal(t, "now refactor the sync", *s.FirstPrompt)
}

func TestSiblingChecksSkipSpecialFiles(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, syscall.Mkfifo(filepath.Join(dir, "one.jsonl"), 0o600))
	path := filepath.Join(dir, "session_one.json")
	require.NoError(t, os.Symlink("/dev/zero", path))
	require.False(t, siblingHasMore(t.Context(), dir, "one", sql.NullInt64{}))
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.WriteFile(path, []byte(`{"id":"one","messages":[{},{}]}`), 0o600))
	require.True(t, siblingHasMore(t.Context(), dir, "one", sql.NullInt64{Int64: 1, Valid: true}))
}
