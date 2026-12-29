package sessiontext

import (
	"encoding/json"
	"html"
	"path"
	"regexp"
	"strings"
)

// NoticeKind says what a message that nobody typed is about.
type NoticeKind string

// The kinds of Notice.
const (
	NoticeAgent    NoticeKind = "agent"    // a subagent ended or reported
	NoticeCommand  NoticeKind = "command"  // a command in the background
	NoticeMonitor  NoticeKind = "monitor"  // a watch on something
	NoticeWorkflow NoticeKind = "workflow" // several agents run by a script
	NoticeTask     NoticeKind = "task"     // other work in the background
	NoticeStopped  NoticeKind = "stopped"  // the person interrupted the agent
	NoticeSummary  NoticeKind = "summary"  // stands for the conversation so far
	NoticeApproval NoticeKind = "approval" // asks an agent to judge an action of another
	NoticeHook     NoticeKind = "hook"
	NoticeSkill    NoticeKind = "skill"
	NoticeSchedule NoticeKind = "schedule"
	NoticeOutput   NoticeKind = "output"  // what a slash command printed
	NoticeContext  NoticeKind = "context" // instructions and environment
)

// The states of work in the background.
const (
	NoticeDone    = "done"
	NoticeWaiting = "waiting"
	NoticeAgain   = "again"
	NoticeHalted  = "halted"
	NoticeFailed  = "failed"
)

// Notice is a user-role message that an agent's tool wrote by itself.
type Notice struct {
	Kind  NoticeKind
	Title string // the task, command or skill, in one line
	State string
	Exit  string // exit code of a command that failed
	Text  string // the report, the output or the whole message
}

const (
	compactOpening = "[CONTEXT COMPACTION — REFERENCE ONLY]"
	compactEnding  = "respond to the message below, not the summary above ---"
	skillRequest   = "The user has provided the following instruction alongside the skill invocation:"
	cronOpening    = "[IMPORTANT: You are running as a scheduled cron job"
)

var (
	taskSummary  = regexp.MustCompile(`(?s)^(Agent|Background agent|Background command|Monitor event:|Monitor|Dynamic workflow|Background workflow) "(.+)"(.*)$`)
	taskExit     = regexp.MustCompile(`exit code (-?\d+)`)
	interruption = regexp.MustCompile(`^\[Request interrupted by user[^\]\n]*\]$`)
	hookPrompt   = regexp.MustCompile(`(?s)^<hook_prompt[^>]*>(.*)</hook_prompt>$`)
	skillOpening = regexp.MustCompile(`^\[IMPORTANT: The user has invoked the "([^"\n]+)" skill`)
	agentsTitle  = regexp.MustCompile(`^# AGENTS\.md instructions(?: for [^\n]+)?\n\s*<INSTRUCTIONS>`)
)

// openings are the first words of messages that have no tag around them.
var openings = []struct {
	words *regexp.Regexp
	kind  NoticeKind
}{
	{regexp.MustCompile(`^This session is being continued from a previous conversation that ran out of context\. The (summary below covers|conversation is summarized below)`), NoticeSummary},
	{regexp.MustCompile(`^` + regexp.QuoteMeta(compactOpening)), NoticeSummary},
	{regexp.MustCompile(`^The following is the Codex agent history (whose request action you are assessing|added since your last approval assessment)`), NoticeApproval},
}

var taskKinds = map[string]NoticeKind{
	"Agent": NoticeAgent, "Background agent": NoticeAgent,
	"Background command": NoticeCommand,
	"Monitor event:":     NoticeMonitor, "Monitor": NoticeMonitor,
	"Dynamic workflow": NoticeWorkflow, "Background workflow": NoticeWorkflow,
}

// contextBlocks is more than an agent ever adds to one message.
const contextBlocks = 32

// contextTags hold what agents add on their own at the start of a prompt.
var contextTags = []string{
	"recommended_plugins", "INSTRUCTIONS", "user_instructions", "environment_context", "permissions instructions", "collaboration_mode",
	"system-reminder", "system_reminder", "fork-boilerplate", "local-command-caveat",
	"user_info", "project_layout", "git_status", "agent_transcripts", "rules", "agent_skills", "mcp_instructions",
}

// ParseNotice reads a user-role message that nobody typed. A message with
// anything else in it is not a notice.
func ParseNotice(raw string) (Notice, bool) {
	s := strings.TrimSpace(SanitizeForDisplay(raw))
	if added, own := splitAddition(s); added != "" && own != "" {
		n, ok := ParseNotice(own)
		n.Text = s
		return n, ok
	}
	if inner, ok := within(s, "task-notification"); ok {
		return taskNotice(inner), true
	}
	if inner, ok := within(s, "subagent_notification"); ok {
		return subagentNotice(inner), true
	}
	if _, ok := within(s, "turn_aborted"); ok || interruption.MatchString(s) {
		return Notice{Kind: NoticeStopped}, true
	}
	if m := hookPrompt.FindStringSubmatch(s); m != nil && !strings.Contains(m[1], "</hook_prompt>") {
		return Notice{Kind: NoticeHook, Text: strings.TrimSpace(m[1])}, true
	}
	if m := skillOpening.FindStringSubmatch(s); m != nil {
		return Notice{Kind: NoticeSkill, Title: m[1], Text: s}, true
	}
	if inner, ok := within(s, "skill"); ok {
		name, _, _ := extractFirst(inner, "<name>", "</name>")
		return Notice{Kind: NoticeSkill, Title: name, Text: inner}, true
	}
	if strings.HasPrefix(s, cronOpening) {
		_, task, _ := strings.Cut(s, "]\n\n")
		title, _, _ := strings.Cut(strings.TrimSpace(task), "\n")
		return Notice{Kind: NoticeSchedule, Title: title, Text: s}, true
	}
	for _, o := range openings {
		if o.words.MatchString(s) {
			return Notice{Kind: o.kind, Text: s}, true
		}
	}
	if isContext(s) {
		return Notice{Kind: NoticeContext, Text: s}, true
	}
	m := ParseUserMessage(s)
	output := strings.TrimSpace(m.LocalCommandStdout + "\n" + m.LocalCommandStderr)
	m.LocalCommandStdout, m.LocalCommandStderr = "", ""
	if output != "" && m.IsEmpty() {
		return Notice{Kind: NoticeOutput, Text: output}, true
	}
	return Notice{}, false
}

