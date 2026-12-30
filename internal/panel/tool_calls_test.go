package panel

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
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
		require.Equal(t, tc.want, *describeTool(en, tc.name, tc.output, "/work/app"), tc.name+": "+tc.output)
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
		{"spawn_agent", `{ "nickname": "Ada", "task_name": "/root/config", "extra": 1 }`, "", render.Spawned{Name: "config", Notice: true}},
		{"spawn_agent", `{"agent_id":"c3","nickname":"Ada"}`, "", render.Spawned{ID: "c3", Name: "Ada", Notice: true}},
		{"spawn_agent", "collab spawn failed: agent thread limit reached", "agent thread limit reached", render.Spawned{}},
		{"spawn_agent", "agent path `/root/config` already exists", "agent path `/root/config` already exists", render.Spawned{}},
	} {
		c := describeTool(en, tc.name, tc.output, "")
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
		call("spawn_agent", `{"task_name":"/root/later"}`, noon.Add(6*time.Minute+1500*time.Millisecond)),
		call("spawn_agent", "collab spawn failed: agent thread limit reached", noon.Add(6*time.Minute+1600*time.Millisecond)),
	}
	p := newAtlasPanel(t, nil)
	link := func(id string) string { return "/sessions?session=" + id }

	turns := buildDisplayTurns(t.Context(), en, calls, "")
	p.linkAgents(turns, turnCut{}, relatives{self: self, children: []*prosav1.Session{named, timed}}, en, link)
	require.Equal(t, "/sessions?session=agent-a1", turns[0].Tool.Agent.URL)
	require.Equal(t, "/sessions?session=c3", turns[1].Tool.Agent.URL, "the session that began with the call")
	require.Empty(t, turns[2].Tool.Agent.URL, "each session belongs to one call")
	require.Empty(t, turns[3].Tool.Agent.URL)

	groups := groupTurns(en, turns)
	require.Len(t, groups, 1)
	require.Equal(t, render.Fleet{Title: "3 subagents", Span: "15m", TokensN: 1500, Known: "2 of 3 found", Axis: true, Notices: true}, *groups[0].Fleet)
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
	turns := buildDisplayTurns(t.Context(), en, []*prosav1.Turn{{Role: "tool", ToolName: "spawn_agent", Content: `{"task_name":"/root/a"}`, Ts: timestamppb.New(start)}}, "")
	newAtlasPanel(t, nil).linkAgents(turns, turnCut{}, relatives{self: self, children: []*prosav1.Session{child}}, en, func(id string) string { return id })
	require.Empty(t, turns[0].Tool.Agent.URL)
	require.True(t, groupTurns(en, turns)[0].Fleet.Inherited)
}

// Claude Code leaves out the start of the ID, and other agents do not.
func TestSubagentsWithNamesAlikeKeepTheirSessions(t *testing.T) {
	noon := calTime("2026-05-20", "12:00")
	links := func(copied bool, children ...string) (out []string, title, html string) {
		self := pricedPanelSession("self", "Do it", 1)
		self.StartedAt = timestamppb.New(noon.Add(-time.Hour))
		if copied {
			self.Agent, self.ParentSessionId, self.StartedAt = "codex", "parent", timestamppb.New(noon)
		}
		rel := relatives{self: self}
		for _, id := range children {
			child := pricedPanelSession(id, "Part of it", 1)
			child.StartedAt, child.LastActivityAt = timestamppb.New(noon), timestamppb.New(noon.Add(time.Minute))
			rel.children = append(rel.children, child)
		}
		turns := buildDisplayTurns(t.Context(), en, []*prosav1.Turn{
			{Role: "tool", ToolName: "spawn_agent", Content: `{"agent_id":"a"}`, Ts: timestamppb.New(noon)},
			{Role: "tool", ToolName: "spawn_agent", Content: `{"agent_id":"agent-a","nickname":"agentId: a"}`, Ts: timestamppb.New(noon.Add(3 * time.Second))},
		}, "")
		newAtlasPanel(t, nil).linkAgents(turns, turnCut{}, rel, en, func(id string) string { return id })
		for _, turn := range turns {
			out = append(out, turn.Tool.Agent.URL)
		}
		groups := groupTurns(en, turns)
		views, err := loadViews()
		require.NoError(t, err)
		var page bytes.Buffer
		require.NoError(t, views["transcript_page"].ExecuteTemplate(&page, "agent-group", groups[0]))
		return out, groups[0].Fleet.Title, page.String()
	}
	for _, one := range []struct {
		copied   bool
		children []string
		links    []string
		title    string
	}{
		{false, []string{"a", "agent-a"}, []string{"a", "agent-a"}, "2 subagents"},
		{false, []string{"agent-a"}, []string{"agent-a", "agent-a"}, "1 subagent"},
		{true, []string{"a", "agent-a"}, []string{"", "agent-a"}, "2 subagents"},
		{true, []string{"agent-a"}, []string{"", "agent-a"}, "1 subagent"},
	} {
		got, title, html := links(one.copied, one.children...)
		require.Equal(t, one.links, got)
		require.Equal(t, one.title, title)
		require.NotContains(t, html, "In the history copied from the parent session")
		require.Equal(t, one.copied, strings.Contains(html, `<span class="tag">copied from the parent session</span>`))
	}
}

