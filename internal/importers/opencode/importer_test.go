package opencode

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/importers/importertest"
	"github.com/c3-oss/prosa/pkg/importer"
	"github.com/c3-oss/prosa/pkg/session"
)

func TestWalkSelectsSessionDatabases(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{
		"opencode.db",
		"opencode-beta.db",
		"opencode-next.db",
		"opencode.db-wal",
		"opencode.db-shm",
		"notes.txt",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte("x"), 0o644))
	}
	require.NoError(t, os.Mkdir(filepath.Join(root, "snapshot"), 0o755))

	got, err := New().Walk(context.Background(), root)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{
		filepath.Join(root, "opencode.db"),
		filepath.Join(root, "opencode-beta.db"),
	}, got)

	missing, err := New().Walk(context.Background(), filepath.Join(root, "absent"))
	require.NoError(t, err)
	require.Empty(t, missing)
}

func TestDefaultRootsFollowDataHome(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	require.Equal(t, []string{filepath.Join(data, "opencode")}, New().DefaultRoots())
	require.Equal(t, []string{data}, New().RootsUnder(data))
}

func TestImportV2ProjectsSession(t *testing.T) {
	t.Setenv("PROSA_HOME", t.TempDir())
	dir := t.TempDir()
	created := time.Date(2026, 5, 2, 15, 4, 5, 0, time.UTC).UnixMilli()
	updated := created + 60_000
	db := buildDB(t, filepath.Join(dir, "opencode.db"), `
		CREATE TABLE session_v2 (
			id TEXT PRIMARY KEY,
			parent_id TEXT,
			directory TEXT,
			model TEXT,
			time_created INTEGER,
			time_updated INTEGER,
			cost REAL,
			tokens_input INTEGER,
			tokens_output INTEGER,
			tokens_reasoning INTEGER,
			tokens_cache_read INTEGER,
			tokens_cache_write INTEGER
		);
		CREATE TABLE session_message (
			id TEXT PRIMARY KEY,
			session_id TEXT,
			type TEXT,
			seq INTEGER,
			time_created INTEGER,
			data TEXT
		);
		CREATE TABLE session_part (
			message_id TEXT,
			session_id TEXT,
			ordinal INTEGER,
			type TEXT,
			data TEXT
		);
		CREATE TABLE credential (id TEXT PRIMARY KEY, secret TEXT);
	`, []string{
		`INSERT INTO credential (id, secret) VALUES ('cred', 'super-secret-token')`,
		`INSERT INTO session_v2 (id, parent_id, directory, model, time_created, time_updated, cost,
			tokens_input, tokens_output, tokens_reasoning, tokens_cache_read, tokens_cache_write)
		 VALUES ('ses_child', 'ses_parent', '` + dir + `', '{"id":"claude-sonnet","providerID":"anthropic"}',
			` + itoa(created) + `, ` + itoa(updated) + `, 0.5, 10, 3, 2, 4, 1)`,
		`INSERT INTO session_message (id, session_id, type, seq, time_created, data) VALUES
			('msg_user', 'ses_child', 'user', 0, ` + itoa(created) + `, '{"text":"fix the importer"}'),
			('msg_asst', 'ses_child', 'assistant', 1, ` + itoa(updated) + `,
				'{"model":{"id":"claude-sonnet","providerID":"anthropic"},"content":[
					{"type":"text","text":"done"},
					{"type":"reasoning","text":"looked at the file"},
					{"type":"tool","name":"read","state":{"status":"completed","output":"package main"}}
				],"tokens":{"input":10,"output":3,"reasoning":2,"cache":{"read":4,"write":1}}}')`,
	})

	sink := importertest.NewSink()
	res, err := New().Import(context.Background(), db, sink, importer.ImportOptions{})
	require.NoError(t, err)
	require.True(t, res.Synthetic)
	require.False(t, res.Skipped)

	got := sink.Sessions["ses_child"]
	require.Equal(t, "opencode", got.Agent)
	require.Equal(t, "ses_parent", *got.ParentSessionID)
	require.Equal(t, dir, *got.ProjectPath)
	require.Equal(t, "claude-sonnet", *got.Model)
	require.Equal(t, "fix the importer", *got.FirstPrompt)
	require.Equal(t, time.UnixMilli(created).UTC(), got.StartedAt)
	require.Equal(t, time.UnixMilli(updated).UTC(), got.LastActivityAt)
	require.Equal(t, session.TokenUsage{
		TotalTokens: 20, InputTokens: 15, OutputTokens: 5,
		CachedTokens: 4, CacheReadTokens: 4, CacheCreationTokens: 1,
	}, *got.Usage)
	require.Equal(t, session.RequestCoverageComplete, got.RequestCoverage)
	require.Len(t, got.Requests, 1)
	require.Equal(t, "msg_asst", got.Requests[0].ID)
	require.Equal(t, int64(15), *got.Requests[0].PromptTokens)
	require.Equal(t, "anthropic", *got.Requests[0].Provider)
	require.Equal(t, got.Usage, &got.Requests[0].Usage)

	require.Equal(t, []session.Turn{
		{Role: "user", Content: "fix the importer", Timestamp: time.UnixMilli(created).UTC(), Kind: session.KindMessage},
		{Role: "assistant", Content: "done", Timestamp: time.UnixMilli(updated).UTC(), Kind: session.KindMessage},
		{Role: "assistant", Content: "looked at the file", Timestamp: time.UnixMilli(updated).UTC(), Kind: session.KindThinking},
		{Role: "tool", Content: "package main", Timestamp: time.UnixMilli(updated).UTC(), Kind: session.KindToolResult, ToolName: "read"},
	}, sink.Turns["ses_child"])
	require.ElementsMatch(t, []session.ToolUsage{{Name: "read", Count: 1}}, sink.Tools["ses_child"])

	raw, err := os.ReadFile(got.RawPath)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "super-secret-token")
	require.Contains(t, string(raw), `"type":"session_usage"`)
	require.True(t, strings.HasSuffix(got.RawPath, "ses_child.jsonl"))
	require.Equal(t, sink.Hashes["ses_child"], got.RawHash)
}

