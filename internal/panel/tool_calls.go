package panel

import (
	"context"
	"encoding/json"
	"math"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/render"
)

var toolKinds = map[string]string{
	"bash": render.ToolRun, "shell": render.ToolRun, "local_shell": render.ToolRun, "exec_command": render.ToolRun,
	"run_terminal_command": render.ToolRun, "run_terminal_cmd": render.ToolRun, "run_shell_command": render.ToolRun,
	"terminal": render.ToolRun, "execute_code": render.ToolRun, "run_command": render.ToolRun,

	"read": render.ToolRead, "read_file": render.ToolRead, "read_many_files": render.ToolRead, "view_file": render.ToolRead,
	"list_dir": render.ToolRead, "list_directory": render.ToolRead, "ls": render.ToolRead, "notebookread": render.ToolRead,

	"edit": render.ToolEdit, "multiedit": render.ToolEdit, "write": render.ToolEdit, "write_file": render.ToolEdit,
	"notebookedit": render.ToolEdit, "search_replace": render.ToolEdit, "replace": render.ToolEdit, "apply_patch": render.ToolEdit,
	"patch": render.ToolEdit, "edit_file": render.ToolEdit, "edit_file_v2": render.ToolEdit, "write_to_file": render.ToolEdit,

	"grep": render.ToolSearch, "glob": render.ToolSearch, "search_files": render.ToolSearch, "codebase_search": render.ToolSearch,
	"file_search": render.ToolSearch, "glob_file_search": render.ToolSearch, "grep_search": render.ToolSearch,
	"ripgrep_raw_search": render.ToolSearch, "toolsearch": render.ToolSearch, "session_search": render.ToolSearch,

	"webfetch": render.ToolWeb, "websearch": render.ToolWeb, "web_search": render.ToolWeb, "web_fetch": render.ToolWeb,
	"web_extract": render.ToolWeb, "google_web_search": render.ToolWeb, "read_url_content": render.ToolWeb,

	"agent": render.ToolAgent, "task": render.ToolAgent, "spawn_agent": render.ToolAgent, "spawn_subagent": render.ToolAgent,
	"delegate_task": render.ToolAgent,

	"sendmessage": render.ToolMessage, "send_message": render.ToolMessage, "followup_task": render.ToolMessage,
	"send_message_to_thread": render.ToolMessage, "send_message_to_user_async": render.ToolMessage,

	"wait": render.ToolWait, "wait_agent": render.ToolWait, "sleep": render.ToolWait, "monitor": render.ToolWait,
	"list_agents": render.ToolWait, "get_command_or_subagent_output": render.ToolWait, "taskoutput": render.ToolWait,
	"taskstop": render.ToolWait, "interrupt_agent": render.ToolWait, "schedulewakeup": render.ToolWait,

	"askuserquestion": render.ToolAsk, "request_user_input": render.ToolAsk, "request_user_input_async": render.ToolAsk,

	"todowrite": render.ToolPlan, "todo_write": render.ToolPlan, "todo": render.ToolPlan, "update_plan": render.ToolPlan,
	"taskcreate": render.ToolPlan, "taskupdate": render.ToolPlan, "exitplanmode": render.ToolPlan,
}

var (
	toolExit     = regexp.MustCompile(`^(?:Exit code|exit:) (\d+)\s*\n?`)
	toolPath     = regexp.MustCompile(`^(?:The file (.+?) has been |File created successfully at: (.+?)(?: \(file state|\n|$))`)
	toolQuery    = regexp.MustCompile(`^Web search results for query: "(.+?)"\s*(?:\n|$)`)
	toolFetched  = regexp.MustCompile(`^Fetched https?://(\S+) \(`)
	toolSummary  = regexp.MustCompile(`(?m)^Summary: (.+)$`)
	toolLineMark = regexp.MustCompile(`^\s*\d+(?:\t|→)`)
	agentID      = regexp.MustCompile(`(?:agentId|subagent_id): ([0-9A-Za-z-]+)`)
	agentAbout   = regexp.MustCompile(`(?m)^description: (.+)$`)
	agentPreface = regexp.MustCompile(`(?s)\A\s*<tools-used-before-summary>.*?</tools-used-before-summary>`)
	agentRefused = regexp.MustCompile(`^(?:collab spawn failed: (.+)|(Concurrent subagent limit reached)|(?s:<tool_use_error>(.+?)</tool_use_error>))`)
)

