package render

import (
	"fmt"
	"io"
	"strings"

	"github.com/c3-oss/prosa/pkg/session"
)

type SessionDetail struct {
	Session session.Session
	Tools   []session.ToolUsage
	Turns   []session.Turn
	Around  int64
	Width   int
	// MaxOutputLines caps the number of lines printed per turn. 0 means
	// no cap; negative values use the legacy single-line collapse.
	MaxOutputLines int
	// DeviceLabels maps device_id → friendly_name for the header line.
	DeviceLabels map[string]string
}

func ShowSession(w io.Writer, d SessionDetail) error {
	if d.Width <= 0 {
		d.Width = 80
	}
	s := visibleSession(d.Session)

	fmt.Fprintln(w, StyleHeader.Render("session"))
	fmt.Fprintf(
		w, "%s %s · %s · %s\n",
		StyleRail.Render("│"),
		StyleProject.Render(projectLabel(s)),
		StyleAgent.Render(agentLabel(s.Agent)),
		StyleDevice.Render(DeviceLabel(d.DeviceLabels, s.DeviceID)),
	)

	type field struct{ label, value string }
	fields := []field{
		{"id", StyleAccent.Render(s.ID)},
		{"started", s.StartedAt.Local().Format("2006-01-02 15:04")},
		{"duration", humanDuration(s.LastActivityAt.Sub(s.StartedAt))},
	}
	if len(s.Branches) > 0 {
		fields = append(fields, field{"branches", Visible(strings.Join(s.Branches, ", "))})
	}
	if len(s.PullRequests) > 0 {
		fields = append(fields, field{"PRs", Visible(strings.Join(s.PullRequests, ", "))})
	}
	if s.Model != nil && *s.Model != "" {
		fields = append(fields, field{"model", *s.Model})
	}
	if u := s.Usage; u != nil && u.TotalTokens > 0 {
		fields = append(fields, field{"tokens", fmt.Sprintf(
			"%s · input %s · output %s",
			formatInt(u.TotalTokens), formatInt(u.InputTokens), formatInt(u.OutputTokens),
		)})
	}
	if tools := topTools(d.Tools, 5); tools != "" {
		fields = append(fields, field{"tools", tools})
	}
	rawValue := s.RawPath
	if s.PrunedAt != nil {
		rawValue += "  " + StyleMuted.Render("(pruned · raw on server)")
	}
	fields = append(fields, field{"raw", rawValue})

	for i, field := range fields {
		branch := "├"
		if i+1 == len(fields) {
			branch = "└"
		}
		fmt.Fprintf(
			w, "%s   %s %s %s\n",
			StyleRail.Render("│"),
			StyleRail.Render(branch),
			StyleMuted.Render(padRight(field.label, 9)),
			field.value,
		)
	}

	fmt.Fprintln(w)
	title := "turns"
	if d.Around > 0 {
		title = fmt.Sprintf("turns around %d", d.Around)
	}
	fmt.Fprintln(w, StyleHeader.Render(title))
	if len(d.Turns) == 0 {
		fmt.Fprintf(w, "%s %s\n", StyleRail.Render("│"), StyleMuted.Render("no projected turns; use `prosa show --raw <id>` for preserved source"))
		return nil
	}

	contentWidth := d.Width - 16
	if contentWidth < 24 {
		contentWidth = 24
	}
	for i, turn := range d.Turns {
		label := turnLabel(turn)
		branch := StyleRail.Render("├")
		if d.Around > 0 && turn.ID == d.Around {
			branch = StyleAccent.Render("→")
		} else if i+1 == len(d.Turns) {
			branch = StyleRail.Render("└")
		}
		railHead := fmt.Sprintf(
			"%s %s %s ",
			StyleRail.Render("│"),
			branch,
			StyleAgent.Render(padTrunc(label, 11)),
		)
		railCont := fmt.Sprintf(
			"%s   %s ",
			StyleRail.Render("│"),
			padTrunc("", 11),
		)

		lines := turnPreviewLines(Visible(turn.Content), d.MaxOutputLines)
		for j, ln := range lines {
			head := railHead
			if j > 0 {
				head = railCont
			}
			fmt.Fprintf(w, "%s%s\n", head, truncateWidth(ln, contentWidth))
		}
	}
	return nil
}

// ShowTurnsPlain prints the requested window without width truncation or color.
func ShowTurnsPlain(w io.Writer, turns []session.Turn, around int64) error {
	for _, t := range turns {
		mark := " "
		if t.ID == around {
			mark = ">"
		}
		if _, err := fmt.Fprintf(w, "%s %d\t%s\t%s\n", mark, t.ID, turnLabel(t), Visible(t.Content)); err != nil {
			return err
		}
	}
	return nil
}

// turnLabel renders the per-row identifier. Tool projections show as
// "tool:<name>" so the reader instantly sees which command produced
// the evidence; everything else stays on the bare role.
func turnLabel(t session.Turn) string {
	if t.Kind == session.KindToolResult && t.ToolName != "" {
		return "tool:" + Visible(t.ToolName)
	}
	return Visible(t.Role)
}

// turnPreviewLines returns lines for display. max==0 means no cap; max>0 caps
// and appends "…"; max<0 collapses to a single line (legacy callers).
func turnPreviewLines(content string, max int) []string {
	if max < 0 {
		return []string{normalizeDisplayText(content)}
	}
	raw := strings.Split(content, "\n")
	if max == 0 {
		return raw
	}
	if len(raw) <= max {
		return raw
	}
	out := make([]string, 0, max+1)
	out = append(out, raw[:max]...)
	out = append(out, "…")
	return out
}