func TestImportUsesPartsWhenContentIsEmpty(t *testing.T) {
	t.Setenv("PROSA_HOME", t.TempDir())
	db := buildDB(t, filepath.Join(t.TempDir(), "opencode.db"), v2Schema(), []string{
		`INSERT INTO session_v2 (id, time_created, tokens_input, tokens_output, tokens_reasoning, tokens_cache_read, tokens_cache_write)
		 VALUES ('ses_parts', 1700000000000, 0, 0, 0, 0, 0)`,
		`INSERT INTO session_message (id, session_id, type, seq, time_created, data) VALUES
			('msg_u', 'ses_parts', 'user', 0, 1700000000000, '{"text":"where is it"}'),
			('msg_a', 'ses_parts', 'assistant', 1, 1700000001000, '{"content":[],"tokens":{"input":2,"output":1,"reasoning":0,"cache":{"read":0,"write":0}}}')`,
		`INSERT INTO session_part (message_id, session_id, ordinal, type, data) VALUES
			('msg_a', 'ses_parts', 0, 'text', '{"type":"text","text":"in parse.go"}')`,
	})
	sink := importertest.NewSink()
	_, err := New().Import(context.Background(), db, sink, importer.ImportOptions{})
	require.NoError(t, err)
	require.Equal(t, "in parse.go", sink.Turns["ses_parts"][1].Content)
	require.Equal(t, session.RequestCoverageComplete, sink.Sessions["ses_parts"].RequestCoverage)
	require.Equal(t, int64(2), sink.Sessions["ses_parts"].Usage.InputTokens)
}

func TestImportPartialCoverageWhenRowExceedsRequests(t *testing.T) {
	t.Setenv("PROSA_HOME", t.TempDir())
	db := buildDB(t, filepath.Join(t.TempDir(), "opencode.db"), v2Schema(), []string{
		`INSERT INTO session_v2 (id, time_created, tokens_input, tokens_output, tokens_reasoning, tokens_cache_read, tokens_cache_write)
		 VALUES ('ses_gap', 1700000000000, 10, 1, 0, 0, 0)`,
		`INSERT INTO session_message (id, session_id, type, seq, time_created, data) VALUES
			('msg_a', 'ses_gap', 'assistant', 0, 1700000000000, '{"tokens":{"input":4,"output":1,"reasoning":0,"cache":{"read":0,"write":0}}}')`,
	})
	sink := importertest.NewSink()
	_, err := New().Import(context.Background(), db, sink, importer.ImportOptions{})
	require.NoError(t, err)
	got := sink.Sessions["ses_gap"]
	require.Equal(t, session.RequestCoveragePartial, got.RequestCoverage)
	require.Equal(t, int64(10), got.Usage.InputTokens)
	require.Equal(t, int64(4), got.Requests[0].Usage.InputTokens)
}