func TestACardSaysWhichFailedCallsAreCopies(t *testing.T) {
	noon := calTime("2026-05-20", "12:00")
	self := pricedPanelSession("self", "Do it", 1)
	self.Agent, self.ParentSessionId, self.StartedAt = "codex", "parent", timestamppb.New(noon)
	const failed, started = "collab spawn failed: agent thread limit reached", `{"task_name":"/root/a"}`
	card := func(calls ...*prosav1.Turn) string {
		turns := buildDisplayTurns(t.Context(), en, calls, "")
		newAtlasPanel(t, nil).linkAgents(turns, turnCut{}, relatives{self: self}, en, func(id string) string { return id })
		views, err := loadViews()
		require.NoError(t, err)
		var page bytes.Buffer
		require.NoError(t, views["transcript_page"].ExecuteTemplate(&page, "agent-group", groupTurns(en, turns)[0]))
		return page.String()
	}
	call := func(output string, after time.Duration) *prosav1.Turn {
		return &prosav1.Turn{Role: "tool", ToolName: "spawn_agent", Content: output, Ts: timestamppb.New(noon.Add(after))}
	}
	const all, one = "In the history copied from the parent session", "copied from the parent session</span>"
	copies := card(call(started, 0), call(failed, 0))
	require.Contains(t, copies, all)
	require.Contains(t, copies, ">not started</span>")
	mixed := card(call(started, 0), call(failed, 0), call(failed, 3*time.Second))
	require.NotContains(t, mixed, all)
	require.Equal(t, 2, strings.Count(mixed, one))
	require.Equal(t, 1, strings.Count(mixed, ">not started, "+one))
	require.Equal(t, 1, strings.Count(mixed, ">not started</span>"))
}

// Only Codex copies all there was, and a fork in Claude Code what it was told.
func TestAnEarlyCallIsNotAlwaysACopy(t *testing.T) {
	noon := calTime("2026-05-20", "12:00")
	child := pricedPanelSession("child", "Part of it", 1)
	child.StartedAt, child.LastActivityAt = timestamppb.New(noon), timestamppb.New(noon.Add(time.Second))
	for _, one := range []struct {
		agent, output string
		copied        bool
	}{
		{"codex", "collab spawn failed: agent thread limit reached", true},
		{"claude-code", "Concurrent subagent limit reached", false},
		{"claude-code", "All good.", true},
		{"grok-build", "All good.", false},
	} {
		self := pricedPanelSession("self", "Do it", 1)
		self.Agent, self.ParentSessionId, self.StartedAt = one.agent, "parent", timestamppb.New(noon)
		turns := buildDisplayTurns(t.Context(), en, []*prosav1.Turn{{Role: "tool", ToolName: "Agent", Content: one.output, Ts: timestamppb.New(noon)}}, "")
		newAtlasPanel(t, nil).linkAgents(turns, turnCut{}, relatives{self: self, children: []*prosav1.Session{child}}, en, func(id string) string { return id })
		require.Equal(t, one.copied, turns[0].Tool.Agent.Inherited, one)
		require.Empty(t, turns[0].Tool.Agent.URL, one)
	}
}

