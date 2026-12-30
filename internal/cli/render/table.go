package render

import (
	"fmt"
	"io"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// TableColumn describes one column of a dense CLI table. Right-aligned
// columns hold numbers so magnitudes line up for rapid comparison.
type TableColumn struct {
	Header string
	Right  bool

	shrink bool // may be cut when the table is wider than the terminal
}

// TableCell is one rendered value. Style applies after alignment so
// padding is computed on the visible text, not on escape sequences.
type TableCell struct {
	Text  string
	Style lipgloss.Style
}

// Cell wraps plain text in an unstyled TableCell.
func Cell(s string) TableCell { return TableCell{Text: s} }

// Table writes a fixed-width table: quiet headers over a line and
// display-width-aligned columns in interactive mode, tab-separated rows
// otherwise so shell pipelines keep a stable machine-friendly shape.
func Table(w io.Writer, cols []TableColumn, rows [][]TableCell, interactive bool) error {
	for _, row := range rows {
		for i := range row {
			row[i].Text = Visible(row[i].Text)
		}
	}
	if !interactive {
		headers := make([]string, len(cols))
		for i, c := range cols {
			headers[i] = c.Header
		}
		fmt.Fprintln(w, strings.Join(headers, "\t"))
		for _, row := range rows {
			cells := make([]string, len(row))
			for i, c := range row {
				cells[i] = c.Text
			}
			fmt.Fprintln(w, strings.Join(cells, "\t"))
		}
		return nil
	}

	tableTTY(w, cols, rows, tableLayout{})
	return nil
}

// tableLayout is what a report adds to a table.
type tableLayout struct {
	width int       // of the terminal; 0 lets the table be as wide as its cells
	bars  []float64 // one value per row, drawn after column bar
	bar   int
	hues  []lipgloss.Style // of the bars, one per row
	total bool             // the last row sums up the others
}

const (
	barMinWidth = 8
	barMaxWidth = 64
)

func tableTTY(w io.Writer, cols []TableColumn, rows [][]TableCell, l tableLayout) {
	widths := make([]int, len(cols))
	headers := make([]string, len(cols))
	for i, c := range cols {
		headers[i] = strings.ToLower(strings.ReplaceAll(c.Header, "_", " "))
		widths[i] = lipgloss.Width(headers[i])
	}
	for _, row := range rows {
		for i, c := range row {
			if i < len(widths) {
				widths[i] = max(widths[i], lipgloss.Width(c.Text))
			}
		}
	}
	used := 2 * (len(cols) - 1)
	for _, n := range widths {
		used += n
	}
	if l.width > 0 {
		for i, c := range cols {
			if over := used - l.width; over > 0 && c.shrink {
				cut := min(over, max(widths[i]-12, 0))
				widths[i] -= cut
				used -= cut
			}
		}
	}
	barWidth := 0
	if room := l.width - used - 2; l.bars != nil && room >= barMinWidth {
		barWidth = min(room, barMaxWidth)
		used += barWidth + 2
	}

	line := func(cells []TableCell, bar string) {
		for i, c := range cells {
			if i > 0 {
				fmt.Fprint(w, "  ")
			}
			text := c.Text
			if lipgloss.Width(text) > widths[i] {
				text = truncateWidth(text, widths[i])
			}
			last := i == len(cells)-1 && (barWidth == 0 || i != l.bar)
			fmt.Fprint(w, c.Style.Render(tableAlign(text, widths[i], cols[i].Right, last)))
			if barWidth > 0 && i == l.bar {
				fmt.Fprint(w, "  "+bar)
				if i < len(cells)-1 {
					fmt.Fprint(w, strings.Repeat(" ", barWidth-lipgloss.Width(bar)))
				}
			}
		}
		fmt.Fprintln(w)
	}
	rule := StyleRail.Render(strings.Repeat("─", used))

	head := make([]TableCell, len(cols))
	for i := range cols {
		head[i] = TableCell{Text: headers[i], Style: StyleMuted}
	}
	line(head, "")
	fmt.Fprintln(w, rule)
	most := 0.0
	for _, v := range l.bars {
		most = max(most, v)
	}
	for i, row := range rows {
		if l.total && i == len(rows)-1 {
			fmt.Fprintln(w, rule)
		}
		bar := ""
		if i < len(l.bars) {
			hue := StyleAccent
			if i < len(l.hues) {
				hue = l.hues[i]
			}
			bar = barOf(l.bars[i], most, barWidth, hue)
		}
		line(row[:min(len(row), len(cols))], bar)
	}
}

// barOf draws a line as long as value is next to the largest one, down to half a column.
func barOf(value, most float64, width int, style lipgloss.Style) string {
	if value <= 0 || most <= 0 || width <= 0 {
		return ""
	}
	halves := max(int(value/most*float64(2*width)+0.5), 1)
	return style.Render(strings.Repeat("━", halves/2) + strings.Repeat("╸", halves%2))
}

// tableAlign pads a cell to its column width. The last column skips
// left-aligned padding so rows carry no trailing whitespace.
func tableAlign(s string, n int, right, last bool) string {
	if right {
		return padLeft(s, n)
	}
	if last {
		return s
	}
	return padRight(s, n)
}

func padLeft(s string, n int) string {
	if lipgloss.Width(s) >= n {
		return s
	}
	return strings.Repeat(" ", n-lipgloss.Width(s)) + s
}