// agentNotices open a result that only says the subagent was started.
var agentNotices = []string{"Async agent launched", "Subagent started in background", "Fork started"}

// describeTool reads a call from the tool's name and what it returned: the
// arguments of a call are not part of a transcript. root is the folder of the
// session.
func describeTool(l *i18n.Locale, name, output, root string) *render.ToolCall {
	c := &render.ToolCall{Kind: toolKinds[strings.ToLower(name)], Name: toolLabel(l, name)}
	if c.Kind == "" {
		c.Kind = render.ToolOther
	}
	output = strings.TrimSpace(output)
	if c.Kind == render.ToolAgent {
		describeSpawn(l, c, output)
		if name == "spawn_agent" && c.Failed == "" && !strings.HasPrefix(output, "{") {
			c.Failed = firstLine(output) // Codex answers a started one with JSON
			c.Agent.Report, c.Agent.Notice = false, output != c.Failed
		}
		return c
	}
	if m := toolExit.FindStringSubmatch(output); m != nil {
		output = output[len(m[0]):]
		if m[1] != "0" {
			c.Failed = l.T("exit {code}", "code", m[1])
		}
	}
	switch {
	case strings.HasPrefix(output, "<tool_use_error>"):
		c.Failed = l.T("failed // a tool call")
		output = strings.TrimSuffix(strings.TrimPrefix(output, "<tool_use_error>"), "</tool_use_error>")
	case strings.HasPrefix(output, "The user doesn't want to"):
		c.Failed = l.T("declined // the person did not allow the call")
	case c.Kind != render.ToolRun && strings.HasPrefix(output, "Error: "):
		c.Failed = l.T("failed // a tool call")
		output = strings.TrimPrefix(output, "Error: ")
	}

	switch {
	case c.Failed != "":
		c.Detail = firstLine(output)
	case toolPath.MatchString(output):
		m := toolPath.FindStringSubmatch(output)
		file := firstNonEmpty(m[1], m[2])
		c.Detail, c.Title = path.Base(file), file
		c.Where = shortFolder(path.Dir(file), root)
	case toolQuery.MatchString(output):
		c.Detail = toolQuery.FindStringSubmatch(output)[1]
	case toolFetched.MatchString(output):
		c.Detail = toolFetched.FindStringSubmatch(output)[1]
	case toolSummary.MatchString(output) && name == "Workflow":
		c.Detail = toolSummary.FindStringSubmatch(output)[1]
	case strings.HasPrefix(output, "Launching skill: "):
		c.Detail = strings.TrimPrefix(firstLine(output), "Launching skill: ")
	case strings.HasPrefix(output, "{") && describeJSON(l, c, output):
	default:
		c.Detail, c.Output = firstLine(output), true
		c.Note = outputLength(l, output)
	}
	if c.Title == "" {
		c.Title = c.Detail
	}
	return c
}

func describeSpawn(l *i18n.Locale, c *render.ToolCall, output string) {
	s := &render.Spawned{}
	c.Agent = s
	if m := agentRefused.FindStringSubmatch(output); m != nil {
		reason := strings.TrimSpace(firstNonEmpty(m[1], m[2], m[3]))
		c.Failed = firstLine(reason)
		s.Notice = c.Failed != reason || m[0] != output
		return
	}
	if m := agentAbout.FindStringSubmatch(output); m != nil {
		s.Name = m[1]
	}
	var started struct {
		TaskName string `json:"task_name"`
		Nickname string `json:"nickname"`
		AgentID  string `json:"agent_id"`
	}
	if json.Unmarshal([]byte(output), &started) == nil {
		s.Name = firstNonEmpty(path.Base("/"+started.TaskName), started.Nickname)
		if s.Name == "/" {
			s.Name = started.Nickname
		}
		s.ID = started.AgentID
	} else if ids := agentID.FindAllStringSubmatch(output, -1); ids != nil {
		s.ID = ids[len(ids)-1][1]
	}
	if strings.HasPrefix(output, "Fork started") {
		s.Name = l.T("This session")
	}
	s.Report = agentReport(output) != "" && started.TaskName == "" && started.AgentID == ""
	for _, notice := range agentNotices {
		if strings.HasPrefix(output, notice) {
			s.Report = false
		}
	}
	s.Notice = !s.Report
}

