package render

import (
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/charmbracelet/lipgloss"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

var markdownParser = sync.OnceValue(func() parser.Parser {
	return goldmark.New(goldmark.WithExtensions(extension.GFM)).Parser()
})

// markdownLines lays the Markdown of an answer out in width columns.
func markdownLines(s string, width int) []string {
	src := []byte(s)
	m := markdownView{src: src}
	return m.blocks(markdownParser().Parse(text.NewReader(src)), max(width, 12), lipgloss.NewStyle())
}

type markdownView struct{ src []byte }

// blocks lays out the children of n, with a blank line between them unless n is an item
// of a tight list.
func (m markdownView) blocks(n ast.Node, width int, style lipgloss.Style) []string {
	tight := false
	if list, ok := n.Parent().(*ast.List); ok {
		tight = list.IsTight
	}
	var out []string
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		lines := m.block(c, width, style)
		if len(lines) == 0 {
			continue
		}
		if len(out) > 0 && !tight {
			out = append(out, "")
		}
		out = append(out, lines...)
	}
	return out
}

// minNestedWidth is where quotes and lists inside others stop to take room of their own.
const minNestedWidth = 16

func (m markdownView) block(n ast.Node, width int, style lipgloss.Style) []string {
	switch n := n.(type) {
	case *ast.Heading:
		return m.paragraph(n, width, style.Bold(true))
	case *ast.ThematicBreak:
		return []string{StyleRail.Render(strings.Repeat("─", min(width, 24)))}
	case *ast.FencedCodeBlock, *ast.CodeBlock:
		code := strings.TrimRight(m.source(n), "\n")
		return prefixed(foldLines(code, StyleSoft, width-2, true), StyleRail.Render("│ "))
	case *ast.HTMLBlock:
		raw := m.source(n)
		if n.HasClosure() {
			raw += string(n.ClosureLine.Value(m.src))
		}
		return WrapText(strings.TrimRight(raw, "\n"), StyleMuted, width)
	case *ast.Blockquote:
		if width < minNestedWidth {
			return m.blocks(n, width, style)
		}
		return prefixed(m.blocks(n, width-2, style.Foreground(ColorSoft)), StyleRail.Render("│ "))
	case *ast.List:
		return m.list(n, width, style)
	case *extast.Table:
		return m.table(n, width, style)
	}
	if n.Type() == ast.TypeBlock && n.FirstChild() != nil && n.FirstChild().Type() == ast.TypeBlock {
		return m.blocks(n, width, style)
	}
	return m.paragraph(n, width, style)
}

func (m markdownView) source(n ast.Node) string {
	var b strings.Builder
	for i := range n.Lines().Len() {
		line := n.Lines().At(i)
		b.Write(line.Value(m.src))
	}
	return b.String()
}

func (m markdownView) paragraph(n ast.Node, width int, style lipgloss.Style) []string {
	pieces := m.inline(n, style)
	if len(pieces) == 0 {
		return nil
	}
	return renderLines(wrapPieces(pieces, width))
}

func (m markdownView) list(n *ast.List, width int, style lipgloss.Style) []string {
	if width < minNestedWidth {
		return m.blocks(n, width, style)
	}
	number, column := n.Start, 1
	if n.IsOrdered() {
		column = len(strconv.Itoa(n.Start+n.ChildCount()-1)) + 1
	}
	var out []string
	for item := n.FirstChild(); item != nil; item = item.NextSibling() {
		mark := "•"
		if n.IsOrdered() {
			mark = strconv.Itoa(number) + "."
			number++
		}
		lines := m.blocks(item, width-column-1, style)
		if len(lines) == 0 {
			lines = []string{""}
		}
		if len(out) > 0 && !n.IsTight {
			out = append(out, "")
		}
		for i, line := range lines {
			lead := strings.Repeat(" ", column)
			if i == 0 {
				lead = StyleMuted.Render(padLeft(mark, column))
			}
			out = append(out, strings.TrimRight(lead+" "+line, " "))
		}
	}
	return out
}