func TestImportV1UsesStepFinishAndSkipsDuplicateV2(t *testing.T) {
	t.Setenv("PROSA_HOME", t.TempDir())
	db := buildDB(t, filepath.Join(t.TempDir(), "opencode.db"), v2Schema()+v1Schema(), []string{
		`INSERT INTO session_v2 (id, time_created, tokens_input, tokens_output, tokens_reasoning, tokens_cache_read, tokens_cache_write)
		 VALUES ('ses_both', 1700000000000, 1, 1, 0, 0, 0)`,
		`INSERT INTO session_message (id, session_id, type, seq, time_created, data) VALUES
			('msg_v2', 'ses_both', 'user', 0, 1700000000000, '{"text":"from v2"}')`,
		`INSERT INTO session (id, time_created, tokens_input, tokens_output, tokens_reasoning, tokens_cache_read, tokens_cache_write) VALUES
			('ses_both', 1700000000000, 9, 9, 0, 0, 0),
			('ses_old', 1700000000000, 5, 2, 1, 3, 0)`,
		`INSERT INTO message (id, session_id, time_created, data) VALUES
			('msg_old_user', 'ses_old', 1700000000000, '{"role":"user"}'),
			('msg_old_asst', 'ses_old', 1700000002000, '{"role":"assistant","modelID":"gpt-5","providerID":"openai","tokens":{"input":99,"output":99,"reasoning":0,"cache":{"read":0,"write":0}}}')`,
		`INSERT INTO part (id, message_id, session_id, time_created, data) VALUES
			('prt_text', 'msg_old_user', 'ses_old', 1700000000000, '{"type":"text","text":"from v1"}'),
			('prt_finish', 'msg_old_asst', 'ses_old', 1700000002000, '{"type":"step-finish","tokens":{"input":5,"output":2,"reasoning":1,"cache":{"read":3,"write":0}}}')`,
	})
	sink := importertest.NewSink()
	_, err := New().Import(context.Background(), db, sink, importer.ImportOptions{})
	require.NoError(t, err)
	require.Equal(t, "from v2", sink.Turns["ses_both"][0].Content)
	require.Equal(t, int64(1), sink.Sessions["ses_both"].Usage.InputTokens)

	old := sink.Sessions["ses_old"]
	require.Equal(t, "gpt-5", *old.Model)
	require.Equal(t, "openai", *old.Requests[0].Provider)
	require.Equal(t, "from v1", *old.FirstPrompt)
	require.Equal(t, session.RequestCoverageComplete, old.RequestCoverage)
	require.Len(t, old.Requests, 1)
	require.Equal(t, int64(8), old.Usage.InputTokens)
	require.Equal(t, int64(3), old.Usage.OutputTokens)
	require.NotContains(t, sink.Hashes, "ses_both-dup")
}

