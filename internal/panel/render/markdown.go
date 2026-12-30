// Package render turns canonical session content into the HTML the
// sidepanel template ships. Assistant bodies and the reports of subagents
// are markdown on the wire — goldmark renders them safely; user and other
// tool bodies stay escaped plain text with newlines preserved.
package render

import (
	"bytes"
	"cmp"
	"fmt"
	"html"
	"html/template"
	"slices"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	gmhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// md is the package-wide goldmark renderer. Hardwraps so chat-style
// "\n" turns into <br>. Unsafe HTML is intentionally disabled —
// goldmark HTML-escapes any inline markup the model emits. Images are links,
// so that opening a transcript asks nothing of the hosts it names.
var md = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	goldmark.WithRendererOptions(gmhtml.WithHardWraps(), renderer.WithNodeRenderers(util.Prioritized(imageLinks{}, 1))),
)

// Markdown renders s as a Markdown document and returns the HTML
// fragment. On any renderer error the input is escaped and returned
// verbatim so the panel still shows something legible.
func Markdown(s string) template.HTML {
	if s == "" {
		return ""
	}
	// Deeply nested markup can monopolize a request. Keep the entire
	// answer readable without running the Markdown parser on large turns.
	if len(s) > 64<<10 {
		return PlainText(s)
	}
	var buf bytes.Buffer
	if err := md.Convert([]byte(limitBracketDepth(s)), &buf); err != nil {
		return template.HTML(escapePreserveLines(s))
	}
	return template.HTML(buf.String())
}

// Deeply nested link labels can make goldmark spend seconds on one turn.
// Only ordinary inline text may need escaping; code and raw HTML stay intact.
const maxBracketDepth = 256

var inlineTextParser = parser.NewParser(
	parser.WithBlockParsers(parser.DefaultBlockParsers()...),
	parser.WithInlineParsers(util.Prioritized(parser.NewCodeSpanParser(), 100), util.Prioritized(parser.NewRawHTMLParser(), 400)),
)

type inlineRange struct {
	start, stop int
}

func limitBracketDepth(s string) string {
	if !deepBrackets(s) {
		return s
	}
	ranges := inlineTextRanges(s)
	depth, slashes, last, at := 0, 0, 0, 0
	blank := true
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '\n' {
			if blank {
				depth = 0
			}
			blank = true
		} else if ch != ' ' && ch != '\t' && ch != '\r' {
			blank = false
		}
		for at < len(ranges) && i >= ranges[at].stop {
			at++
		}
		if at == len(ranges) || i < ranges[at].start {
			slashes = 0
			continue
		}
		if ch == '\\' {
			slashes++
			continue
		}
		escaped := slashes%2 != 0
		slashes = 0
		if escaped {
			continue
		}
		switch ch {
		case '[':
			if depth == maxBracketDepth {
				out.WriteString(s[last:i])
				out.WriteByte('\\')
				last = i
			} else {
				depth++
			}
		case ']':
			if depth > 0 {
				depth--
			}
		}
	}
	if last == 0 {
		return s
	}
	out.WriteString(s[last:])
	return out.String()
}

func deepBrackets(s string) bool {
	depth, slashes := 0, 0
	blank := true
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '\n' {
			if blank {
				depth = 0
			}
			blank = true
		} else if ch != ' ' && ch != '\t' && ch != '\r' {
			blank = false
		}
		if ch == '\\' {
			slashes++
			continue
		}
		escaped := slashes%2 != 0
		slashes = 0
		if escaped {
			continue
		}
		switch ch {
		case '[':
			depth++
			if depth > maxBracketDepth {
				return true
			}
		case ']':
			if depth > 0 {
				depth--
			}
		}
	}
	return false
}

func inlineTextRanges(s string) []inlineRange {
	root := inlineTextParser.Parse(text.NewReader([]byte(s)))
	var ranges []inlineRange
	_ = ast.Walk(root, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if part, ok := n.(*ast.Text); ok && n.Parent().Kind() != ast.KindCodeSpan {
			ranges = append(ranges, inlineRange{part.Segment.Start, part.Segment.Stop})
		}
		return ast.WalkContinue, nil
	})
	slices.SortFunc(ranges, func(a, b inlineRange) int { return a.start - b.start })
	return ranges
}

type imageLinks struct{}

func (imageLinks) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindImage, func(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		before, after, to := "", "", n.(*ast.Image).Destination
		link := linkAround(n)
		if link != nil {
			to = link.Destination
		}
		if to = util.URLEscape(to, true); gmhtml.IsDangerousURL(to) {
			to = nil
		}
		to = util.EscapeHTML(to)
		if link == nil {
			before, after = fmt.Sprintf(`<a href="%s" rel="noreferrer">`, to), "</a>"
		}
		if !entering {
			_, err := w.WriteString(after)
			return ast.WalkContinue, err
		}
		if !n.HasChildren() {
			before += cmp.Or(string(to), "image")
		}
		_, err := w.WriteString(before)
		return ast.WalkContinue, err
	})
}

// linkAround is the link that an image is part of, which holds no other.
func linkAround(n ast.Node) *ast.Link {
	for up := n.Parent(); up != nil; up = up.Parent() {
		if link, ok := up.(*ast.Link); ok {
			return link
		}
	}
	return nil
}

// PlainText returns s HTML-escaped with newlines preserved as <br>
// so user prompts (which aren't markdown) keep their line breaks
// without enabling the rest of the markdown surface.
func PlainText(s string) template.HTML {
	if s == "" {
		return ""
	}
	return template.HTML(escapePreserveLines(s))
}

func escapePreserveLines(s string) string {
	return strings.ReplaceAll(html.EscapeString(s), "\n", "<br>\n")
}