// table gives each column what its cells need. When that is too much, the widest columns
// give way and their cells wrap.
func (m markdownView) table(n *extast.Table, width int, style lipgloss.Style) []string {
	var rows [][][]piece
	var widths []int
	for row := n.FirstChild(); row != nil; row = row.NextSibling() {
		st := style
		if row.Kind() == extast.KindTableHeader {
			st = style.Bold(true)
		}
		var cells [][]piece
		for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
			pieces := m.inline(cell, st)
			if len(cells) == len(widths) {
				widths = append(widths, 1)
			}
			widths[len(cells)] = max(widths[len(cells)], piecesWidth(pieces))
			cells = append(cells, pieces)
		}
		rows = append(rows, cells)
	}
	total := 2 * (len(widths) - 1)
	minimum := total
	for _, w := range widths {
		total += w
		minimum += min(w, 4)
	}
	if minimum > width {
		return stackedTable(rows, width)
	}
	for total > width {
		widest := slices.Index(widths, slices.Max(widths))
		widths[widest]--
		total--
	}

	var out []string
	for i, cells := range rows {
		wrapped, height := make([][][]piece, len(cells)), 1
		for c, cell := range cells {
			wrapped[c] = wrapPieces(cell, widths[c])
			height = max(height, len(wrapped[c]))
		}
		for h := range height {
			line := ""
			for c := range cells {
				var part []piece
				if h < len(wrapped[c]) {
					part = wrapped[c][h]
				}
				pad := strings.Repeat(" ", max(widths[c]-piecesWidth(part), 0))
				if c > 0 {
					line += "  "
				}
				if c < len(n.Alignments) && n.Alignments[c] == extast.AlignRight {
					line += pad + renderPieces(part)
				} else {
					line += renderPieces(part) + pad
				}
			}
			out = append(out, strings.TrimRight(line, " "))
		}
		if i == 0 {
			rules := make([]string, len(widths))
			for c, w := range widths {
				rules[c] = StyleRail.Render(strings.Repeat("─", w))
			}
			out = append(out, strings.Join(rules, "  "))
		}
	}
	return out
}

// stackedTable pairs each value with its heading when the columns cannot fit side by side.
func stackedTable(rows [][][]piece, width int) []string {
	var out []string
	for i, row := range rows {
		if i == 0 && len(rows) > 1 {
			continue
		}
		if i > 1 {
			out = append(out, "")
		}
		for c, cell := range row {
			if i > 0 {
				cell = slices.Concat(rows[0][c], []piece{newPiece(": ", StyleMuted)}, cell)
			}
			out = append(out, renderLines(wrapPieces(cell, width))...)
		}
	}
	return out
}

func (m markdownView) inline(parent ast.Node, style lipgloss.Style) []piece {
	var out []piece
	add := func(s string, st lipgloss.Style) {
		if s != "" {
			out = append(out, newPiece(s, st))
		}
	}
	for n := parent.FirstChild(); n != nil; n = n.NextSibling() {
		switch n := n.(type) {
		case *ast.Text:
			value := n.Value(m.src)
			if !n.IsRaw() {
				value = plainText(value)
			}
			add(string(value), style)
			if n.SoftLineBreak() || n.HardLineBreak() {
				add("\n", style)
			}
		case *ast.String:
			add(string(n.Value), style)
		case *ast.CodeSpan:
			var code strings.Builder
			for c := n.FirstChild(); c != nil; c = c.NextSibling() {
				if t, ok := c.(*ast.Text); ok {
					code.Write(t.Value(m.src))
				}
			}
			add(strings.ReplaceAll(code.String(), "\n", " "), style.Foreground(ColorAccent))
		case *ast.Emphasis:
			if n.Level > 1 {
				out = append(out, m.inline(n, style.Bold(true))...)
			} else {
				out = append(out, m.inline(n, style.Italic(true))...)
			}
		case *extast.Strikethrough:
			out = append(out, m.inline(n, style.Strikethrough(true))...)
		case *extast.TaskCheckBox:
			if n.IsChecked {
				add("[x] ", StyleSuccess)
			} else {
				add("[ ] ", StyleMuted)
			}
		case *ast.Link:
			out = append(out, m.link(n, n.Destination, style)...)
		case *ast.Image:
			add("image ", StyleMuted)
			out = append(out, m.link(n, n.Destination, style)...)
		case *ast.AutoLink:
			add(string(n.Label(m.src)), style.Underline(true))
		case *ast.RawHTML:
			for i := range n.Segments.Len() {
				segment := n.Segments.At(i)
				add(string(segment.Value(m.src)), StyleMuted)
			}
		default:
			out = append(out, m.inline(n, style)...)
		}
	}
	return out
}

// link writes the address next to a name that does not already show it.
func (m markdownView) link(n ast.Node, to []byte, style lipgloss.Style) []piece {
	label := m.inline(n, style.Underline(true))
	address := string(plainText(to))
	name := ""
	for _, p := range label {
		name += p.text
	}
	if name == Visible(address) || address == "" {
		return label
	}
	return append(label, newPiece(" ("+address+")", StyleMuted))
}

// plainText resolves the escapes of Markdown.
func plainText(b []byte) []byte {
	return util.ResolveEntityNames(util.ResolveNumericReferences(util.UnescapePunctuations(b)))
}

func prefixed(lines []string, prefix string) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = prefix + line
	}
	return out
}
