package render

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMarkdownEmpty(t *testing.T) {
	require.Equal(t, "", string(Markdown("")))
}

func TestMarkdownHeading(t *testing.T) {
	got := string(Markdown("# Hello world"))
	require.Contains(t, got, "<h1")
	require.Contains(t, got, "Hello world")
}

func TestMarkdownFencedCodeBlockKeepsLanguageHint(t *testing.T) {
	in := "```go\nfunc main() {}\n```"
	got := string(Markdown(in))
	require.Contains(t, got, `<code class="language-go">`)
	require.Contains(t, got, "func main()")
}

func TestMarkdownList(t *testing.T) {
	in := "- one\n- two\n- three"
	got := string(Markdown(in))
	require.Contains(t, got, "<ul>")
	require.Contains(t, got, "<li>one</li>")
}

func TestMarkdownLink(t *testing.T) {
	got := string(Markdown("[prosa](https://example.com)"))
	require.Contains(t, got, `<a href="https://example.com"`)
	require.Contains(t, got, ">prosa</a>")
}

func TestMarkdownBoldItalic(t *testing.T) {
	got := string(Markdown("This is **bold** and *italic*."))
	require.Contains(t, got, "<strong>bold</strong>")
	require.Contains(t, got, "<em>italic</em>")
}

func TestMarkdownBlockquote(t *testing.T) {
	got := string(Markdown("> a quote"))
	require.Contains(t, got, "<blockquote>")
}

func TestMarkdownRawHTMLOmitted(t *testing.T) {
	// A literal <script> in assistant output must NOT execute as HTML.
	// Goldmark with WithUnsafe disabled either escapes or omits raw
	// blocks; either is safe. The hard requirement is "no live script
	// tag in the output".
	in := "before <script>alert(1)</script> after"
	got := string(Markdown(in))
	require.NotContains(t, got, "<script>")
	require.NotContains(t, got, "</script>")
}

func TestMarkdownGFMTable(t *testing.T) {
	in := "| a | b |\n| - | - |\n| 1 | 2 |"
	got := string(Markdown(in))
	require.Contains(t, got, "<table>")
	require.Contains(t, got, "<th>a</th>")
	require.Contains(t, got, "<td>1</td>")
}

func TestMarkdownGFMAutolink(t *testing.T) {
	in := "see https://example.com for context"
	got := string(Markdown(in))
	require.Contains(t, got, `href="https://example.com"`)
}

func TestMarkdownHardWraps(t *testing.T) {
	// HardWraps turns chat-style newlines into <br>, matching how
	// model output reads in the bubble.
	in := "line one\nline two"
	got := string(Markdown(in))
	require.True(t, strings.Contains(got, "<br>"),
		"expected <br> from HardWraps in %q", got)
}

func TestPlainTextEscapes(t *testing.T) {
	in := `<b>not bold</b> & "quoted"`
	got := string(PlainText(in))
	require.NotContains(t, got, "<b>")
	require.Contains(t, got, "&lt;b&gt;")
	require.Contains(t, got, "&amp;")
	require.Contains(t, got, "&#34;")
}

func TestPlainTextNewlinesBecomeBr(t *testing.T) {
	got := string(PlainText("a\nb\nc"))
	require.Equal(t, "a<br>\nb<br>\nc", got)
}

func TestPlainTextEmpty(t *testing.T) {
	require.Equal(t, "", string(PlainText("")))
}

func TestMarkdownLoadsNoImages(t *testing.T) {
	for in, want := range map[string]string{
		"![a chart](https://example.com/a.png)":                 `<a href="https://example.com/a.png" rel="noreferrer">a chart</a>`,
		"![](https://example.com/a.png)":                        `<a href="https://example.com/a.png" rel="noreferrer">https://example.com/a.png</a>`,
		"[![badge](https://example.com/b.svg)](https://x.y)":    `<a href="https://x.y">badge</a>`,
		"[![](https://example.com/b.svg)](https://x.y)":         `<a href="https://x.y">https://x.y</a>`,
		"[![](https://example.com/b.svg)](javascript:alert(1))": `<a href="">image</a>`,
		"![](javascript:alert(1))":                              `<a href="" rel="noreferrer">image</a>`,
		"![x](javascript:alert(1))":                             `<a href="" rel="noreferrer">x</a>`,
	} {
		if got := string(Markdown(in)); !strings.Contains(got, want) || strings.Contains(got, "<img") {
			t.Fatalf("%s became %s", in, got)
		}
	}
}

func TestMarkdownDeepBracketsHaveBoundedCost(t *testing.T) {
	input := strings.Repeat("[", 1<<19) + "x" + strings.Repeat("]", 1<<19)
	require.Contains(t, limitBracketDepth(input), `\[`)
	got := string(Markdown(input))
	require.Equal(t, 1<<19, strings.Count(got, "["))
	require.Equal(t, 1<<19, strings.Count(got, "]"))
}

func TestMarkdownLeavesBracketsInCodeUntouched(t *testing.T) {
	brackets := strings.Repeat("[", 1<<19) + "x" + strings.Repeat("]", 1<<19)
	for name, input := range map[string]string{
		"fenced":   "```text\n" + brackets + "\n```",
		"indented": "    " + brackets + "\n",
		"inline":   "`" + brackets + "`",
	} {
		t.Run(name, func(t *testing.T) {
			require.True(t, limitBracketDepth(input) == input, "code source changed")
			got := string(Markdown(input))
			require.True(t, strings.Contains(got, brackets), "code content changed")
		})
	}
}

func TestMarkdownLeavesBracketsInRawAndTableCodeUntouched(t *testing.T) {
	brackets := strings.Repeat("[", 300) + "x" + strings.Repeat("]", 300)
	for name, input := range map[string]string{
		"html block":  "<!--\n" + brackets + "\n-->\n",
		"html inline": "before <!-- " + brackets + " --> after",
		"table code":  "| value |\n| --- |\n| `" + brackets + "` |\n",
	} {
		t.Run(name, func(t *testing.T) {
			require.True(t, limitBracketDepth(input) == input, "source bytes changed")
		})
	}
}

func TestMarkdownLongAnswerKeepsItsTailFormatting(t *testing.T) {
	part := "## Update\n\nA **bold** point, a [link](https://example.com), and a list:\n- one\n- two\n\n"
	input := strings.Repeat(part, 1<<13) + "## The end\n\nThe **last bold point**."
	require.True(t, limitBracketDepth(input) == input, "ordinary Markdown source changed")
	got := string(Markdown(input))
	require.Contains(t, got, "The end</h2>")
	require.Contains(t, got, "<strong>last bold point</strong>")
	require.Equal(t, 1<<13, strings.Count(got, `href="https://example.com"`))
}

func TestMarkdownDeepBracketsDoNotAffectNextParagraph(t *testing.T) {
	input := strings.Repeat("[", 300) + "\n\n## The end\n\nA **bold** [link](https://example.com)."
	got := string(Markdown(input))
	require.Contains(t, got, "The end</h2>")
	require.Contains(t, got, "<strong>bold</strong>")
	require.Contains(t, got, `<a href="https://example.com"`)
}