func TestImportIdempotentUntilOneSessionChanges(t *testing.T) {
	t.Setenv("PROSA_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "opencode.db")
	db := buildDB(t, path, v2Schema(), []string{
		`INSERT INTO session_v2 (id, time_created, tokens_input, tokens_output, tokens_reasoning, tokens_cache_read, tokens_cache_write) VALUES
			('ses_a', 1700000000000, 1, 0, 0, 0, 0),
			('ses_b', 1700000000000, 1, 0, 0, 0, 0)`,
		`INSERT INTO session_message (id, session_id, type, seq, time_created, data) VALUES
			('msg_a', 'ses_a', 'user', 0, 1700000000000, '{"text":"alpha"}'),
			('msg_b', 'ses_b', 'user', 0, 1700000000000, '{"text":"beta"}')`,
	})
	sink := &countingSink{Sink: importertest.NewSink(), writes: map[string]int{}}
	res, err := New().Import(context.Background(), db, sink, importer.ImportOptions{})
	require.NoError(t, err)
	require.False(t, res.Skipped)
	require.Equal(t, 1, sink.writes["ses_a"])
	require.Equal(t, 1, sink.writes["ses_b"])

	res, err = New().Import(context.Background(), db, sink, importer.ImportOptions{})
	require.NoError(t, err)
	require.True(t, res.Skipped)
	require.Equal(t, 1, sink.writes["ses_a"])

	sqlDB, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	_, err = sqlDB.Exec(`UPDATE session_message SET data = '{"text":"beta changed"}' WHERE id = 'msg_b'`)
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	res, err = New().Import(context.Background(), db, sink, importer.ImportOptions{})
	require.NoError(t, err)
	require.False(t, res.Skipped)
	require.Equal(t, 1, sink.writes["ses_a"])
	require.Equal(t, 2, sink.writes["ses_b"])
	require.Equal(t, "beta changed", *sink.Sessions["ses_b"].FirstPrompt)
}

func TestImportMalformedRowDoesNotDropTheSession(t *testing.T) {
	t.Setenv("PROSA_HOME", t.TempDir())
	var logs bytes.Buffer
	db := buildDB(t, filepath.Join(t.TempDir(), "opencode.db"), v2Schema(), []string{
		`INSERT INTO session_v2 (id, time_created, tokens_input, tokens_output, tokens_reasoning, tokens_cache_read, tokens_cache_write)
		 VALUES ('ses_bad', 1700000000000, 0, 0, 0, 0, 0)`,
		`INSERT INTO session_message (id, session_id, type, seq, time_created, data) VALUES
			('msg_good', 'ses_bad', 'user', 0, 1700000000000, '{"text":"still here"}'),
			('msg_bad', 'ses_bad', 'assistant', 1, 1700000001000, 'not-json')`,
		`INSERT INTO session_part (message_id, session_id, ordinal, type, data) VALUES
			('msg_bad', 'ses_bad', 0, 'text', '{"type":"text","text":"kept part"}')`,
	})
	sink := importertest.NewSink()
	_, err := New().Import(context.Background(), db, sink, importer.ImportOptions{
		Logger: slog.New(slog.NewTextHandler(&logs, nil)),
	})
	require.NoError(t, err)
	require.Equal(t, "still here", *sink.Sessions["ses_bad"].FirstPrompt)
	require.Equal(t, "kept part", sink.Turns["ses_bad"][1].Content)
	require.Contains(t, logs.String(), "malformed JSON rows dropped")
	require.Contains(t, logs.String(), "msg_bad")
}

func TestImportSkipsExplicitZeroUsage(t *testing.T) {
	t.Setenv("PROSA_HOME", t.TempDir())
	db := buildDB(t, filepath.Join(t.TempDir(), "opencode.db"), v2Schema(), []string{
		`INSERT INTO session_v2 (id, time_created, tokens_input, tokens_output, tokens_reasoning, tokens_cache_read, tokens_cache_write)
		 VALUES ('ses_zero', 1700000000000, 0, 0, 0, 0, 0)`,
		`INSERT INTO session_message (id, session_id, type, seq, time_created, data) VALUES
			('msg_a', 'ses_zero', 'assistant', 0, 1700000000000, '{"tokens":{"input":0,"output":0,"reasoning":0,"cache":{"read":0,"write":0}}}')`,
	})
	sink := importertest.NewSink()
	res, err := New().Import(context.Background(), db, sink, importer.ImportOptions{})
	require.NoError(t, err)
	require.True(t, res.Skipped)
	require.Equal(t, importer.SkipReasonNoUsage, res.SkipReason)
	require.NotContains(t, sink.Sessions, "ses_zero")
}

func TestImportMetadataChangeRewritesTheSession(t *testing.T) {
	t.Setenv("PROSA_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "opencode.db")
	db := buildDB(t, path, v2Schema(), []string{
		`INSERT INTO session_v2 (id, directory, time_created, tokens_input, tokens_output, tokens_reasoning, tokens_cache_read, tokens_cache_write)
		 VALUES ('ses_meta', '/old', 1714521600000, 1, 0, 0, 0, 0)`,
		`INSERT INTO session_message (id, session_id, type, seq, time_created, data) VALUES
			('msg_u', 'ses_meta', 'user', 0, 1714000000000, '{"text":"hello","model":{"id":"user-model"}}'),
			('msg_a', 'ses_meta', 'assistant', 1, 1714600000000, '{"model":{"id":"assistant-model"},"tokens":{"input":1,"output":0,"reasoning":0,"cache":{"read":0,"write":0}}}')`,
	})
	sink := &countingSink{Sink: importertest.NewSink(), writes: map[string]int{}}
	_, err := New().Import(context.Background(), db, sink, importer.ImportOptions{})
	require.NoError(t, err)
	require.Equal(t, "/old", *sink.Sessions["ses_meta"].ProjectPath)
	require.Equal(t, "assistant-model", *sink.Sessions["ses_meta"].Model)
	require.Equal(t, time.UnixMilli(1714521600000).UTC(), sink.Sessions["ses_meta"].StartedAt)

	sqlDB, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	_, err = sqlDB.Exec(`UPDATE session_v2 SET directory = '/new' WHERE id = 'ses_meta'`)
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	_, err = New().Import(context.Background(), db, sink, importer.ImportOptions{})
	require.NoError(t, err)
	require.Equal(t, 2, sink.writes["ses_meta"])
	require.Equal(t, "/new", *sink.Sessions["ses_meta"].ProjectPath)
}

func TestImportMixesStepFinishAndMessageTokens(t *testing.T) {
	t.Setenv("PROSA_HOME", t.TempDir())
	db := buildDB(t, filepath.Join(t.TempDir(), "opencode.db"), v2Schema()+v1Schema(), []string{
		`INSERT INTO session (id, time_created, tokens_input, tokens_output, tokens_reasoning, tokens_cache_read, tokens_cache_write)
		 VALUES ('ses_mix', 1700000000000, 6, 1, 0, 0, 0)`,
		`INSERT INTO message (id, session_id, time_created, data) VALUES
			('msg_step', 'ses_mix', 1700000000000, '{"role":"assistant","tokens":{"input":99,"output":99,"reasoning":0,"cache":{"read":0,"write":0}}}'),
			('msg_plain', 'ses_mix', 1700000001000, '{"role":"assistant","tokens":{"input":4,"output":1,"reasoning":0,"cache":{"read":0,"write":0}}}')`,
		`INSERT INTO part (id, message_id, session_id, time_created, data) VALUES
			('prt_zero', 'msg_step', 'ses_mix', 1700000000000, '{"type":"step-finish","tokens":{"input":2,"output":0,"reasoning":0,"cache":{"read":0,"write":0}}}')`,
	})
	sink := importertest.NewSink()
	_, err := New().Import(context.Background(), db, sink, importer.ImportOptions{})
	require.NoError(t, err)
	got := sink.Sessions["ses_mix"]
	require.Len(t, got.Requests, 2)
	require.Equal(t, int64(6), got.Usage.InputTokens)
	require.Equal(t, session.RequestCoverageComplete, got.RequestCoverage)
}

func TestImportCountsCompactionUsage(t *testing.T) {
	t.Setenv("PROSA_HOME", t.TempDir())
	compaction := `'{"model":{"id":"kimi-k3","providerID":"openrouter"},"summary":"recap","tokens":{"input":50,"output":3,"reasoning":1,"cache":{"read":0,"write":0}}}'`
	db := buildDB(t, filepath.Join(t.TempDir(), "opencode.db"), v2Schema(), []string{
		`INSERT INTO session_v2 (id, model, time_created, tokens_input, tokens_output, tokens_reasoning, tokens_cache_read, tokens_cache_write) VALUES
			('ses_row', '{"id":"claude-sonnet","providerID":"anthropic"}', 1700000000000, 60, 5, 1, 0, 0),
			('ses_zero', NULL, 1700000000000, 0, 0, 0, 0, 0)`,
		`INSERT INTO session_message (id, session_id, type, seq, time_created, data) VALUES
			('msg_row_u', 'ses_row', 'user', 0, 1700000000000, '{"text":"keep going"}'),
			('msg_row_a', 'ses_row', 'assistant', 1, 1700000001000, '{"model":{"id":"claude-sonnet","providerID":"anthropic"},"content":[{"type":"text","text":"ok"}],"tokens":{"input":10,"output":2,"reasoning":0,"cache":{"read":0,"write":0}}}'),
			('msg_row_c', 'ses_row', 'compaction', 2, 1700000002000, ` + compaction + `),
			('msg_zero_a', 'ses_zero', 'assistant', 0, 1700000001000, '{"model":{"id":"claude-sonnet"},"tokens":{"input":4,"output":1,"reasoning":0,"cache":{"read":0,"write":0}}}'),
			('msg_zero_c', 'ses_zero', 'compaction', 1, 1700000002000, ` + compaction + `)`,
	})
	sink := importertest.NewSink()
	_, err := New().Import(context.Background(), db, sink, importer.ImportOptions{})
	require.NoError(t, err)

	row := sink.Sessions["ses_row"]
	require.Equal(t, session.RequestCoverageComplete, row.RequestCoverage)
	require.Len(t, row.Requests, 2)
	require.Equal(t, "msg_row_c", row.Requests[1].ID)
	require.Equal(t, "kimi-k3", row.Requests[1].Model)
	require.Equal(t, "openrouter", *row.Requests[1].Provider)
	require.Equal(t, int64(50), *row.Requests[1].PromptTokens)
	require.Equal(t, "claude-sonnet", *row.Model)
	for _, turn := range sink.Turns["ses_row"] {
		require.NotContains(t, turn.Content, "recap")
	}

	zero := sink.Sessions["ses_zero"]
	require.Equal(t, session.RequestCoverageComplete, zero.RequestCoverage)
	require.Equal(t, int64(54), zero.Usage.InputTokens)
	require.Equal(t, int64(5), zero.Usage.OutputTokens)
	require.Equal(t, "claude-sonnet", *zero.Model)
}

func TestImportCredentialChangeSkipsWhenSessionsMatch(t *testing.T) {
	t.Setenv("PROSA_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "opencode.db")
	db := buildDB(t, path, v2Schema()+`CREATE TABLE credential (id TEXT PRIMARY KEY, secret TEXT);`, []string{
		`INSERT INTO credential (id, secret) VALUES ('cred', 'one')`,
		`INSERT INTO session_v2 (id, time_created, tokens_input, tokens_output, tokens_reasoning, tokens_cache_read, tokens_cache_write)
		 VALUES ('ses_same', 1700000000000, 1, 0, 0, 0, 0)`,
		`INSERT INTO session_message (id, session_id, type, seq, time_created, data) VALUES
			('msg_u', 'ses_same', 'user', 0, 1700000000000, '{"text":"same"}')`,
	})
	sink := &countingSink{Sink: importertest.NewSink(), writes: map[string]int{}}
	_, err := New().Import(context.Background(), db, sink, importer.ImportOptions{})
	require.NoError(t, err)

	sqlDB, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	_, err = sqlDB.Exec(`UPDATE credential SET secret = 'two' WHERE id = 'cred'`)
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	res, err := New().Import(context.Background(), db, sink, importer.ImportOptions{})
	require.NoError(t, err)
	require.True(t, res.Skipped)
	require.Equal(t, 1, sink.writes["ses_same"])
}

func TestImportRejectsNonDatabase(t *testing.T) {
	_, err := New().Import(context.Background(), filepath.Join(t.TempDir(), "notes.txt"), importertest.NewSink(), importer.ImportOptions{})
	require.Error(t, err)
}

type countingSink struct {
	*importertest.Sink
	writes map[string]int
}

func (s *countingSink) WriteSession(ctx context.Context, sess session.Session, tools []session.ToolUsage, turns []session.Turn, hash string) error {
	s.writes[sess.ID]++
	return s.Sink.WriteSession(ctx, sess, tools, turns, hash)
}

func v2Schema() string {
	return `
		CREATE TABLE session_v2 (
			id TEXT PRIMARY KEY,
			parent_id TEXT,
			directory TEXT,
			model TEXT,
			time_created INTEGER,
			time_updated INTEGER,
			cost REAL,
			tokens_input INTEGER,
			tokens_output INTEGER,
			tokens_reasoning INTEGER,
			tokens_cache_read INTEGER,
			tokens_cache_write INTEGER
		);
		CREATE TABLE session_message (
			id TEXT PRIMARY KEY,
			session_id TEXT,
			type TEXT,
			seq INTEGER,
			time_created INTEGER,
			data TEXT
		);
		CREATE TABLE session_part (
			message_id TEXT,
			session_id TEXT,
			ordinal INTEGER,
			type TEXT,
			data TEXT
		);
	`
}

func v1Schema() string {
	return `
		CREATE TABLE session (
			id TEXT PRIMARY KEY,
			directory TEXT,
			model TEXT,
			time_created INTEGER,
			time_updated INTEGER,
			tokens_input INTEGER,
			tokens_output INTEGER,
			tokens_reasoning INTEGER,
			tokens_cache_read INTEGER,
			tokens_cache_write INTEGER
		);
		CREATE TABLE message (
			id TEXT PRIMARY KEY,
			session_id TEXT,
			time_created INTEGER,
			data TEXT
		);
		CREATE TABLE part (
			id TEXT PRIMARY KEY,
			message_id TEXT,
			session_id TEXT,
			time_created INTEGER,
			data TEXT
		);
	`
}

func buildDB(t *testing.T, path, schema string, stmts []string) string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	_, err = db.Exec(schema)
	require.NoError(t, err)
	for _, stmt := range stmts {
		_, err = db.Exec(stmt)
		require.NoError(t, err)
	}
	require.NoError(t, db.Close())
	return path
}

func itoa(n int64) string {
	return strconv.FormatInt(n, 10)
}