// agentReport is what the subagent wrote, without the lines Claude Code puts
// around it.
func agentReport(output string) string {
	if strings.HasPrefix(output, "agentId: ") {
		return ""
	}
	if i := strings.LastIndex(output, "\nagentId: "); i >= 0 {
		output = output[:i]
	}
	return strings.TrimSpace(agentPreface.ReplaceAllString(output, ""))
}

// describeJSON reads the few fields that say something to a person.
func describeJSON(l *i18n.Locale, c *render.ToolCall, output string) bool {
	var v struct {
		Message string `json:"message"`
		Resumed string `json:"resumedAgentId"`
		Pin     struct {
			ID string `json:"id"`
		} `json:"pin"`
		Agents []struct {
			Status json.RawMessage `json:"agent_status"`
		} `json:"agents"`
	}
	if json.Unmarshal([]byte(output), &v) != nil {
		return false
	}
	if n := len(v.Agents); n > 0 {
		running := 0
		for _, a := range v.Agents {
			if string(a.Status) == `"running"` {
				running++
			}
		}
		c.Detail = l.N(n, "{n} agent, {running} running|{n} agents, {running} running", "running", running)
		return true
	}
	c.To = firstNonEmpty(v.Pin.ID, v.Resumed)
	c.Detail = firstLine(v.Message)
	return c.Detail != ""
}

// toolLabel writes mcp__slack__users_search as "slack users search".
func toolLabel(l *i18n.Locale, name string) string {
	if name == "" {
		return l.T("tool")
	}
	name = strings.TrimPrefix(name, "mcp__")
	return strings.ReplaceAll(strings.ReplaceAll(name, "__", " "), "_", " ")
}

// firstLine is the first line of s with a letter or a digit in it.
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(toolLineMark.ReplaceAllString(line, ""))
		if strings.ContainsFunc(line, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
			if r := []rune(line); len(r) > 240 {
				line = string(r[:240]) + "…"
			}
			return line
		}
	}
	return ""
}

// outputLength counts the lines kept. A longer output ends in an ellipsis.
func outputLength(l *i18n.Locale, s string) string {
	kept, cut := strings.CutSuffix(s, "\n…")
	n := strings.Count(kept, "\n") + 1
	switch {
	case s == "" || n == 1 && !cut:
		return ""
	case cut:
		return l.N(n, "over {n} line|over {n} lines")
	}
	return l.N(n, "{n} line|{n} lines")
}

// shortFolder is a folder relative to the session's, or its last three names.
func shortFolder(dir, root string) string {
	if root != "" && dir == root {
		return ""
	}
	if rest, ok := strings.CutPrefix(dir, strings.TrimSuffix(root, "/")+"/"); ok && root != "" {
		dir = rest
	} else {
		dir = shortenHomePath(dir)
	}
	if parts := strings.Split(dir, "/"); len(parts) > 4 {
		return "…/" + strings.Join(parts[len(parts)-3:], "/")
	}
	return dir
}

// spawnSlack is how far apart a spawn and the first moment of its session, or
// a report and the last, may be recorded. Two sessions, or two calls, whose
// distances differ by less than spawnTie cannot be told apart. Calls further
// than spawnReach from each other never want the same session. A call that names
// a session within spawnNamed of that moment leaves it to no other.
const (
	spawnSlack = 2 * time.Second
	spawnTie   = 250 * time.Millisecond
	spawnNamed = spawnSlack + spawnTie
	spawnReach = 2 * spawnNamed
)

func hasAgents(turns []render.Turn) bool {
	return slices.ContainsFunc(turns, func(t render.Turn) bool { return t.Tool != nil && (t.Tool.Agent != nil || t.Tool.To != "") })
}

