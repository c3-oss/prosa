package render

import (
	"cmp"
	"html/template"
	"slices"
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/i18n"
)

// What a tool does, whatever the agent calls it.
const (
	ToolRun     = "run"
	ToolRead    = "read"
	ToolEdit    = "edit"
	ToolSearch  = "search"
	ToolWeb     = "web"
	ToolAgent   = "agent"
	ToolMessage = "message"
	ToolWait    = "wait"
	ToolAsk     = "ask"
	ToolPlan    = "plan"
	ToolOther   = "other"
)

var toolCounts = []struct{ kind, count string }{
	{ToolRun, i18n.Msg("{n} command|{n} commands")},
	{ToolEdit, i18n.Msg("{n} edit|{n} edits // changes to files")},
	{ToolRead, i18n.Msg("{n} read|{n} reads // of files")},
	{ToolSearch, i18n.Msg("{n} search|{n} searches // in files")},
	{ToolWeb, i18n.Msg("{n} web lookup|{n} web lookups")},
	{ToolMessage, i18n.Msg("{n} message|{n} messages")},
	{ToolWait, i18n.Msg("{n} check on background work|{n} checks on background work")},
	{ToolAsk, i18n.Msg("{n} question|{n} questions")},
	{ToolPlan, i18n.Msg("{n} plan update|{n} plan updates")},
	{ToolOther, i18n.Msg("{n} other call|{n} other calls")},
}

// ToolCall is one call as a line: its kind, what it was about and how it went.
type ToolCall struct {
	Kind, Name           string
	Detail, Where, Title string
	Output               bool   // Detail is the first line of the output
	Note                 string // "120 lines"
	Failed               string // "exit 1"
	To                   string // the agent a message went to
	Agent                *Spawned
}

// Spawned is the subagent a call started. Without a URL its session is unknown.
type Spawned struct {
	ID, URL           string
	Name, Task, Full  string
	Mark              template.HTML
	Agent, Model      string
	From, To          time.Time
	Tokens            int64
	Spend, SpendTitle string
	Duration          string
	Left, Width       float64 // percent of the group's time
	Report            bool    // the result is the subagent's answer
	Notice            bool    // the result says more than the row
	Inherited         bool    // copied from the parent's history
}

// Fleet is a run of subagents started one after the other.
type Fleet struct {
	Title, Span string
	TokensN     int64
	Model       string // when all have the same
	Known       string // "2 of 3 found", when the totals miss some
	Axis        bool   // more than one, so the times can be compared
	Notices     bool   // some results say more than their row
	Inherited   bool   // all of it
}

// callCounts writes "5 commands, 2 edits" from the calls of a group. Calls of
// one unknown tool keep its name.
func callCounts(l *i18n.Locale, in []Turn) (string, int) {
	counts, failed := map[string]int{}, 0
	other := map[string]bool{}
	for _, t := range in {
		if t.Tool == nil {
			return "", 0
		}
		counts[t.Tool.Kind]++
		if t.Tool.Kind == ToolOther {
			other[t.Tool.Name] = true
		}
		if t.Tool.Failed != "" {
			failed++
		}
	}
	order := slices.Clone(toolCounts)
	slices.SortStableFunc(order, func(a, b struct{ kind, count string }) int { return cmp.Compare(counts[b.kind], counts[a.kind]) })
	var parts []string
	for _, tool := range order {
		n := counts[tool.kind]
		switch {
		case n == 0:
		case tool.kind == ToolOther && len(other) == 1:
			for name := range other {
				parts = append(parts, l.N(n, "{n} {tool} call|{n} {tool} calls", "tool", name))
			}
		default:
			parts = append(parts, l.N(n, tool.count))
		}
	}
	return strings.Join(parts, ", "), failed
}