func TestAMessageGoesToTheSessionItNames(t *testing.T) {
	t.Parallel()
	p := newAtlasPanel(t, nil)
	p.index.held = newSessionList([]*fact{newFact(pricedPanelSession("a", "Elsewhere", 1), map[string]*place{})})
	family := map[string]*prosav1.Session{"agent-a": pricedPanelSession("agent-a", "Here", 1), "agent-b": pricedPanelSession("agent-b", "Here", 1)}
	require.Equal(t, "a", p.sessionNamed("a", family).Id)
	require.Equal(t, "agent-b", p.sessionNamed("b", family).Id)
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
		turns := buildDisplayTurns(t.Context(), en, in, "")
		p.linkAgents(turns, turnCut{}, relatives{self, children, siblings}, en, func(id string) string { return id })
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
	require.Equal(t, []string{"agent-b"}, links(a, nil, []*prosav1.Session{b}, call{"Async agent launched\nagentId: b", ms(100)}), "at work from its first second")
	older := session("agent-b", "root", ms(-9000), time.Minute)
	require.Equal(t, []string{"", "agent-b"}, links(a, nil, []*prosav1.Session{older},
		call{"All good.\nagentId: b", ms(0)}, call{"All good.\nagentId: b", ms(9000)}), "a fork has the calls of its parent first")
	require.Equal(t, []string{"agent-b", "agent-b"}, links(root, []*prosav1.Session{b}, nil,
		call{"Async agent launched\nagentId: b", ms(100)}, call{"Async agent launched\nagentId: b", ms(9000)}), "named again")
	copied := session("copied", "root", ms(0), time.Minute)
	copied.Agent = "codex"
	require.Equal(t, []string{""}, links(copied, nil, []*prosav1.Session{b}, call{`{"agent_id":"b"}`, ms(100)}), "a copy of the parent's history")

	earlier, later := session("earlier", "root", noon.Add(-time.Minute), time.Minute), session("later", "root", ms(300), time.Minute)
	both := []*prosav1.Session{earlier, later}
	require.Equal(t, []string{"later"}, links(root, both, nil, call{`{"task_name":"/root/x"}`, ms(100)}), "a launch goes by the start")
	require.Equal(t, []string{"earlier"}, links(root, both, nil, call{"All good.", ms(100)}), "a report goes by the end")
	require.Equal(t, []string{""}, links(root, []*prosav1.Session{a, b}, nil, call{`{"task_name":"/root/x"}`, ms(60)}), "between two")
	require.Equal(t, []string{"", "later"}, links(root, both, nil, call{`{"task_name":"/root/x"}`, ms(1300)}, call{`{"task_name":"/root/y"}`, ms(400)}), "the nearest call has it")
	require.Equal(t, []string{"", ""}, links(root, both, nil, call{`{"task_name":"/root/x"}`, ms(200)}, call{`{"task_name":"/root/y"}`, ms(400)}), "between two calls")
	require.Equal(t, []string{"later"}, links(root, both, nil, call{"{\n  \"nickname\": \"Ada\",\n  \"task_name\": \"/root/x\"\n}", ms(100)}), "a launch in any layout")

	alone := []*prosav1.Session{later}
	require.Equal(t, []string{"later", "later"}, links(root, alone, nil, call{`{"task_name":"/root/x"}`, ms(300)}, call{"All good.", ms(60300)}), "its launch and its report")
	require.Equal(t, []string{"later", ""}, links(root, alone, nil, call{`{"agent_id":"later"}`, ms(400)}, call{`{"task_name":"/root/x"}`, ms(300)}), "the name goes first")
	require.Equal(t, []string{"later", "later"}, links(root, alone, nil, call{`{"task_name":"/root/x"}`, ms(300)}, call{`{"agent_id":"later"}`, ms(2600)}), "a name 2.3 s from the start")
	brief, next := session("brief", "root", ms(0), time.Second), session("next", "root", ms(0), 2*time.Second)
	require.Equal(t, []string{"brief", "brief"}, links(root, []*prosav1.Session{brief, next}, nil,
		call{`{"agent_id":"brief"}`, ms(0)}, call{"All good.", ms(1000)}), "a launch by name leaves the report free")
	require.Equal(t, []string{"later"}, links(root, alone, nil, call{`{"task_name":"/root/x"}`, ms(2200)}), "1.9 s apart")
	require.Equal(t, []string{""}, links(root, alone, nil, call{`{"task_name":"/root/x"}`, ms(2400)}), "2.1 s apart")
}

