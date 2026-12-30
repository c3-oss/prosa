package render

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/sessiontext"
	"github.com/c3-oss/prosa/pkg/session"
)

// ShowText writes a session as plain text for agents and scripts: facts as `key: value`,
// then every turn below a line `[number] role`. It wraps and hides nothing, and says so
// where MaxOutputLines cut a turn.
func ShowText(w io.Writer, d SessionDetail) error {
	s := visibleSession(d.Session)
	fact := func(key, value string) {
		if value != "" {
			fmt.Fprintf(w, "%s: %s\n", key, value)
		}
	}
	fact("id", s.ID)
	fact("agent", s.Agent)
	fact("project", projectLabel(s))
	fact("path", stringPtrValue(s.ProjectPath))
	fact("branches", Visible(strings.Join(s.Branches, ", ")))
	fact("pull_requests", Visible(strings.Join(s.PullRequests, ", ")))
	fact("device", DeviceLabel(d.DeviceLabels, s.DeviceID))
	fact("started", s.StartedAt.UTC().Format(time.RFC3339))
	fact("ended", s.LastActivityAt.UTC().Format(time.RFC3339))
	fact("model", stringPtrValue(s.Model))
	if u := s.Usage; u != nil && u.TotalTokens > 0 {
		fact("tokens", fmt.Sprintf("%d (input %d, output %d)", u.TotalTokens, u.InputTokens, u.OutputTokens))
	}
	var tools []string
	for _, tool := range d.Tools {
		tools = append(tools, fmt.Sprintf("%s %d", Visible(tool.Name), tool.Count))
	}
	fact("tools", strings.Join(tools, ", "))
	fact("parent", Visible(stringPtrValue(s.ParentSessionID)))
	if profile := session.ProfileOrDefault(s.Profile); profile != session.DefaultProfile {
		fact("profile", Visible(profile))
	}
	turns := fmt.Sprint(max(d.TurnCount, len(d.Turns)))
	if part := d.part(); part != "" {
		turns += " (here " + part + ")"
	}
	fact("turns", turns)

	for i, turn := range d.Turns {
		head := []string{fmt.Sprintf("[%d]", max(d.FirstTurn, 1)+i), cmp.Or(Visible(turn.Role), "unknown")}
		if turn.Kind != "" && turn.Kind != session.KindMessage && turn.Kind != session.KindToolResult {
			head = append(head, Visible(turn.Kind))
		}
		if turn.ToolName != "" {
			head = append(head, Visible(turn.ToolName))
		}
		if !turn.Timestamp.IsZero() {
			head = append(head, turn.Timestamp.UTC().Format(time.RFC3339))
		}
		if d.Around > 0 && turn.ID == d.Around {
			head = append(head, "[match]")
		}
		fmt.Fprintf(w, "\n%s\n", strings.Join(head, " "))
		text := turn.Content
		if turn.Role == "user" && (turn.Kind == "" || turn.Kind == session.KindMessage) {
			text = userText(text)
		}
		text = strings.TrimSpace(Visible(text))
		if text == "" {
			continue
		}
		lines := strings.Split(text, "\n")
		if hidden := len(lines) - d.MaxOutputLines; d.MaxOutputLines > 0 && hidden > 0 {
			lines = append(lines[:d.MaxOutputLines], "… "+plural(hidden, "more line"))
		}
		fmt.Fprintln(w, strings.Join(lines, "\n"))
	}
	return nil
}

// part names the turns that are here, when they are not all.
func (d SessionDetail) part() string {
	switch n := len(d.Turns); {
	case n == 0 || n >= d.TurnCount:
		return ""
	case n == 1:
		return fmt.Sprint(d.FirstTurn)
	default:
		return fmt.Sprintf("%d-%d", d.FirstTurn, d.FirstTurn+n-1)
	}
}

// userText puts the words of the person first. What programs added follows below its name,
// because a search finds that too.
func userText(content string) string {
	if n, ok := sessiontext.ParseNotice(content); ok {
		return "(" + noticeName(n) + ")\n" + n.Text
	}
	m := sessiontext.ParseUserMessage(content)
	var parts []string
	if m.Command != "" {
		parts = append(parts, strings.TrimSpace("/"+strings.TrimPrefix(m.Command, "/")+" "+m.CommandArgs))
	}
	parts = append(parts, m.Body)
	block := func(name, text string) {
		if strings.TrimSpace(text) != "" {
			parts = append(parts, "("+name+")\n"+strings.TrimSpace(text))
		}
	}
	block("output", m.LocalCommandStdout)
	block("error output", m.LocalCommandStderr)
	for _, reminder := range m.Reminders {
		block("reminder", reminder)
	}
	block("environment", m.EnvContext)
	block("instructions", m.Instructions)
	block("collaboration mode", m.CollaborationMode)
	block("permissions", m.PermissionsInstructions)
	block("goal budget", m.GoalBudget)
	block("goal instructions", m.GoalScaffold)
	block("caveat", m.LocalCommandCaveat)
	parts = slices.DeleteFunc(parts, func(part string) bool { return strings.TrimSpace(part) == "" })
	return strings.Join(parts, "\n")
}
