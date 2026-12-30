package render

import (
	"fmt"
	"html/template"
	"sort"
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/i18n"
)

// Turn is the render-ready shape for one canonical turn. Mirrors the
// fields the sidepanel template needs without dragging in the proto
// types. Body is pre-rendered HTML.
//
// User turns also carry a structured UserExtras pointer when the
// content was wrapped in boilerplate (`<command-name>`,
// `<system-reminder>`, etc.). The template renders these as discrete
// chips / disclosure details so the bubble body stays focused on the
// human-authored prompt. Nil for non-user turns or for bare prompts
// with no wrappers.
type Turn struct {
	Role       string
	Speaker    string // the name to show for a user who is not the reader
	Kind       string
	ToolName   string
	Ts         time.Time
	Body       template.HTML
	Source     string // the JSON that Body was made of
	UserExtras *UserExtras
	Tool       *ToolCall // set on tool turns
	Notice     *Notice   // set on user turns that nobody typed
}

// Notice is a message that a tool wrote by itself, as a line. Body is what it
// opens to.
type Notice struct {
	Icon, Name, Detail string
	Note               string // "finished"
	Failed             string // "exit 1"
	Written            bool   // Body is formatted text
	WithPrompt         bool   // it came along with something the person sent
}

// UserExtras mirrors the renderable parts of sessiontext.UserMessage
// without exposing that type through the template.
type UserExtras struct {
	Command                 string
	CommandArgs             string
	CommandMessage          string
	Reminders               []string
	EnvContext              string
	Instructions            string
	CollaborationMode       string
	PermissionsInstructions string
	LocalCommandCaveat      string
	LocalCommandStdout      string
	LocalCommandStderr      string
	// GoalBudget and GoalScaffold are the Codex goal wrapper parts kept
	// out of the bubble body (which shows the human objective). The
	// template surfaces each as a collapsible disclosure.
	GoalBudget   string
	GoalScaffold string
}

// HasDetails reports whether any disclosure block (reminders, stdout,
// env_context, …) needs to be rendered below the bubble body.
func (e *UserExtras) HasDetails() bool {
	if e == nil {
		return false
	}
	return len(e.Reminders) > 0 || e.EnvContext != "" || e.Instructions != "" ||
		e.CollaborationMode != "" || e.PermissionsInstructions != "" ||
		e.LocalCommandCaveat != "" || e.LocalCommandStdout != "" ||
		e.LocalCommandStderr != "" || e.GoalBudget != "" || e.GoalScaffold != ""
}

// TurnGroup is one renderable block in the transcript. Either:
//   - Kind == "single"          → Turn is set, single bubble.
//   - Kind == "tool-group"      → Tools and Summary set, collapsible
//     run of consecutive tool_result turns.
//   - Kind == "agent-group"     → Tools and Fleet set, a run of calls that
//     each started a subagent.
//   - Kind == "thinking-group"  → Tools and Summary set, collapsible
//     run of consecutive thinking turns.
//   - Kind == "notice-group"    → Tools and Summary set, a run of messages
//     that nobody typed.
//   - Kind == "divider"         → Summary says how long the agent worked
//     (see DividerThreshold), or how long the person was away (see
//     pauseThreshold).
type TurnGroup struct {
	Kind    string
	Turn    Turn
	Tools   []Turn
	Summary string
	Counts  string // the calls of a tool group in words
	Failed  int
	Open    bool // short enough to show at once
	Fleet   *Fleet
}

// openCalls is the longest group of calls or notices that needs no opening.
const openCalls = 3

func isSpawn(t Turn) bool { return t.Tool != nil && t.Tool.Kind == ToolAgent }

// DividerThreshold is the shortest work of the agent that gets a
// "Worked for …" divider. pauseThreshold is the shortest wait for the person
// that gets a "… later" one.
const (
	DividerThreshold = 30 * time.Second
	pauseThreshold   = 10 * time.Minute
)

// waitedForPerson tells whether the time before t was the person's: t is what
// they sent, or their answer to the agent.
func waitedForPerson(t Turn) bool {
	if t.Role == "user" {
		return t.Notice == nil || t.Notice.WithPrompt
	}
	return t.Tool != nil && t.Tool.Kind == ToolAsk || strings.ToLower(t.ToolName) == "exitplanmode"
}

// Divider says what passed between two turns, if it was long. Both need a time.
func Divider(l *i18n.Locale, last, next Turn) (TurnGroup, bool) {
	if last.Ts.IsZero() || next.Ts.IsZero() {
		return TurnGroup{}, false
	}
	gap, label := next.Ts.Sub(last.Ts), ""
	switch waited := waitedForPerson(next); {
	case waited && gap >= pauseThreshold:
		label = l.T("{length} later // the person came back to the conversation", "length", l.Duration(gap))
	case !waited && gap >= DividerThreshold:
		label = l.T("Worked for {length}", "length", l.Duration(gap))
	}
	return TurnGroup{Kind: "divider", Summary: label}, label != ""
}

