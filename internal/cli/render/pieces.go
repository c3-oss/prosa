package render

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
)

// piece is text in one style. Lines are made of pieces, so that wrapping counts columns
// and never cuts an escape sequence.
type piece struct {
	text  string
	style lipgloss.Style
}

const tabStop = "    "

// newPiece makes text from a session safe to print.
func newPiece(text string, style lipgloss.Style) piece {
	return piece{strings.ReplaceAll(Visible(text), "\t", tabStop), style}
}

func renderPieces(line []piece) string {
	var b strings.Builder
	for _, p := range line {
		b.WriteString(p.style.Render(p.text))
	}
	return b.String()
}

func renderLines(lines [][]piece) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = renderPieces(line)
	}
	return out
}

func piecesWidth(line []piece) int {
	n := 0
	for _, p := range line {
		n += lipgloss.Width(p.text)
	}
	return n
}

// wrapPieces breaks a paragraph into lines of at most width columns: at spaces, between
// wide characters, and inside a word only when it is longer than a line. A line break in
// the text stays.
func wrapPieces(pieces []piece, width int) [][]piece {
	width = max(width, 1)
	w := wrapper{width: width}
	for _, p := range pieces {
		start := 0
		cut := func(end int) {
			if end > start {
				w.word = append(w.word, piece{p.text[start:end], p.style})
			}
		}
		for i, r := range p.text {
			size := len(string(r))
			switch {
			case r == '\n':
				cut(i)
				w.endWord()
				w.endLine()
				start = i + size
			case unicode.IsSpace(r):
				cut(i)
				w.endWord()
				w.space = append(w.space, piece{" ", p.style})
				start = i + size
			case r >= 0x1100 && lipgloss.Width(string(r)) == 2:
				cut(i)
				w.endWord()
				w.word = append(w.word, piece{string(r), p.style})
				w.endWord()
				start = i + size
			}
		}
		cut(len(p.text))
	}
	w.endWord()
	if len(w.line) > 0 || len(w.lines) == 0 {
		w.endLine()
	}
	return w.lines
}

type wrapper struct {
	width             int
	lines             [][]piece
	line, space, word []piece
	used              int
}

func (w *wrapper) endLine() {
	w.lines = append(w.lines, w.line)
	w.line, w.space, w.used = nil, nil, 0
}

func (w *wrapper) endWord() {
	if len(w.word) == 0 {
		return
	}
	n := piecesWidth(w.word)
	if w.used > 0 && w.used+len(w.space)+n > w.width {
		w.endLine()
	}
	// Spaces that start a line are indentation, unless the line starts because of a wrap.
	w.add(w.space, len(w.space))
	w.space = nil
	if w.used+n <= w.width {
		w.add(w.word, n)
	} else {
		for _, p := range w.word {
			for p.text != "" {
				head := fitPrefix(p.text, w.width-w.used)
				if head == "" {
					if w.used > 0 {
						w.endLine()
					}
					head = fitPrefix(p.text, w.width)
				}
				if head == "" { // wider than the whole line
					_, n := utf8.DecodeRuneInString(p.text)
					head = p.text[:n]
				}
				w.add([]piece{{head, p.style}}, lipgloss.Width(head))
				p.text = p.text[len(head):]
			}
		}
	}
	w.word = nil
}

func (w *wrapper) add(pieces []piece, n int) {
	for _, p := range pieces {
		if last := len(w.line) - 1; last >= 0 && sameStyle(w.line[last].style, p.style) {
			w.line[last].text += p.text
			continue
		}
		w.line = append(w.line, p)
	}
	w.used += n
}

func sameStyle(a, b lipgloss.Style) bool {
	return a.GetForeground() == b.GetForeground() && a.GetBold() == b.GetBold() && a.GetItalic() == b.GetItalic() &&
		a.GetUnderline() == b.GetUnderline() && a.GetStrikethrough() == b.GetStrikethrough()
}

// fitPrefix is the longest start of s in n columns.
func fitPrefix(s string, n int) string {
	if n <= 0 {
		return ""
	}
	used := 0
	for i, r := range s {
		w := lipgloss.Width(string(r))
		if used+w > n {
			return s[:i]
		}
		used += w
	}
	return s
}

// WrapText breaks text of one style into lines of at most width columns.
func WrapText(text string, style lipgloss.Style, width int) []string {
	return renderLines(wrapPieces([]piece{newPiece(text, style)}, width))
}

// foldLines cuts long lines at width, and breaks them instead when whole is set.
func foldLines(text string, style lipgloss.Style, width int, whole bool) []string {
	var out []string
	for line := range strings.SplitSeq(newPiece(text, style).text, "\n") {
		if !whole {
			out = append(out, style.Render(truncateWidth(line, width)))
			continue
		}
		for {
			head := fitPrefix(line, width)
			out = append(out, style.Render(head))
			if line = line[len(head):]; line == "" || head == "" {
				break
			}
		}
	}
	return out
}
