package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/cli/schedule"
	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/store"
	"github.com/c3-oss/prosa/pkg/importer"
	"github.com/c3-oss/prosa/pkg/session"
)

// The output of --json is a promise (docs/usage.md): a change here may add a field, and
// may not rename one or change its type.

const goldenSession = `{"id":"s1","agent":"codex","device_id":"device-a","project":"git@github.com:c3-oss/prosa.git",` +
	`"project_path":"/work/prosa","project_remote":"git@github.com:c3-oss/prosa.git",` +
	`"started_at":"2026-06-22T12:00:00Z","last_activity_at":"2026-06-22T12:30:00Z","first_prompt":"fix the build",` +
	`"model":"made-up","raw_path":"/raw/s1.jsonl","raw_hash":"hash","raw_size":42,` +
	`"usage":{"total_tokens":10,"input_tokens":7,"output_tokens":3,"cached_tokens":2,"cache_read_tokens":2,"cache_creation_tokens":0},` +
	`"profile":"work"}`

const goldenChild = `{"id":"s2","agent":"codex","device_id":"device-a",` +
	`"started_at":"2026-06-22T13:00:00Z","last_activity_at":"2026-06-22T13:00:00Z",` +
	`"raw_path":"/raw/s2.jsonl","raw_hash":"hash","raw_size":42,"parent_session_id":"s1","profile":"default"}`

func goldenStore(t *testing.T) {
	t.Helper()
	freshComputer(t)
	path, err := paths.StorePath()
	require.NoError(t, err)
	ctx := context.Background()
	s, err := store.Open(ctx, path)
	require.NoError(t, err)
	started := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)
	text := func(v string) *string { return &v }
	require.NoError(t, s.UpsertDevice(ctx, store.Device{ID: "device-a", Hostname: "laptop", FriendlyName: "laptop", FingerprintedAt: started}))
	require.NoError(t, s.UpsertSession(ctx, session.Session{
		ID: "s1", Agent: "codex", DeviceID: "device-a", Profile: "work", Model: text("made-up"), FirstPrompt: text("fix the build"),
		ProjectPath: text("/work/prosa"), ProjectRemote: text("git@github.com:c3-oss/prosa.git"),
		StartedAt: started, LastActivityAt: started.Add(30 * time.Minute), RawPath: "/raw/s1.jsonl", RawHash: "hash", RawSize: 42,
		Usage: &session.TokenUsage{TotalTokens: 10, InputTokens: 7, OutputTokens: 3, CachedTokens: 2, CacheReadTokens: 2},
	}, []session.ToolUsage{{Name: "Bash", Count: 2}}))
	require.NoError(t, s.InsertTurns(ctx, "s1", []session.Turn{
		{Role: "user", Content: "fix the build", Timestamp: started},
		{Role: "tool", Content: "exit 1", Timestamp: started.Add(time.Minute), Kind: session.KindToolResult, ToolName: "Bash"},
		{Role: "assistant", Content: "a fatal error in the linker", Timestamp: started.Add(2 * time.Minute)},
	}))
	require.NoError(t, s.UpsertSession(ctx, session.Session{
		ID: "s2", Agent: "codex", DeviceID: "device-a", ParentSessionID: text("s1"),
		StartedAt: started.Add(time.Hour), LastActivityAt: started.Add(time.Hour), RawPath: "/raw/s2.jsonl", RawHash: "hash", RawSize: 42,
	}, nil))
	require.NoError(t, s.Close())
}

func goldenRun(t *testing.T, args ...string) string {
	t.Helper()
	stdout, stderr, err := executeProfilesCommandForTest(t, append(args, "--json")...)
	require.NoError(t, err)
	require.Empty(t, stderr)
	return stdout
}

func TestTimelineJSONGolden(t *testing.T) {
	goldenStore(t)
	require.Equal(t, goldenChild+"\n"+goldenSession+"\n", goldenRun(t, "--all", "--since", "2026-06-01"))
}

func TestSearchJSONGolden(t *testing.T) {
	goldenStore(t)
	got := goldenRun(t, "search", "linker", "--all", "--since", "2026-06-01")
	got = regexp.MustCompile(`"rank":-?[0-9][0-9.e-]*`).ReplaceAllString(got, `"rank":0`)
	require.Equal(t, `{"session":`+goldenSession+`,"turn_id":3,"turn":3,"role":"assistant","kind":"message",`+
		`"timestamp":"2026-06-22T12:02:00Z","snippet":"a fatal error in the «linker»","match_field":"turn.content","rank":0}`+"\n", got)
}

