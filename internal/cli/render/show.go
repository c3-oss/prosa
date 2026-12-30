package render

import (
	"cmp"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/c3-oss/prosa/internal/sessiontext"
	"github.com/c3-oss/prosa/pkg/session"
)

type SessionDetail struct {
	Session session.Session
	Tools   []session.ToolUsage
	Turns   []session.Turn
	// FirstTurn is the number of Turns[0], and TurnCount how many the session has, where
	// Turns holds only a part of them.
	FirstTurn, TurnCount int
	Around               int64 // ID of the selected turn in a search window
	Width                int
	// MaxOutputLines caps the number of lines printed per turn. 0 means
	// no cap.
	MaxOutputLines int
	// FoldOutput shows only the first lines of what tools printed and of the agent's
	// thinking, while MaxOutputLines sets no cap.
	FoldOutput bool
	// DeviceLabels maps device_id → friendly_name for the header line.
	DeviceLabels map[string]string
}

const (
	// showMaxWidth is a comfortable measure for prose.
	showMaxWidth    = 100
	foldedLines     = 8
	showFieldWidth  = 9
	showTitleLines  = 3
	outputIndent    = "  "
	outputRail      = "│ "
	unfoldedCommand = "`--max-output-lines 0` shows tool output in full"
)

// ShowSession writes what the session was and then its transcript, as a conversation.
func ShowSession(w io.Writer, d SessionDetail) error {
	if d.Width <= 0 {
		d.Width = 80
	}
	d.Width = min(d.Width, showMaxWidth)
	d.Session = visibleSession(d.Session)
	showHeader(w, d)

	if len(d.Turns) == 0 {
		fmt.Fprintf(w, "\n%s\n", hint("no projected turns; use `prosa show --raw <id>` for preserved source"))
		return nil
	}
	t := transcript{w: w, SessionDetail: d}
	for _, turn := range d.Turns {
		if d.Around > 0 && turn.ID == d.Around {
			t.gap()
			fmt.Fprintln(w, StyleAccent.Render(fmt.Sprintf("→ match (--around %d)", d.Around)))
			t.fresh = true
		}
		t.turn(turn)
	}
	if part := d.part(); part != "" {
		if part = "turn " + part; len(d.Turns) > 1 {
			part = strings.Replace(part, "turn ", "turns ", 1)
		}
		fmt.Fprintf(w, "\n%s\n", hint(fmt.Sprintf("%s of %d", part, d.TurnCount)))
	}
	if t.folded {
		fmt.Fprintf(w, "\n%s\n", hint(unfoldedCommand))
	}
	return nil
}

func showHeader(w io.Writer, d SessionDetail) {
	s := d.Session
	title := sessionTitle(s)
	if title == NoPromptPlaceholder {
		fmt.Fprintln(w, StyleMuted.Render(title))
	} else {
		lines := WrapText(title, StyleHeader, d.Width)
		if len(lines) > showTitleLines {
			lines = append(lines[:showTitleLines-1], lines[showTitleLines-1]+StyleMuted.Render(" …"))
		}
		fmt.Fprintln(w, strings.Join(lines, "\n"))
	}
	project := projectLabel(s)
	facts := []string{
		projectColors([]Share{{project, 1}}).style(project).Render(project),
		StyleSoft.Render(agentLabel(s.Agent)),
	}
	for _, kind := range s.Kinds {
		facts = append(facts, StyleMuted.Render(Visible(kind)))
	}
	if device := DeviceLabel(d.DeviceLabels, s.DeviceID); device != "" {
		facts = append(facts, StyleMuted.Render(device))
	}
	rule := StyleRail.Render(strings.Repeat("─", d.Width))
	fmt.Fprintf(w, "%s\n%s\n", strings.Join(facts, StyleMuted.Render(" · ")), rule)

	field := func(label, value string) {
		if value != "" {
			fmt.Fprintf(w, "%s %s\n", StyleMuted.Render(padRight(label, showFieldWidth)), value)
		}
	}
	start := s.StartedAt.Local()
	field("started", start.Format("2006-01-02 15:04")+StyleMuted.Render(" · "+start.Weekday().String()))
	field("duration", shortDuration(s.LastActivityAt.Sub(s.StartedAt)))
	wrapped := func(label string, values ...piece) {
		lines := renderLines(wrapPieces(values, d.Width-showFieldWidth-1))
		field(label, strings.Join(lines, "\n"+strings.Repeat(" ", showFieldWidth+1)))
	}
	wrapped("branches", newPiece(strings.Join(s.Branches, ", "), lipgloss.NewStyle()))
	wrapped("PRs", newPiece(strings.Join(s.PullRequests, ", "), lipgloss.NewStyle()))
	field("model", stringPtrValue(s.Model))
	if u := s.Usage; u != nil && u.TotalTokens > 0 {
		field("tokens", formatInt(u.TotalTokens)+StyleMuted.Render(fmt.Sprintf(
			" · input %s · output %s", formatInt(u.InputTokens), formatInt(u.OutputTokens),
		)))
	}
	field("tools", toolCounts(d.Tools, d.Width-showFieldWidth-1))
	if s.ParentSessionID != nil {
		field("parent", Visible(*s.ParentSessionID))
	}
	if profile := session.ProfileOrDefault(s.Profile); profile != session.DefaultProfile {
		field("profile", Visible(profile))
	}
	field("id", StyleAccent.Render(s.ID))
	raw := []piece{newPiece(AbbreviateHome(s.RawPath), lipgloss.NewStyle())}
	if s.PrunedAt != nil {
		raw = append(raw, newPiece("  (pruned · raw on server)", StyleMuted))
	}
	wrapped("raw", raw...)
	fmt.Fprintln(w, rule)
}

