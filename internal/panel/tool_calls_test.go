package panel

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/panel/render"
)

func TestDescribeTool(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, output string
		want         render.ToolCall
	}{
		{"Bash", "ok\nfine", render.ToolCall{Kind: render.ToolRun, Name: "Bash", Detail: "ok", Title: "ok", Output: true, Note: "2 lines"}},
		{"Bash", "a\nb\n…", render.ToolCall{Kind: render.ToolRun, Name: "Bash", Detail: "a", Title: "a", Output: true, Note: "over 2 lines"}},
		{"Bash", "Exit code 2\nno such file", render.ToolCall{Kind: render.ToolRun, Name: "Bash", Detail: "no such file", Title: "no such file", Failed: "exit 2"}},
		{"run_terminal_command", "exit: 0\ndone", render.ToolCall{Kind: render.ToolRun, Name: "run terminal command", Detail: "done", Title: "done", Output: true}},
		{"Bash", "", render.ToolCall{Kind: render.ToolRun, Name: "Bash", Output: true}},
		{"Read", "---\n     1\t# Title\n", render.ToolCall{Kind: render.ToolRead, Name: "Read", Detail: "# Title", Title: "# Title", Output: true, Note: "2 lines"}},
		{"read_file", "Error: gone", render.ToolCall{Kind: render.ToolRead, Name: "read file", Detail: "gone", Title: "gone", Failed: "failed"}},
		{"Edit", "The file /work/app/a/main.go has been updated.", render.ToolCall{Kind: render.ToolEdit, Name: "Edit", Detail: "main.go", Where: "a", Title: "/work/app/a/main.go"}},
		{"Write", "File created successfully at: /work/app/new.go (file state is current)", render.ToolCall{Kind: render.ToolEdit, Name: "Write", Detail: "new.go", Title: "/work/app/new.go"}},
		{"Edit", "<tool_use_error>String not found</tool_use_error>", render.ToolCall{Kind: render.ToolEdit, Name: "Edit", Detail: "String not found", Title: "String not found", Failed: "failed"}},
		{"WebSearch", "Web search results for query: \"go maps\"\n\nLinks: []", render.ToolCall{Kind: render.ToolWeb, Name: "WebSearch", Detail: "go maps", Title: "go maps"}},
		{"list_agents", `{"agents":[{"agent_status":"running"},{"agent_status":{"completed":"x"}}]}`, render.ToolCall{Kind: render.ToolWait, Name: "list agents", Detail: "2 agents, 1 running", Title: "2 agents, 1 running"}},
		{"mcp__slack__users_search", "found", render.ToolCall{Kind: render.ToolOther, Name: "slack users search", Detail: "found", Title: "found", Output: true}},
	} {
		require.Equal(t, tc.want, *describeTool(tc.name, tc.output, "/work/app"), tc.name+": "+tc.output)
	}
}

func TestDescribeSpawn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, output, failed string
		want                 render.Spawned
	}{
		{"Agent", "It works.\nagentId: a1 (use SendMessage)\n<usage>tool_uses: 1</usage>", "", render.Spawned{ID: "a1", Report: true}},
		{"Agent", "agentId: a1 (use SendMessage)", "", render.Spawned{ID: "a1", Notice: true}},
		{"Agent", "Async agent launched successfully.\nagentId: a1 (internal ID)", "", render.Spawned{ID: "a1", Notice: true}},
		{"Agent", "Concurrent subagent limit reached. You can run 20.", "Concurrent subagent limit reached", render.Spawned{Notice: true}},
		{"spawn_subagent", "Subagent started in background.\nsubagent_id: b2\ndescription: Read the logs", "", render.Spawned{ID: "b2", Name: "Read the logs", Notice: true}},
		{"spawn_agent", `{"task_name":"/root/config"}`, "", render.Spawned{Name: "config", Notice: true}},
		{"spawn_agent", `{"agent_id":"c3","nickname":"Ada"}`, "", render.Spawned{ID: "c3", Name: "Ada", Notice: true}},
		{"spawn_agent", "collab spawn failed: agent thread limit reached", "agent thread limit reached", render.Spawned{}},
		{"spawn_agent", "agent path `/root/config` already exists", "agent path `/root/config` already exists", render.Spawned{}},
	} {
		c := describeTool(tc.name, tc.output, "")
		require.Equal(t, tc.failed, c.Failed, tc.output)
		require.Equal(t, tc.want, *c.Agent, tc.output)
	}
	require.Equal(t, "agentId: x is a field\nend", agentReport("<tools-used-before-summary>Read</tools-used-before-summary>\nagentId: x is a field\nend\nagentId: a1 (use SendMessage)"))
}