// GroupTurns walks in in order, coalescing maximal runs of
// Role=="tool" into one TurnGroup{Kind:"tool-group"}, or "agent-group" for
// those that start subagents, and maximal
// runs of Kind=="thinking" into TurnGroup{Kind:"thinking-group"}, and of
// notices into TurnGroup{Kind:"notice-group"};
// everything else stays as TurnGroup{Kind:"single"}. The original
// order is preserved.
//
// Between two turns some time apart goes a TurnGroup{Kind:"divider"}, such as
// "Worked for 2m 14s". Both turns must have a non-zero Ts for it.
func GroupTurns(l *i18n.Locale, in []Turn) []TurnGroup {
	if len(in) == 0 {
		return nil
	}
	out := make([]TurnGroup, 0, len(in))
	var pendingTools []Turn
	var pendingThinking []Turn
	var pendingNotices []Turn

	flushTools := func() {
		if len(pendingTools) == 0 {
			return
		}
		g := TurnGroup{
			Kind:    "tool-group",
			Tools:   pendingTools,
			Summary: toolGroupSummary(l, pendingTools),
			Open:    len(pendingTools) <= openCalls,
		}
		g.Counts, g.Failed = callCounts(l, pendingTools)
		if isSpawn(pendingTools[0]) {
			g.Kind, g.Fleet = "agent-group", &Fleet{}
		}
		out = append(out, g)
		pendingTools = nil
	}
	flushThinking := func() {
		if len(pendingThinking) == 0 {
			return
		}
		out = append(out, TurnGroup{
			Kind:    "thinking-group",
			Tools:   pendingThinking,
			Summary: thinkingGroupSummary(l, pendingThinking),
		})
		pendingThinking = nil
	}

	flushNotices := func() {
		if len(pendingNotices) == 0 {
			return
		}
		out = append(out, TurnGroup{
			Kind:    "notice-group",
			Tools:   pendingNotices,
			Summary: l.N(len(pendingNotices), "{n} automatic message|{n} automatic messages"),
			Open:    len(pendingNotices) <= openCalls,
		})
		pendingNotices = nil
	}

	for i, t := range in {
		// Check before adding to a pending bucket so the divider sits
		// between groups, not inside a coalesced run.
		if i > 0 {
			if d, ok := Divider(l, in[i-1], t); ok {
				flushTools()
				flushThinking()
				flushNotices()
				out = append(out, d)
			}
		}
		switch {
		case t.Notice != nil:
			flushTools()
			flushThinking()
			pendingNotices = append(pendingNotices, t)
		case t.Kind == "thinking":
			flushTools()
			flushNotices()
			pendingThinking = append(pendingThinking, t)
		case t.Role == "tool":
			flushThinking()
			flushNotices()
			if len(pendingTools) > 0 && isSpawn(t) != isSpawn(pendingTools[0]) {
				flushTools()
			}
			pendingTools = append(pendingTools, t)
		default:
			flushTools()
			flushThinking()
			flushNotices()
			out = append(out, TurnGroup{Kind: "single", Turn: t})
		}
	}
	flushTools()
	flushThinking()
	flushNotices()
	return out
}

// thinkingGroupSummary returns the label for the collapsed thinking block.
func thinkingGroupSummary(l *i18n.Locale, in []Turn) string {
	if len(in) <= 1 {
		return l.T("Processed // the agent thought")
	}
	return l.N(len(in), "Processed ({n} step)|Processed ({n} steps) // the agent thought")
}

// toolGroupSummary builds "Read ×3 · Bash ×1" from the tool turns in
// a group. Empty ToolName falls into a generic "tool" bucket.
func toolGroupSummary(l *i18n.Locale, in []Turn) string {
	if len(in) == 0 {
		return ""
	}
	counts := make(map[string]int, len(in))
	for _, t := range in {
		name := t.ToolName
		if name == "" {
			name = l.T("tool")
		}
		counts[name]++
	}
	names := make([]string, 0, len(counts))
	for n := range counts {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		if counts[names[i]] == counts[names[j]] {
			return names[i] < names[j]
		}
		return counts[names[i]] > counts[names[j]]
	})
	parts := make([]string, 0, len(names))
	for _, n := range names {
		parts = append(parts, fmt.Sprintf("%s ×%d", n, counts[n]))
	}
	return strings.Join(parts, " · ")
}