// toolCounts lists the tools with their uses, as many as fit on one line.
func toolCounts(tools []session.ToolUsage, width int) string {
	var parts []string
	used := 0
	for i, tool := range tools {
		if tool.Name == "" {
			continue
		}
		name, count := Visible(tool.Name), formatInt(int64(tool.Count))
		n := lipgloss.Width(name) + 1 + len(count) + 3
		if len(parts) > 0 && used+n+len("+99 more") > width {
			parts = append(parts, StyleMuted.Render(fmt.Sprintf("+%d more", len(tools)-i)))
			break
		}
		parts = append(parts, name+" "+StyleMuted.Render(count))
		used += n
	}
	return strings.Join(parts, StyleMuted.Render(" · "))
}

type transcript struct {
	SessionDetail
	w       io.Writer
	speaker string
	day     time.Time
	folded  bool
	fresh   bool // nothing yet below the last heading
}

// turn writes one turn. A heading comes only when somebody else speaks; what tools
// printed belongs to the agent's part of the conversation.
func (t *transcript) turn(turn session.Turn) {
	switch turn.Kind {
	case session.KindToolResult, session.KindOperational, session.KindThinking:
		name := cmp.Or(turn.ToolName, turn.Kind)
		if turn.Kind == session.KindToolResult && turn.ToolName == "" {
			name = "tool"
		}
		if agent := speaker("assistant", t.Session); agent != t.speaker {
			t.heading(agent, session.Turn{Timestamp: turn.Timestamp})
		}
		t.output(name, turn.Content)
		return
	}
	who := speaker(turn.Role, t.Session)
	if turn.Role != "user" {
		if strings.TrimSpace(turn.Content) == "" {
			return
		}
		t.heading(who, turn)
		t.lines(t.capped(markdownLines(turn.Content, t.Width)))
		return
	}
	if n, ok := sessiontext.ParseNotice(turn.Content); ok {
		t.notice(n)
		return
	}
	t.heading(who, turn)
	m := sessiontext.ParseUserMessage(turn.Content)
	if m.Command != "" {
		command := "/" + strings.TrimPrefix(m.Command, "/")
		t.lines(renderLines(wrapPieces([]piece{newPiece(command, StyleAccent), newPiece(" "+m.CommandArgs, lipgloss.NewStyle())}, t.Width)))
	}
	if m.Body != "" {
		t.lines(t.capped(WrapText(m.Body, lipgloss.NewStyle(), t.Width)))
	}
	if out := cmp.Or(m.LocalCommandStderr, m.LocalCommandStdout); out != "" {
		t.output("output", out)
	}
	if added := additions(m); added != "" {
		t.lines([]string{StyleMuted.Render(added)})
	}
}

func (t *transcript) lines(lines []string) {
	t.fresh = false
	for _, line := range lines {
		fmt.Fprintln(t.w, line)
	}
}

// gap sets a block apart from the one before it.
func (t *transcript) gap() {
	if !t.fresh {
		fmt.Fprintln(t.w)
	}
	t.fresh = false
}

