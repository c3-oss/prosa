package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/cli/render"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/pkg/session"
)

type fakeNuSessions struct {
	prosav1connect.UnimplementedSessionsServiceHandler
	got *prosav1.ListRequest
}

func (f *fakeNuSessions) List(_ context.Context, req *connect.Request[prosav1.ListRequest]) (*connect.Response[prosav1.ListResponse], error) {
	f.got = req.Msg
	return connect.NewResponse(&prosav1.ListResponse{
		Sessions: []*prosav1.Session{{
			Id:             "remote-session",
			Agent:          "codex",
			DeviceId:       "device-b",
			ProjectPath:    "/Users/cai/Projects/prosa",
			StartedAt:      timestamppb.New(time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)),
			LastActivityAt: timestamppb.New(time.Date(2026, 6, 22, 12, 1, 0, 0, time.UTC)),
			FirstPrompt:    "remote timeline work",
			RawHash:        "hash",
			RawSize:        4,
			Profile:        "work",
			Kinds:          []string{"goal"},
		}},
		TotalCount: 1,
	}), nil
}

type fakeNuDevices struct {
	prosav1connect.UnimplementedDevicesServiceHandler
	calls atomic.Int32
}

func (f *fakeNuDevices) List(context.Context, *connect.Request[prosav1.DevicesServiceListRequest]) (*connect.Response[prosav1.DevicesServiceListResponse], error) {
	f.calls.Add(1)
	return connect.NewResponse(&prosav1.DevicesServiceListResponse{
		Devices: []*prosav1.Device{{Id: "device-b", FriendlyName: "tbox"}},
	}), nil
}

func TestRunNuRemoteListsWithoutLocalStore(t *testing.T) {
	originalFlags := g
	t.Cleanup(func() {
		g = originalFlags
	})
	t.Setenv("PROSA_CONFIG_HOME", t.TempDir())
	t.Setenv("PROSA_HOME", t.TempDir())

	sessions := &fakeNuSessions{}
	mux := http.NewServeMux()
	sessionsPath, sessionsHandler := prosav1connect.NewSessionsServiceHandler(sessions)
	mux.Handle(sessionsPath, sessionsHandler)
	devices := &fakeNuDevices{}
	devicesPath, devicesHandler := prosav1connect.NewDevicesServiceHandler(devices)
	mux.Handle(devicesPath, devicesHandler)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	require.NoError(t, rpc.SaveAuth(rpc.AuthFile{
		Server:   server.URL,
		DeviceID: "device-a",
		Token:    "token",
	}))

	g = globalFlags{
		Branch: "feature/login", PullRequest: "acme/rocket#42",
		All:     true,
		JSON:    true,
		Agent:   "codex",
		Device:  "device-b",
		Profile: "work",
		Limit:   1,
	}
	now := time.Date(2026, 6, 22, 13, 0, 0, 0, time.UTC)
	w := Window{
		Since:     now.Add(-24 * time.Hour),
		Until:     now,
		LastLabel: "24h",
	}

	var err error
	stdout, stderr := captureStdoutStderr(t, func() { err = runNuRemote(t.Context(), w, now) })
	require.NoError(t, err)
	require.Empty(t, stderr)

	require.NotNil(t, sessions.got)
	require.Equal(t, "codex", sessions.got.Agent)
	require.Equal(t, "device-b", sessions.got.DeviceName)
	require.Equal(t, "work", sessions.got.Profile)
	require.Equal(t, "feature/login", sessions.got.Branch)
	require.Equal(t, "acme/rocket#42", sessions.got.PullRequest)
	require.Equal(t, int32(1), sessions.got.Limit)

	var row map[string]any
	require.NoError(t, json.Unmarshal([]byte(stdout), &row))
	require.Equal(t, "remote-session", row["id"])
	require.Equal(t, "device-b", row["device_id"])
	require.Equal(t, "work", row["profile"])
	require.NotContains(t, row, "ID")
	require.NotContains(t, row, "DeviceID")
	require.Zero(t, devices.calls.Load())
	g.JSON = false
	stdout, stderr = captureStdoutStderr(t, func() { err = runNuRemote(t.Context(), w, now) })
	require.NoError(t, err)
	require.Empty(t, stderr)
	require.Equal(t, "2026-06-22T12:00:00Z\tdevice-b\tcodex\t/Users/cai/Projects/prosa\t1min\tremote timeline work\tremote-session\n", stdout)
	require.Zero(t, devices.calls.Load())
}