func TestShowJSONGolden(t *testing.T) {
	goldenStore(t)
	var got bytes.Buffer
	require.NoError(t, json.Compact(&got, []byte(goldenRun(t, "show", "s1"))))
	require.Equal(t, `{"session":`+goldenSession+`,"tools":[{"tool_name":"Bash","uses":2}],"turns":[`+
		`{"turn":1,"role":"user","kind":"message","timestamp":"2026-06-22T12:00:00Z","content":"fix the build"},`+
		`{"turn":2,"role":"tool","kind":"tool_result","tool_name":"Bash","timestamp":"2026-06-22T12:01:00Z","content":"exit 1"},`+
		`{"turn":3,"role":"assistant","kind":"message","timestamp":"2026-06-22T12:02:00Z","content":"a fatal error in the linker"}]}`,
		strings.TrimSpace(got.String()))
	require.Contains(t, goldenRun(t, "show", "s2"), "\"tools\": [],\n  \"turns\": []")
}

func TestAnalyticsJSONGolden(t *testing.T) {
	goldenStore(t)
	for report, want := range map[string]string{
		"sessions": `{"agent":"codex","sessions":2,"turns":3}`,
		"tools":    `{"sessions":1,"tool_name":"Bash","uses":2}`,
		"models":   `{"model":"made-up","sessions":1}` + "\n" + `{"model":"(none)","sessions":1}`,
		"projects": `{"agent":"codex","project":"git@github.com:c3-oss/prosa.git","sessions":1}` + "\n" +
			`{"agent":"codex","project":"(unscoped)","sessions":1}`,
		"profiles": `{"agent":"codex","device":"laptop","profile":"default","sessions":1}` + "\n" +
			`{"agent":"codex","device":"laptop","profile":"work","sessions":1}`,
		"usage": `{"agent":"codex","cached_tokens":2,"cost_status":"unavailable","est_cost_usd":null,"input_tokens":7,` +
			`"measured":1,"output_tokens":3,"priced_tokens":0,"sessions":2,"total_tokens":10,"unpriced_tokens":10}`,
		"errors": `{"agent":"codex","project":"git@github.com:c3-oss/prosa.git","session_id":"s1","started_at":"2026-06-22T12:00:00Z"}`,
		"hours":  `{"hour":12,"sessions":1}` + "\n" + `{"hour":13,"sessions":1}`,
		"usage_by_model": `{"cost_status":"unavailable","est_cost_usd":null,"input_tokens":0,"model":"(none)","output_tokens":0,` +
			`"priced_tokens":0,"sessions":1,"total_tokens":0,"unpriced_tokens":0}` + "\n" +
			`{"cost_status":"unavailable","est_cost_usd":null,"input_tokens":7,"model":"made-up","output_tokens":3,` +
			`"priced_tokens":0,"sessions":1,"total_tokens":10,"unpriced_tokens":10}`,
		"errors_by_model": `{"model":"made-up","sessions":1}`,
		"subagents":       `{"agent":"codex","children":1,"max_fanout":1,"parents":1}`,
	} {
		t.Run(report, func(t *testing.T) {
			got := strings.Split(strings.TrimSpace(goldenRun(t, "analytics", report, "--all", "--since", "2026-06-01")), "\n")
			require.ElementsMatch(t, strings.Split(want, "\n"), got)
		})
	}
	t.Run("heatmap", func(t *testing.T) {
		lines := strings.Split(goldenRun(t, "analytics", "heatmap", "--all"), "\n")
		require.Regexp(t, `^\{"date":"\d{4}-\d\d-\d\d","sessions":0\}$`, lines[0])
	})
}

type goldenServer struct {
	prosav1connect.UnimplementedAnalyticsServiceHandler
	prosav1connect.UnimplementedDevicesServiceHandler
}

type goldenSearchServer struct {
	prosav1connect.UnimplementedSessionsServiceHandler
}

func (goldenServer) GetReport(context.Context, *connect.Request[prosav1.GetReportRequest]) (*connect.Response[prosav1.GetReportResponse], error) {
	return connect.NewResponse(&prosav1.GetReportResponse{
		Headers: []string{"STARTED", "SESSION", "EST_COST_USD"},
		Rows:    []*prosav1.AnalyticsRow{{Values: []string{"2026-06-22 12:00", "s1", "0.0125"}}},
	}), nil
}

func (goldenSearchServer) Search(context.Context, *connect.Request[prosav1.SearchRequest]) (*connect.Response[prosav1.SearchResponse], error) {
	at := timestamppb.New(time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC))
	return connect.NewResponse(&prosav1.SearchResponse{Hits: []*prosav1.SearchHit{{
		Session: &prosav1.Session{Id: "s1", Agent: "codex", DeviceId: "device-a", Profile: "work", StartedAt: at, LastActivityAt: at},
		TurnId:  7, Role: "user", Kind: "message", TurnTs: at, Snippet: "«linker»", MatchField: "turn.content", Rank: 0.5,
	}}}), nil
}

