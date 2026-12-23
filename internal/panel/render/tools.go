package render

import (
	"fmt"
	"html/template"
	"sort"
	"strings"
	"time"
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

var toolNouns = []struct{ kind, one, many string }{
	{ToolRun, "command", "commands"},
	{ToolEdit, "edit", "edits"},
	{ToolRead, "read", "reads"},
	{ToolSearch, "search", "searches"},
	{ToolWeb, "web lookup", "web lookups"},
	{ToolMessage, "message", "messages"},
	{ToolWait, "check on background work", "checks on background work"},
	{ToolAsk, "question", "questions"},
	{ToolPlan, "plan update", "plan updates"},
	{ToolOther, "other call", "other calls"},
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
	TokensLabel       string
	Spend, SpendTitle string
	Duration          string
	Left, Width       float64 // percent of the group's time
	Report            bool    // the result is the subagent's answer
	Notice            bool    // the result says more than the row
	Inherited         bool    // copied from the parent's history
}

// Fleet is a run of subagents started one after the other.
type Fleet struct {
	Title, Span, Tokens string
	Model               string // when all have the same
	Known               string // "2 of 3 found", when the totals miss some
	Axis                bool   // more than one, so the times can be compared
	Notices             bool   // some results say more than their row
	Inherited           bool   // all of it
}

// callCounts writes "5 commands, 2 edits" from the calls of a group. Calls of
// one unknown tool keep its name.
func callCounts(in []Turn) (string, int) {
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
	nouns := append(toolNouns[:0:0], toolNouns...)
	sort.SliceStable(nouns, func(i, j int) bool { return counts[nouns[i].kind] > counts[nouns[j].kind] })
	var parts []string
	for _, n := range nouns {
		c := counts[n.kind]
		if c == 0 {
			continue
		}
		one, many := n.one, n.many
		if n.kind == ToolOther && len(other) == 1 {
			for name := range other {
				one, many = name+" call", name+" calls"
			}
		}
		if c == 1 {
			parts = append(parts, "1 "+one)
		} else {
			parts = append(parts, fmt.Sprintf("%d %s", c, many))
		}
	}
	return strings.Join(parts, ", "), failed
}