// pagedSessions lists as the server does, newest first, and moves its sessions after the
// first page.
type pagedSessions struct {
	prosav1connect.UnimplementedSessionsServiceHandler
	starts map[string]time.Time
	most   int  // in one answer
	old    bool // does not know after_id
	push   func()
}

func (f *pagedSessions) List(_ context.Context, req *connect.Request[prosav1.ListRequest]) (*connect.Response[prosav1.ListResponse], error) {
	out := &prosav1.ListResponse{}
	until, after := req.Msg.Until.AsTime(), req.Msg.AfterId
	for id, at := range f.starts {
		if !at.After(until) && (f.old || after == "" || at.Before(until) || id > after) {
			out.Sessions = append(out.Sessions, &prosav1.Session{Id: id, StartedAt: timestamppb.New(at), LastActivityAt: timestamppb.New(at)})
		}
	}
	slices.SortFunc(out.Sessions, func(a, b *prosav1.Session) int {
		return cmp.Or(b.StartedAt.AsTime().Compare(a.StartedAt.AsTime()), strings.Compare(a.Id, b.Id))
	})
	out.TotalCount = int64(len(out.Sessions))
	out.Sessions = out.Sessions[:min(len(out.Sessions), int(req.Msg.Limit), f.most)]
	if f.push != nil {
		f.push()
		f.push = nil
	}
	return connect.NewResponse(out), nil
}

func TestListRemoteReadsPageByPage(t *testing.T) {
	const count = 2*remotePage + 500
	now := time.Date(2026, 6, 22, 13, 0, 0, 0, time.UTC)
	var all []string
	for i := range count {
		all = append(all, fmt.Sprintf("s%04d", i))
	}
	for _, tc := range []struct {
		name        string
		most, limit int
		old, atOnce bool
		want        int
		wantErr     string
	}{
		{name: "all", most: remotePage, want: count},
		{name: "all that started at once", most: remotePage, atOnce: true, want: count},
		{name: "a limit over one page", most: remotePage, limit: 1500, want: 1500},
		{name: "a limit within a page", most: remotePage, limit: 3, want: 3},
		{name: "a limit over all", most: remotePage, limit: 9000, want: count},
		{name: "an older server", most: 200, old: true, want: count},
		{name: "an older server and a limit", most: 200, old: true, limit: 201, want: 201},
		{name: "an older server that repeats itself", most: 200, old: true, atOnce: true, wantErr: "may be older than this prosa"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &pagedSessions{starts: map[string]time.Time{}, most: tc.most, old: tc.old}
			for i, id := range all {
				fake.starts[id] = now.Add(-time.Hour)
				if !tc.atOnce {
					fake.starts[id] = now.Add(-time.Duration(i) * time.Second)
				}
			}
			fake.push = func() {
				fake.starts["new"] = now
				fake.starts[all[0]] = now.Add(-24 * time.Hour) // it was read already
			}
			_, handler := prosav1connect.NewSessionsServiceHandler(fake)
			server := httptest.NewServer(handler)
			t.Cleanup(server.Close)
			got, err := listRemote(t.Context(), rpc.Sessions(server.URL, "token"), &prosav1.ListRequest{Until: timestamppb.New(now)}, tc.limit)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			ids := make([]string, len(got))
			for i := range got {
				ids[i] = got[i].ID
			}
			require.Equal(t, all[:tc.want], ids)
		})
	}
}