// splitAddition parts a summary or a skill that Hermes puts above a message
// from the message.
func splitAddition(s string) (added, own string) {
	marker := ""
	switch {
	case strings.HasPrefix(s, compactOpening):
		marker = compactEnding
	case skillOpening.MatchString(s):
		marker = skillRequest
	}
	at := strings.Index(s, marker) // the first: a person may quote it below
	if marker == "" || at < 0 {
		return "", s
	}
	at += len(marker)
	return strings.TrimSpace(s[:at]), strings.TrimSpace(s[at:])
}

// within returns what a tag that spans all of s holds. Two of the same tag can
// have a person's words between them, so they are not one.
func within(s, tag string) (string, bool) {
	inner, ok := strings.CutPrefix(s, "<"+tag+">")
	if !ok {
		return "", false
	}
	inner, ok = strings.CutSuffix(inner, "</"+tag+">")
	return strings.TrimSpace(inner), ok && !strings.Contains(inner, "</"+tag+">")
}

func taskNotice(s string) Notice {
	summary, rest, _ := extractFirst(s, "<summary>", "</summary>")
	summary = html.UnescapeString(summary)
	status, _, _ := extractFirst(rest, "<status>", "</status>")
	n := Notice{Kind: NoticeTask, Title: summary, Text: firstNonEmpty(widest(rest, "result"), widest(rest, "event"))}
	ending := ""
	if m := taskSummary.FindStringSubmatch(summary); m != nil {
		n.Kind, n.Title, ending = taskKinds[m[1]], m[2], m[3]
	}
	switch {
	case status == "failed":
		n.State = NoticeFailed
	case status == "killed" || status == "stopped" || strings.Contains(ending, "was stopped"):
		n.State = NoticeHalted
	case strings.Contains(ending, "is waiting on"):
		n.State = NoticeWaiting
	case strings.Contains(ending, "is working again"):
		n.State = NoticeAgain
	case status == "completed":
		n.State = NoticeDone
	}
	if m := taskExit.FindStringSubmatch(ending); m != nil && m[1] != "0" {
		n.Exit = m[1]
	}
	// A reason has no place in the line, so it opens the text.
	if _, why, ok := strings.Cut(ending, ": "); ok && n.State == NoticeFailed {
		n.Text = strings.TrimSpace(why + "\n\n" + n.Text)
	}
	return n
}

// widest is what a tag holds up to its last closing: a report can quote the tag.
func widest(s, tag string) string {
	_, inner, ok := strings.Cut(s, "<"+tag+">")
	end := strings.LastIndex(inner, "</"+tag+">")
	if !ok || end < 0 {
		return ""
	}
	return strings.TrimSpace(inner[:end])
}

func subagentNotice(s string) Notice {
	n := Notice{Kind: NoticeAgent, Text: s}
	var v struct {
		Path   string          `json:"agent_path"`
		Status json.RawMessage `json:"status"`
	}
	if json.Unmarshal([]byte(s), &v) != nil {
		return n
	}
	if v.Path != "" {
		n.Title = path.Base(v.Path)
	}
	var how struct {
		Completed *string `json:"completed"`
		Errored   *string `json:"errored"`
	}
	var word string
	switch {
	case json.Unmarshal(v.Status, &word) == nil && word == "shutdown":
		n.State, n.Text = NoticeHalted, ""
	case json.Unmarshal(v.Status, &how) != nil:
	case how.Errored != nil:
		n.State, n.Text = NoticeFailed, *how.Errored
	case how.Completed != nil:
		n.State, n.Text = NoticeDone, *how.Completed
	}
	return n
}

// isContext tells whether s is only blocks that agents add on their own.
func isContext(s string) bool {
	found := false
	for blocks := 0; s != ""; blocks++ {
		if blocks == contextBlocks {
			return false
		}
		if at := agentsTitle.FindStringIndex(s); at != nil && at[0] == 0 {
			s = "<INSTRUCTIONS>" + s[at[1]:]
			if !strings.Contains(s, "</INSTRUCTIONS>") {
				return true // cut in the middle
			}
		}
		rest, ok := afterContext(s)
		if !ok {
			return false
		}
		s, found = strings.TrimSpace(rest), true
	}
	return found
}

func afterContext(s string) (string, bool) {
	for _, tag := range contextTags {
		opening, _, ok := strings.Cut(s, ">")
		if opening != "<"+tag && !strings.HasPrefix(opening, "<"+tag+" ") || !ok || strings.ContainsAny(opening[1:], "<\n") {
			continue
		}
		closing := "</" + tag + ">"
		at := strings.Index(s, closing)
		if line := strings.Index(s, "\n"+closing); tag == "INSTRUCTIONS" && line > at && !strings.Contains(s[at:line], "<INSTRUCTIONS>") {
			at = line + 1 // instructions quote their own closing
		}
		if at < 0 {
			return "", false
		}
		return s[at+len(closing):], true
	}
	return "", false
}

func firstNonEmpty(all ...string) string {
	for _, s := range all {
		if s != "" {
			return s
		}
	}
	return ""
}