// linkAgents finds the session behind each subagent the turns mention.
// Claude Code and Grok Build name it: a child of the open session or, when that
// is a subagent too, a sibling. Codex names a task, and the session is the child
// that starts at that moment. cut tells whether the session has turns before
// and after these. Only what lies within spawnReach of a call decides its link,
// so every page of a transcript gives the same one.
func (p *Panel) linkAgents(ctx context.Context, turns []render.Turn, cut turnCut, rel relatives, l *i18n.Locale, link func(string) string) {
	self, near := rel.self, map[string]*prosav1.Session{}
	for _, s := range slices.Concat(rel.children, rel.siblings) {
		if s.Id != self.Id {
			near[s.Id] = s
		}
	}
	claim := func(a *render.Spawned, s *prosav1.Session) {
		fillSpawned(l, a, s, link)
		if s.FirstPrompt == self.FirstPrompt {
			a.Task = "" // a copy of this session, with its prompt
		}
	}
	began := sessionStartedAt(self)
	var unnamed []*render.Turn
	taken := map[moment]bool{} // those that a call names
	for i := range turns {
		t := &turns[i]
		c := t.Tool
		if c == nil {
			continue
		}
		if c.To != "" {
			if s := p.sessionNamed(ctx, c.To, near); s != nil {
				title, _ := promptTitle(l, s.FirstPrompt)
				c.Detail, c.Title = l.T("to {title} // a message to an agent", "title", title), s.FirstPrompt
			}
		}
		if c.Agent == nil {
			continue
		}
		// Codex, and a fork in Claude Code, start with a copy of the parent's
		// history. What it names there began before the copy.
		first := self.GetParentSessionId() != "" && t.Ts.Sub(began).Abs() < spawnSlack
		codex, claude := first && self.Agent == "codex", first && self.Agent == "claude-code"
		if c.Failed != "" {
			c.Agent.Inherited = codex // a fork in Claude Code may be the one that failed
			continue
		}
		s := firstOf(near, c.Agent.ID, "agent-"+c.Agent.ID)
		if s != nil {
			c.Agent.ID = s.Id
		}
		switch {
		case codex || claude && (c.Agent.ID == "" || s != nil && sessionStartedAt(s).Before(began)):
			c.Agent.Inherited = true
		case c.Agent.ID == "":
			if self.Agent != "grok-build" { // its calls all have the time of the session
				unnamed = append(unnamed, t)
			}
		case s != nil:
			claim(c.Agent, s)
			if m := (moment{s.Id, c.Agent.Report}); t.Ts.Sub(m.of(s)).Abs() <= spawnNamed {
				taken[m] = true
			}
		}
	}
	for t, s := range pairByTime(unnamed, rel.children, taken) {
		if !cut.near(turns, t.Ts) {
			claim(t.Tool.Agent, s)
		}
	}
}

// turnCut tells whether a session goes on before and after some of its turns.
type turnCut struct{ before, after bool }

// near is true when a turn that is not here could compete with one at that
// moment.
func (c turnCut) near(turns []render.Turn, at time.Time) bool {
	return c.before && at.Sub(turns[0].Ts) <= spawnReach || c.after && turns[len(turns)-1].Ts.Sub(at) <= spawnReach
}

func firstOf(by map[string]*prosav1.Session, ids ...string) *prosav1.Session {
	for _, id := range ids {
		if s := by[id]; s != nil {
			return s
		}
	}
	return nil
}

// sessionNamed looks beyond the family: a message can go to any session.
func (p *Panel) sessionNamed(ctx context.Context, id string, family map[string]*prosav1.Session) *prosav1.Session {
	held := p.memory(ctx).index.loaded()
	for _, full := range []string{id, "agent-" + id} {
		if s := family[full]; s != nil {
			return s
		}
		if f := held.ids[full]; f != nil {
			return f.S
		}
	}
	return nil
}

// moment is the start of a session, where its launch is, or its end, where its
// report is.
type moment struct {
	id  string
	end bool
}

func (m moment) of(s *prosav1.Session) time.Time {
	from, to := sessionSpan(s)
	if m.end {
		return to
	}
	return from
}

// pairByTime pairs each call with the session that began at that moment, or
// ended when the call holds its report. Both must be clearly the nearest to
// each other, and no other call may have taken that moment by name.
func pairByTime(calls []*render.Turn, sessions []*prosav1.Session, taken map[moment]bool) map[*render.Turn]*prosav1.Session {
	const never = time.Duration(math.MaxInt64)
	calls = slices.DeleteFunc(slices.Clone(calls), func(t *render.Turn) bool { return t.Ts.IsZero() })
	gap := func(t *render.Turn, s *prosav1.Session) time.Duration {
		m := moment{s.Id, t.Tool.Agent.Report}
		if taken[m] {
			return never
		}
		return t.Ts.Sub(m.of(s)).Abs()
	}
	out := map[*render.Turn]*prosav1.Session{}
	for i, t := range calls {
		k := clearlyNearest(len(sessions), func(k int) time.Duration { return gap(t, sessions[k]) })
		if k < 0 {
			continue
		}
		// The launch of a subagent and its report both belong to it.
		if clearlyNearest(len(calls), func(j int) time.Duration {
			if calls[j].Tool.Agent.Report != t.Tool.Agent.Report {
				return never
			}
			return gap(calls[j], sessions[k])
		}) == i {
			out[t] = sessions[k]
		}
	}
	return out
}