// heading starts the part of another speaker. The line across the page marks where a
// person took over.
func (t *transcript) heading(who string, turn session.Turn) {
	t.gap()
	if who == t.speaker {
		return
	}
	t.speaker, t.fresh = who, true
	style, fill := StyleHeader, " "
	if turn.Role == "user" {
		style, fill = StyleAccent.Bold(true), "─"
	}
	name, when := truncateWidth(who, t.Width/2), ""
	if !turn.Timestamp.IsZero() {
		at := turn.Timestamp.Local()
		when = at.Format("15:04")
		if day := localDay(at); !day.Equal(t.day) && !day.Equal(localDay(t.Session.StartedAt)) {
			when = at.Format("2006-01-02 15:04")
			t.day = day
		}
	}
	line := style.Render(name)
	if gap := t.Width - lipgloss.Width(name) - lipgloss.Width(when) - 2; gap > 0 && (when != "" || fill != " ") {
		if when == "" {
			gap++
		}
		line += " " + StyleRail.Render(strings.Repeat(fill, gap)) + " " + StyleMuted.Render(when)
	}
	fmt.Fprintln(t.w, strings.TrimRight(line, " "))
}

// output writes what a tool printed, set back behind a rail.
func (t *transcript) output(name, content string) {
	content = strings.TrimRight(content, "\n ")
	t.gap()
	fmt.Fprintf(t.w, "%s%s\n", outputIndent, StyleSoft.Render(Visible(name)))
	if content == "" {
		return
	}
	whole := !t.FoldOutput && t.MaxOutputLines == 0
	lines := strings.Split(content, "\n")
	limit := t.MaxOutputLines
	if limit == 0 && t.FoldOutput {
		limit = foldedLines
	}
	hidden := 0
	if limit > 0 && len(lines) > limit {
		hidden = len(lines) - limit
		lines = lines[:limit]
	}
	rail := outputIndent + StyleRail.Render(outputRail)
	t.lines(prefixed(foldLines(strings.Join(lines, "\n"), StyleMuted, t.Width-lipgloss.Width(rail), whole), rail))
	if hidden > 0 {
		t.folded = t.folded || t.MaxOutputLines == 0
		fmt.Fprintf(t.w, "%s%s\n", rail, StyleMuted.Render("… "+plural(hidden, "more line")))
	}
}

// capped applies --max-output-lines to a message.
func (t *transcript) capped(lines []string) []string {
	if t.MaxOutputLines <= 0 || len(lines) <= t.MaxOutputLines {
		return lines
	}
	return append(lines[:t.MaxOutputLines:t.MaxOutputLines], StyleMuted.Render("…"))
}

var noticeNames = map[sessiontext.NoticeKind]string{
	sessiontext.NoticeAgent:    "subagent",
	sessiontext.NoticeCommand:  "background command",
	sessiontext.NoticeMonitor:  "monitor",
	sessiontext.NoticeWorkflow: "workflow",
	sessiontext.NoticeTask:     "background task",
	sessiontext.NoticeStopped:  "interrupted",
	sessiontext.NoticeSummary:  "summary of the conversation so far",
	sessiontext.NoticeApproval: "approval request",
	sessiontext.NoticeHook:     "hook",
	sessiontext.NoticeSkill:    "skill",
	sessiontext.NoticeSchedule: "scheduled run",
	sessiontext.NoticeOutput:   "output",
	sessiontext.NoticeContext:  "context",
}

// notice writes a message that nobody typed on its own terms, instead of as words of the
// person.
func (t *transcript) notice(n sessiontext.Notice) {
	t.output(truncateWidth(noticeName(n), t.Width-len(outputIndent)), n.Text)
}

func noticeName(n sessiontext.Notice) string {
	name := noticeNames[n.Kind]
	for _, more := range []string{normalizeDisplayText(n.Title), n.State} {
		if more != "" {
			name += " · " + more
		}
	}
	if n.Exit != "" {
		name += " · exit " + n.Exit
	}
	return name
}

// additions names what an agent put around the words of the person.
func additions(m sessiontext.UserMessage) string {
	var parts []string
	if n := len(m.Reminders); n > 0 {
		parts = append(parts, plural(n, "reminder"))
	}
	for _, block := range []struct{ name, text string }{
		{"environment", m.EnvContext},
		{"instructions", m.Instructions},
		{"collaboration mode", m.CollaborationMode},
		{"permissions", m.PermissionsInstructions},
		{"goal budget", m.GoalBudget},
	} {
		if block.text != "" {
			parts = append(parts, block.name)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "+ " + strings.Join(parts, ", ") + " added by the agent"
}

// speaker names who wrote a message. A subagent takes its messages from another agent.
func speaker(role string, s session.Session) string {
	switch role {
	case "user":
		if s.ParentSessionID != nil {
			return "parent"
		}
		return "you"
	case "assistant":
		return agentLabel(Visible(s.Agent))
	}
	return cmp.Or(Visible(role), "unknown")
}