func TestTimelineSessionPayloadUsesStableJSONSchema(t *testing.T) {
	projectPath := "/Users/cai/Projects/prosa"
	projectRemote := "git@github.com:c3-oss/prosa.git"
	projectMarker := "prosa"
	firstPrompt := "fix timeline json"
	model := "gpt-5-codex"
	parent := "parent-session"
	started := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)
	payload := timelineSessionPayload(session.Session{
		ID:              "s1",
		Agent:           "codex",
		DeviceID:        "device-a",
		ProjectPath:     &projectPath,
		ProjectRemote:   &projectRemote,
		ProjectMarker:   &projectMarker,
		StartedAt:       started,
		LastActivityAt:  started.Add(time.Minute),
		FirstPrompt:     &firstPrompt,
		Model:           &model,
		RawPath:         "/tmp/s1.jsonl",
		RawHash:         "hash",
		RawSize:         42,
		Usage:           &session.TokenUsage{TotalTokens: 10, InputTokens: 7, OutputTokens: 3},
		ParentSessionID: &parent,
		Profile:         "work",
		Kinds:           []string{"goal"},
	})

	body, err := json.Marshal(payload)
	require.NoError(t, err)
	var row map[string]any
	require.NoError(t, json.Unmarshal(body, &row))
	require.Equal(t, "s1", row["id"])
	require.Equal(t, "codex", row["agent"])
	require.Equal(t, "device-a", row["device_id"])
	require.Equal(t, "prosa", row["project"])
	require.Equal(t, projectPath, row["project_path"])
	require.Equal(t, projectRemote, row["project_remote"])
	require.Equal(t, projectMarker, row["project_marker"])
	require.Equal(t, "2026-06-22T12:00:00Z", row["started_at"])
	require.Equal(t, "fix timeline json", row["first_prompt"])
	require.Equal(t, "parent-session", row["parent_session_id"])
	require.Equal(t, "work", row["profile"])
	require.Equal(t, []any{"goal"}, row["kinds"])
	usage := row["usage"].(map[string]any)
	require.Equal(t, float64(10), usage["total_tokens"])
	require.Equal(t, float64(7), usage["input_tokens"])
	require.Equal(t, float64(3), usage["output_tokens"])
	require.NotContains(t, row, "ID")
	require.NotContains(t, row, "StartedAt")
	require.NotContains(t, row, "DeviceID")
}

func TestTimelineProjectSubstringShowsDistinctMatches(t *testing.T) {
	scope := ResolveProjectScope(t.Context(), globalFlags{Project: "api"}, nil)
	first, second := "/work/api-one", "/work/api-two"
	items := []render.TimelineItem{
		{Session: session.Session{ProjectPath: &first}},
		{Session: session.Session{ProjectPath: &second}},
	}
	slots, uniform := render.ResolveSlots(items, scope.timelineLayout())
	require.True(t, slots.Project)
	require.Empty(t, scope.uniformProjectSegment(uniform))

	var output bytes.Buffer
	opts := render.TimelineOptions{Interactive: true, Layout: scope.timelineLayout(), Slots: slots, Width: 90}
	require.NoError(t, render.TimelineItems(&output, items, time.Now(), opts))
	require.Contains(t, output.String(), "api-one")
	require.Contains(t, output.String(), "api-two")

	first, second = "/work/a/api", "/work/b/api"
	opts.Slots, uniform = render.ResolveSlots(items, scope.timelineLayout())
	require.Empty(t, uniform.Project)
	output.Reset()
	require.NoError(t, render.TimelineItems(&output, items, time.Now(), opts))
	require.Contains(t, output.String(), "a/api")
	require.Contains(t, output.String(), "b/api")

	first = "/work/api-one"
	slots, uniform = render.ResolveSlots(items[:1], scope.timelineLayout())
	require.False(t, slots.Project)
	require.Equal(t, "api-one", scope.uniformProjectSegment(uniform))
	exact := ResolveProjectScope(t.Context(), globalFlags{Project: "api-one"}, nil)
	require.Empty(t, exact.uniformProjectSegment(uniform))
	detected := ProjectScope{Match: Match{Found: true, Path: first}}
	require.Equal(t, render.TimelineScoped, detected.timelineLayout())
	require.Empty(t, detected.uniformProjectSegment(uniform))
}

func TestEmptyPipedTimelineUsesStderr(t *testing.T) {
	goldenStore(t)
	for _, args := range [][]string{{"--all"}, {"--all", "--json"}} {
		stdout, stderr, err := executeProfilesCommandForTest(t, args...)
		require.NoError(t, err)
		require.Empty(t, stdout)
		require.Equal(t, "no sessions in the last 7d in any project; `--last 90d` looks further back\n", stderr)
	}
}

func TestLocalPipedTimelineSkipsToolLookup(t *testing.T) {
	original := g
	t.Cleanup(func() { g = original })
	s := openPruneCommandStore(t)
	seedCommandSession(t, s, "plain-session", time.Hour, []byte("raw"))
	_, err := s.DB().ExecContext(t.Context(), "DROP TABLE session_tools")
	require.NoError(t, err)

	cmd := newRootCmd()
	g.All = true
	stdout, stderr := captureStdoutStderr(t, func() { err = runNu(cmd, nil) })
	require.NoError(t, err)
	require.Empty(t, stderr)
	require.Contains(t, stdout, "\tclaude-code\t")
}