// clearlyNearest is the one of n within reach that no other comes close to, or
// -1.
func clearlyNearest(n int, gap func(int) time.Duration) int {
	best, least, second := -1, time.Duration(math.MaxInt64), time.Duration(math.MaxInt64)
	for i := range n {
		switch g := gap(i); {
		case g < least:
			best, least, second = i, g, least
		case g < second:
			second = g
		}
	}
	if least >= spawnSlack || second-least < spawnTie {
		return -1
	}
	return best
}

func fillSpawned(l *i18n.Locale, a *render.Spawned, s *prosav1.Session, link func(string) string) {
	usage := tokenUsageFromProto(s.GetUsage())
	a.ID, a.URL = s.Id, link(s.Id)
	a.Mark, a.Agent = agentMark(s.Agent), displayAgent(s.Agent)
	a.Task, _ = promptTitle(l, s.FirstPrompt)
	a.Full = s.FirstPrompt
	if s.GetModel() != "" {
		a.Model = displayModel(l, s.GetModel())
	}
	a.From, a.To = sessionSpan(s)
	a.Tokens = usage.TotalTokens
	cost := sessionCostSummary(s)
	a.Spend, a.SpendTitle = spendLabel(l, cost), costSummaryLabel(l, cost)
}

// groupTurns groups the turns for the page and gives each run of subagents its
// totals and a shared time axis.
func groupTurns(l *i18n.Locale, turns []render.Turn) []render.TurnGroup {
	groups := render.GroupTurns(l, turns)
	for _, g := range groups {
		if g.Fleet != nil {
			sumFleet(l, g.Fleet, g.Tools)
		}
	}
	return groups
}

func sumFleet(l *i18n.Locale, f *render.Fleet, calls []render.Turn) {
	var from, to time.Time
	var tokens int64
	started, linked := 0, 0
	found, counted := map[string]bool{}, map[string]bool{} // several calls may name one session
	f.Inherited = true
	for _, t := range calls {
		found[t.Tool.Agent.ID] = found[t.Tool.Agent.ID] || t.Tool.Agent.URL != ""
		f.Inherited = f.Inherited && t.Tool.Agent.Inherited
	}
	for _, t := range calls {
		a := t.Tool.Agent
		f.Notices = f.Notices || a.Notice
		elsewhere := a.URL == "" && a.ID != "" && found[a.ID]
		if t.Tool.Failed != "" || elsewhere || counted[a.ID] {
			continue
		}
		counted[a.ID] = a.ID != ""
		started++
		if a.URL == "" {
			continue
		}
		linked++
		tokens += a.Tokens
		if model := firstNonEmpty(a.Model, a.Agent); linked == 1 {
			f.Model = model
		} else if f.Model != model {
			f.Model = ""
		}
		if from.IsZero() || a.From.Before(from) {
			from = a.From
		}
		if a.To.After(to) {
			to = a.To
		}
	}
	f.Title = l.N(started, "{n} subagent|{n} subagents")
	if started == 0 {
		f.Title = l.T("No subagent started")
	}
	if linked == 0 {
		return
	}
	span := max(to.Sub(from), time.Second)
	f.Axis = linked > 1
	if linked < started { // none at all has no totals to explain
		f.Model, f.Known = "", l.T("{part} of {whole} found // sessions of subagents", "part", linked, "whole", started)
	}
	f.Span = l.Duration(span)
	f.TokensN = tokens
	shortenTasks(calls)
	pct := func(d time.Duration) float64 { return math.Round(float64(d)/float64(span)*1e4) / 100 }
	for _, t := range calls {
		if a := t.Tool.Agent; a.URL != "" {
			a.Duration = l.Duration(a.To.Sub(a.From))
			a.Width = max(pct(a.To.Sub(a.From)), 1.2)
			a.Left = min(pct(a.From.Sub(from)), 100-a.Width)
		}
	}
}

// shortenTasks starts each task where it differs from the others.
func shortenTasks(calls []render.Turn) {
	tasks := make([]branch, len(calls))
	for i, t := range calls {
		tasks[i].Title = t.Tool.Agent.Task
	}
	trimShared(tasks)
	for i, t := range calls {
		t.Tool.Agent.Task = tasks[i].Title
	}
}
