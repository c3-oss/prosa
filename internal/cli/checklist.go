package cli

import (
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/c3-oss/prosa/internal/cli/render"
)

// The marks of a checklist, the same in setup, login, schedule and the end of sync.
const (
	markDone   = "✓"
	markNote   = "·"
	markFailed = "✗"
)

const (
	stepLabel  = 12
	stepIndent = 2 + stepLabel
)

type checkStep struct{ mark, label, text string }

func stepLine(mark, label, text string) checkStep { return checkStep{mark, label, text} }

func (s checkStep) String() string {
	return s.render(render.StyleMuted)
}

func (s checkStep) render(label lipgloss.Style) string {
	mark := s.mark
	switch mark {
	case markDone:
		mark = render.StyleSuccess.Render(mark)
	case markNote:
		mark = render.StyleWarning.Render(mark)
	case markFailed:
		mark = render.StyleError.Render(mark)
	}
	pad := strings.Repeat(" ", max(stepLabel-lipgloss.Width(s.label), 1))
	text := strings.Join(wrapWords(s.text, TerminalWidth()-stepIndent), "\n"+strings.Repeat(" ", stepIndent))
	return strings.TrimRight(mark+" "+label.Render(s.label)+pad+text, " ")
}

// wrapWords breaks styled text at spaces. A word longer than width stays whole, because
// it is a path or an address to copy.
func wrapWords(text string, width int) []string {
	var lines []string
	for paragraph := range strings.SplitSeq(text, "\n") {
		line := ""
		for i, word := range strings.Split(paragraph, " ") {
			switch {
			case i == 0:
				line = word
			case lipgloss.Width(line)+1+lipgloss.Width(word) > width:
				lines = append(lines, line)
				line = word
			default:
				line += " " + word
			}
		}
		lines = append(lines, line)
	}
	return lines
}