func (goldenServer) List(context.Context, *connect.Request[prosav1.DevicesServiceListRequest]) (*connect.Response[prosav1.DevicesServiceListResponse], error) {
	at := timestamppb.New(time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC))
	return connect.NewResponse(&prosav1.DevicesServiceListResponse{Devices: []*prosav1.Device{
		{Id: "device-a", FriendlyName: "Laptop", Hostname: "laptop", Sessions: 3, FingerprintedAt: at, LastSync: at},
	}}), nil
}

// The server sends every value of a report as text.
func TestRemoteJSONGolden(t *testing.T) {
	freshComputer(t)
	mux := http.NewServeMux()
	mux.Handle(prosav1connect.NewAnalyticsServiceHandler(goldenServer{}))
	mux.Handle(prosav1connect.NewDevicesServiceHandler(goldenServer{}))
	mux.Handle(prosav1connect.NewSessionsServiceHandler(goldenSearchServer{}))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	require.NoError(t, rpc.SaveAuth(rpc.AuthFile{Server: server.URL, Token: "made-up"}))

	require.Equal(t, `{"est_cost_usd":0.0125,"session_id":"s1","started_at":"2026-06-22T12:00:00Z"}`+"\n",
		goldenRun(t, "analytics", "errors", "--remote", "--all"))
	require.Equal(t, `{"session":{"id":"s1","agent":"codex","device_id":"device-a","started_at":"2026-06-22T12:00:00Z",`+
		`"last_activity_at":"2026-06-22T12:00:00Z","profile":"work"},"turn_id":7,"role":"user","kind":"message",`+
		`"timestamp":"2026-06-22T12:00:00Z","snippet":"«linker»","match_field":"turn.content","rank":0.5}`+"\n",
		goldenRun(t, "search", "linker", "--remote", "--all"))
	require.Equal(t, `{"fingerprinted_at":"2026-06-22T12:00:00Z","friendly_name":"Laptop","hostname":"laptop","id":"device-a",`+
		`"last_sync":"2026-06-22T12:00:00Z","revoked":false,"sessions":3}`+"\n", goldenRun(t, "devices", "list"))
}

func TestProfilesJSONGolden(t *testing.T) {
	goldenStore(t)
	base := t.TempDir()
	require.Equal(t, `{"action":"add","agent":"codex","profile":"second","path":"`+base+`"}`+"\n",
		goldenRun(t, "profiles", "add", "codex", "second", base))
	got := goldenRun(t, "profiles", "list")
	require.Contains(t, got, `{"agent":"codex","profile":"second","path":"`+base+`","roots":["`+filepath.Join(base, "sessions")+`"],"sessions":0}`+"\n")
	require.Contains(t, got, `{"agent":"codex","profile":"work","roots":[],"sessions":1}`+"\n")
}

func TestRecordsJSONGolden(t *testing.T) {
	for want, record := range map[string]any{
		`{"type":"session","phase":"local","agent":"codex","session_id":"s1","status":"skipped","reason":"earlier_version"}`: syncJSONSession{
			Type: "session", Phase: "local", Agent: "codex", SessionID: "s1", Status: "skipped", Reason: importer.SkipReasonEarlier,
		},
		`{"type":"session","phase":"local","agent":"codex","session_id":"s1","status":"error","push":"failed","err":"why"}`: syncJSONSession{
			Type: "session", Phase: "local", Agent: "codex", SessionID: "s1", Status: "error", Push: "failed", Err: "why",
		},
		`{"type":"summary","imported":0,"skipped":0,"errors":0,"push_sent":0,"push_skipped":0,"push_errors":0,"catchup_sent":0,` +
			`"catchup_skipped":0,"catchup_errors":0,"prunable_sessions":0,"prunable_bytes":0}`: syncJSONSummary{Type: "summary"},
		`{"type":"session","session_id":"s1","agent":"codex","status":"pruned","reclaimed_bytes":42,"err":"why"}`: pruneJSONRecord{
			Type: "session", SessionID: "s1", Agent: "codex", Status: "pruned", ReclaimedBytes: 42, Err: "why",
		},
		`{"type":"summary","pruned":0,"skipped":0,"errors":0,"reclaimed_bytes":0,"dry_run":true,"unverified":true,"unconfirmed":1}`: pruneJSONSummary{
			Type: "summary", DryRun: true, Unverified: true, Unconfirmed: 1,
		},
	} {
		got, err := json.Marshal(record)
		require.NoError(t, err)
		require.Equal(t, want, string(got))
	}
	var status bytes.Buffer
	require.NoError(t, emitScheduleStatusJSON(&status, schedule.State{Installed: true, UnitPath: "/unit", Interval: 15 * time.Minute}))
	require.Equal(t, `{"status":"installed","installed":true,"unit":"/unit","interval":"15m0s"}`+"\n", status.String())
}