func TestSubagentsOpenTheirSessions(t *testing.T) {
	noon := calTime("2026-05-20", "12:00")
	setNow(t, noon.Add(6*time.Hour))
	session := func(id, parent, prompt string, start time.Time, length time.Duration, tokens int64) *prosav1.Session {
		s := pricedPanelSession(id, prompt, tokens)
		s.ParentSessionId, s.StartedAt, s.LastActivityAt = parent, timestamppb.New(start), timestamppb.New(start.Add(length))
		return s
	}
	self := session("self", "", "Do it all", noon, time.Hour, 1)
	named := session("agent-a1", "self", "Check the build", noon.Add(time.Minute), 10*time.Minute, 1000)
	timed := session("c3", "self", "Check the docs", noon.Add(6*time.Minute), 10*time.Minute, 500)
	call := func(name, output string, at time.Time) *prosav1.Turn {
		return &prosav1.Turn{Role: "tool", ToolName: name, Content: output, Ts: timestamppb.New(at)}
	}
	calls := []*prosav1.Turn{
		call("Agent", "All **good**.\nagentId: a1 (use SendMessage)", noon.Add(11*time.Minute)),
		call("spawn_agent", `{"task_name":"/root/docs"}`, noon.Add(6*time.Minute+500*time.Millisecond)),
		call("spawn_agent", `{"task_name":"/root/later"}`, noon.Add(6*time.Minute+600*time.Millisecond)),
		call("spawn_agent", "collab spawn failed: agent thread limit reached", noon.Add(6*time.Minute+700*time.Millisecond)),
	}
	p := newAtlasPanel(t, nil)
	link := func(id string) string { return "/sessions?session=" + id }

	turns := buildDisplayTurns(calls, "")
	p.linkAgents(turns, self, []*prosav1.Session{named, timed}, nil, link)
	require.Equal(t, "/sessions?session=agent-a1", turns[0].Tool.Agent.URL)
	require.Equal(t, "/sessions?session=c3", turns[1].Tool.Agent.URL, "the session that began with the call")
	require.Empty(t, turns[2].Tool.Agent.URL, "each session belongs to one call")
	require.Empty(t, turns[3].Tool.Agent.URL)

	groups := groupTurns(turns)
	require.Len(t, groups, 1)
	require.Equal(t, render.Fleet{Title: "3 subagents", Span: "15m", Tokens: "1.5k", Known: "2 of 3 found", Axis: true, Notices: true}, *groups[0].Fleet)
	first, second := turns[0].Tool.Agent, turns[1].Tool.Agent
	require.Equal(t, []float64{0, 66.67, 33.33, 66.67}, []float64{first.Left, first.Width, second.Left, second.Width})
	require.Equal(t, []string{"Check the build", "Check the docs"}, []string{first.Task, second.Task})

	views, err := loadViews()
	require.NoError(t, err)
	var out bytes.Buffer
	require.NoError(t, views["transcript_page"].ExecuteTemplate(&out, "transcript_page", transcriptPageData{TurnGroups: groups}))
	html := out.String()
	require.Contains(t, html, `href="/sessions?session=c3" hx-get="/sessions/c3" hx-target="#side-panel"`)
	require.Contains(t, html, "All <strong>good</strong>.")
	require.NotContains(t, html, "SendMessage")
	require.Contains(t, html, "agent thread limit reached</span>")
	require.Contains(t, html, "not started")
}

// Codex starts a subagent with a copy of its parent's history, dated at the
// start of the copy.
func TestSubagentsInACopiedHistoryStayUnlinked(t *testing.T) {
	start := calTime("2026-05-20", "12:00")
	self := pricedPanelSession("self", "Do it", 1)
	self.ParentSessionId, self.StartedAt = "parent", timestamppb.New(start)
	child := pricedPanelSession("child", "Part of it", 1)
	child.StartedAt, child.LastActivityAt = timestamppb.New(start), timestamppb.New(start)
	turns := buildDisplayTurns([]*prosav1.Turn{{Role: "tool", ToolName: "spawn_agent", Content: `{"task_name":"/root/a"}`, Ts: timestamppb.New(start)}}, "")
	newAtlasPanel(t, nil).linkAgents(turns, self, []*prosav1.Session{child}, nil, func(id string) string { return id })
	require.Empty(t, turns[0].Tool.Agent.URL)
	require.True(t, groupTurns(turns)[0].Fleet.Inherited)
}