// pagesService holds one session and answers a page of its turns as the server
// does.
type pagesService struct {
	fakeSessionsService
	session *prosav1.Session
	turns   []*prosav1.Turn
	kids    []*prosav1.Session
}

func (s pagesService) Get(_ context.Context, req *connect.Request[prosav1.GetRequest]) (*connect.Response[prosav1.GetResponse], error) {
	total := int64(len(s.turns))
	from := min(req.Msg.TurnOffset, total)
	if req.Msg.TurnTail {
		from = max(total-int64(req.Msg.TurnLimit), 0)
	}
	return connect.NewResponse(&prosav1.GetResponse{
		Session: s.session, Turns: s.turns[from:min(from+int64(req.Msg.TurnLimit), total)], TotalTurns: total,
	}), nil
}

func (s pagesService) GetRaw(context.Context, *connect.Request[prosav1.GetRawRequest]) (*connect.Response[prosav1.GetRawResponse], error) {
	return connect.NewResponse(&prosav1.GetRawResponse{Eof: true}), nil
}

func (s pagesService) ListChildren(context.Context, *connect.Request[prosav1.ListChildrenRequest]) (*connect.Response[prosav1.ListChildrenResponse], error) {
	return connect.NewResponse(&prosav1.ListChildrenResponse{Sessions: s.kids}), nil
}

// Two launches 600 ms apart, the last of one page and the first of the next.
// Only the session of the first has arrived.
func TestPagesGiveASessionToTheSameCall(t *testing.T) {
	noon := calTime("2026-05-20", "12:00")
	setNow(t, noon.Add(6*time.Hour))
	self, child := pricedPanelSession("self", "Do it all", 1), pricedPanelSession("child", "A part", 1)
	child.ParentSessionId = "self"
	child.StartedAt, child.LastActivityAt = timestamppb.New(noon), timestamppb.New(noon.Add(time.Minute))
	turns := make([]*prosav1.Turn, 2*turnPageSize)
	for i := range turns {
		turns[i] = &prosav1.Turn{Role: "assistant", Content: "…", Ts: timestamppb.New(noon.Add(time.Duration(i-turnPageSize) * time.Minute))}
	}
	turns[turnPageSize-1] = &prosav1.Turn{Role: "tool", ToolName: "spawn_agent", Content: `{"task_name":"/root/first"}`, Ts: timestamppb.New(noon)}
	turns[turnPageSize] = &prosav1.Turn{Role: "tool", ToolName: "spawn_agent", Content: `{"task_name":"/root/second"}`, Ts: timestamppb.New(noon.Add(600 * time.Millisecond))}
	const link = `<a class="spawn-agent"`

	p := newPanelWithFakeSessions(t, pagesService{session: self, turns: turns, kids: []*prosav1.Session{child}})
	last := getPage(t, p, "/sessions/self")
	require.Contains(t, last, "/sessions/self/turns?before=200")
	require.Contains(t, last, "<b>second</b>")
	require.NotContains(t, last, "<b>first</b>")
	require.NotContains(t, last, link)
	first := getPage(t, p, "/sessions/self/turns?before=200")
	require.Contains(t, first, "<b>first</b>")
	require.NotContains(t, first, "<b>second</b>")
	require.Contains(t, first, link)
}

// The time between two pages belongs to the end of the earlier one.
func TestPagesKeepTheTimeBetweenThem(t *testing.T) {
	noon := calTime("2026-05-20", "12:00")
	setNow(t, noon.Add(6*time.Hour))
	turns := make([]*prosav1.Turn, 2*turnPageSize)
	for i := range turns {
		turns[i] = &prosav1.Turn{Role: "assistant", Content: "…", Ts: timestamppb.New(noon.Add(time.Duration(i) * time.Second))}
		if i >= turnPageSize {
			turns[i].Ts = timestamppb.New(noon.Add(3*time.Hour + time.Duration(i)*time.Second))
		}
	}
	turns[turnPageSize].Role = "user"
	p := newPanelWithFakeSessions(t, pagesService{session: pricedPanelSession("self", "Do it all", 1), turns: turns})
	require.NotContains(t, getPage(t, p, "/sessions/self"), "3h later")
	require.Contains(t, getPage(t, p, "/sessions/self/turns?before=200"), "3h later")
}

