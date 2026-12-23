// Package render turns canonical session content into the HTML the
// sidepanel template ships. Assistant bodies and the reports of subagents
// are markdown on the wire — goldmark renders them safely; user and other
// tool bodies stay escaped plain text with newlines preserved.
package render

import (
	"bytes"
	"fmt"
	"html"
	"html/template"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	gmhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/util"
)

// md is the package-wide goldmark renderer. Hardwraps so chat-style
// "\n" turns into <br>. Unsafe HTML is intentionally disabled —
// goldmark HTML-escapes any inline markup the model emits.
var md = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	goldmark.WithRendererOptions(gmhtml.WithHardWraps()),
)

// Markdown renders s as a Markdown document and returns the HTML
// fragment. On any renderer error the input is escaped and returned
// verbatim so the panel still shows something legible.
func Markdown(s string) template.HTML { return convert(md, s) }

// report writes images as links, so that opening a transcript asks nothing of
// the hosts a tool result names.
var report = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	goldmark.WithRendererOptions(gmhtml.WithHardWraps(), renderer.WithNodeRenderers(util.Prioritized(imageLinks{}, 1))),
)

// Report renders what a tool returned as Markdown.
func Report(s string) template.HTML { return convert(report, s) }

type imageLinks struct{}

func (imageLinks) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindImage, func(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		for up := n.Parent(); up != nil; up = up.Parent() {
			if up.Kind() == ast.KindLink {
				return ast.WalkContinue, nil // a link holds no other link
			}
		}
		if !entering {
			_, err := w.WriteString("</a>")
			return ast.WalkContinue, err
		}
		to := util.URLEscape(n.(*ast.Image).Destination, true)
		if gmhtml.IsDangerousURL(to) {
			to = nil
		}
		to = util.EscapeHTML(to)
		_, err := fmt.Fprintf(w, `<a href="%s" rel="noreferrer">`, to)
		if err == nil && !n.HasChildren() {
			_, err = w.Write(to)
		}
		return ast.WalkContinue, err
	})
}

func convert(md goldmark.Markdown, s string) template.HTML {
	if s == "" {
		return ""
	}
	var buf bytes.Buffer
	if err := md.Convert([]byte(s), &buf); err != nil {
		return template.HTML(escapePreserveLines(s))
	}
	return template.HTML(buf.String())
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