func TestSubagentLinksAreSureOrMissing(t *testing.T) {
	noon := calTime("2026-05-20", "12:00")
	p := newAtlasPanel(t, nil)
	session := func(id, parent string, start time.Time, length time.Duration) *prosav1.Session {
		s := pricedPanelSession(id, "Prompt of "+id, 100)
		s.ParentSessionId, s.StartedAt, s.LastActivityAt = parent, timestamppb.New(start), timestamppb.New(start.Add(length))
		return s
	}
	ms := func(n int) time.Time { return noon.Add(time.Duration(n) * time.Millisecond) }
	type call struct {
		output string
		at     time.Time
	}
	links := func(self *prosav1.Session, children, siblings []*prosav1.Session, calls ...call) []string {
		var in []*prosav1.Turn
		for _, c := range calls {
			in = append(in, &prosav1.Turn{Role: "tool", ToolName: "Agent", Content: c.output, Ts: timestamppb.New(c.at)})
		}
		turns := buildDisplayTurns(in, "")
		p.linkAgents(turns, self, children, siblings, func(id string) string { return id })
		var out []string
		for _, turn := range turns {
			out = append(out, turn.Tool.Agent.URL)
		}
		return out
	}
	root := session("root", "", noon.Add(-time.Hour), 2*time.Hour)
	a, b := session("agent-a", "root", ms(0), time.Minute), session("agent-b", "root", ms(100), time.Minute)

	require.Equal(t, []string{"", "agent-b"}, links(root, []*prosav1.Session{b}, nil,
		call{"Async agent launched\nagentId: a", ms(0)}, call{"Async agent launched\nagentId: b", ms(100)}), "a named session that is not here has no stand-in")
	require.Equal(t, []string{"agent-b"}, links(a, nil, []*prosav1.Session{a, b}, call{"Async agent launched\nagentId: b", ms(9000)}), "a subagent of a subagent is its sibling")
	require.Equal(t, []string{""}, links(a, nil, nil, call{"Async agent launched\nagentId: b", ms(9000)}))
	require.Equal(t, []string{""}, links(a, nil, []*prosav1.Session{b}, call{`{"agent_id":"b"}`, ms(100)}), "a copy of the parent's history")

	earlier, later := session("earlier", "root", noon.Add(-time.Minute), time.Minute), session("later", "root", ms(300), time.Minute)
	both := []*prosav1.Session{earlier, later}
	require.Equal(t, []string{"later"}, links(root, both, nil, call{`{"task_name":"/root/x"}`, ms(100)}), "a launch goes by the start")
	require.Equal(t, []string{"earlier"}, links(root, both, nil, call{"All good.", ms(100)}), "a report goes by the end")
	require.Equal(t, []string{""}, links(root, []*prosav1.Session{a, b}, nil, call{`{"task_name":"/root/x"}`, ms(60)}), "between two")
	require.Equal(t, []string{"", "later"}, links(root, both, nil, call{`{"task_name":"/root/x"}`, ms(1300)}, call{`{"task_name":"/root/y"}`, ms(400)}), "the nearest call has it")
}

func TestFailedSpawnsKeepTheirOutput(t *testing.T) {
	t.Parallel()
	for _, one := range []struct {
		tool, output, reason string
		more                 bool
	}{
		{"Agent", "<tool_use_error>Cannot start worker\nNo capacity</tool_use_error>", "Cannot start worker", true},
		{"Agent", "<tool_use_error>No capacity</tool_use_error>", "No capacity", false},
		{"spawn_agent", "collab spawn failed: agent thread limit reached", "agent thread limit reached", false},
		{"spawn_agent", "agent path `/root/a` already exists\nPick another", "agent path `/root/a` already exists", true},
	} {
		turns := buildDisplayTurns([]*prosav1.Turn{{Role: "tool", ToolName: one.tool, Content: one.output}}, "")
		require.Equal(t, one.reason, turns[0].Tool.Failed)
		fleet := groupTurns(turns)[0].Fleet
		require.Equal(t, "No subagent started", fleet.Title)
		require.Equal(t, one.more, fleet.Notices, one.output)
	}
}