func TestTurnsOutOfSightLeaveNoLink(t *testing.T) {
	at := calTime("2026-05-20", "12:00")
	turns := []render.Turn{{Ts: at}, {Ts: at.Add(time.Minute)}}
	require.False(t, turnCut{}.near(turns, at))
	require.True(t, turnCut{before: true}.near(turns, at.Add(4*time.Second)))
	require.False(t, turnCut{before: true}.near(turns, at.Add(5*time.Second)))
	require.True(t, turnCut{after: true}.near(turns, at.Add(56*time.Second)))
	require.False(t, turnCut{after: true}.near(turns, at.Add(55*time.Second)))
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
		turns := buildDisplayTurns(t.Context(), en, []*prosav1.Turn{{Role: "tool", ToolName: one.tool, Content: one.output}}, "")
		require.Equal(t, one.reason, turns[0].Tool.Failed)
		fleet := groupTurns(en, turns)[0].Fleet
		require.Equal(t, "No subagent started", fleet.Title)
		require.Equal(t, one.more, fleet.Notices, one.output)
	}
}

func TestACardSaysWhatItIsAbout(t *testing.T) {
	t.Parallel()
	noon := calTime("2026-05-20", "12:00")
	calls := []render.Turn{
		{Tool: &render.ToolCall{Agent: &render.Spawned{URL: "/a", Model: "GPT-6", From: noon, To: noon.Add(time.Minute)}}},
		{Tool: &render.ToolCall{Agent: &render.Spawned{}}},
		{Tool: &render.ToolCall{Agent: &render.Spawned{}, Failed: "No capacity left in this region"}},
	}
	f := &render.Fleet{}
	sumFleet(en, f, calls)
	require.Equal(t, render.Fleet{Title: "2 subagents", Known: "1 of 2 found", Span: "1m"}, *f)

	twice := &render.Fleet{}
	again := render.Turn{Tool: &render.ToolCall{Agent: &render.Spawned{ID: "a", URL: "/a", Tokens: 1000, From: noon, To: noon.Add(time.Minute)}}}
	sumFleet(en, twice, []render.Turn{again, again})
	require.Equal(t, []string{"1 subagent", "1K"}, []string{twice.Title, en.Compact(twice.TokensN)}, "a subagent that two calls name counts once")

	unseen := &render.Fleet{}
	again = render.Turn{Tool: &render.ToolCall{Agent: &render.Spawned{ID: "a"}}}
	sumFleet(en, unseen, []render.Turn{again, again, calls[0]})
	require.Equal(t, []string{"2 subagents", "1 of 2 found"}, []string{unseen.Title, unseen.Known}, "also before its session is here")
	views, err := loadViews()
	require.NoError(t, err)
	var out bytes.Buffer
	require.NoError(t, views["transcript_page"].ExecuteTemplate(&out, "agent-group", render.TurnGroup{Fleet: f, Tools: calls}))
	require.Contains(t, out.String(), "<span>1 of 2 found</span>")
	require.Contains(t, out.String(), `<span class="spawn-name spawn-reason" data-whole>No capacity left in this region</span>`)
	calls[2].Tool.Agent.Notice = true
	out.Reset()
	require.NoError(t, views["transcript_page"].ExecuteTemplate(&out, "agent-group", render.TurnGroup{Fleet: f, Tools: calls}))
	require.NotContains(t, out.String(), "data-whole", "the output below has the reason too")
}

func TestLargeAssistantTurnsAndCancellation(t *testing.T) {
	long := strings.Repeat("[", 1<<19) + "<x>" + strings.Repeat("]", 1<<19)
	normal := strings.Repeat("word ", 8000) + "**done**"
	in := []*prosav1.Turn{{Role: "assistant", Content: long}, {Role: "assistant", Content: normal}}
	start := time.Now()
	turns := buildDisplayTurns(t.Context(), en, in, "")
	require.Less(t, time.Since(start), 2*time.Second)
	require.Equal(t, render.PlainText(long), turns[0].Body)
	require.Contains(t, string(turns[1].Body), "<strong>done</strong>")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.Empty(t, buildDisplayTurns(ctx, en, in, ""))
}
