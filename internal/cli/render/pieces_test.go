package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/pkg/session"
)

func TestWrapText(t *testing.T) {
	for name, tc := range map[string]struct {
		in    string
		width int
		want  []string
	}{
		"at spaces":        {"one two three", 8, []string{"one two", "three"}},
		"exact fit":        {"one two", 7, []string{"one two"}},
		"line breaks stay": {"one\n\ntwo", 20, []string{"one", "", "two"}},
		"indentation":      {"  one two", 6, []string{"  one", "two"}},
		"a long word":      {"see abcdefghij", 5, []string{"see", "abcde", "fghij"}},
		"wide characters":  {"日本語の幅", 5, []string{"日本", "語の", "幅"}},
		"nothing":          {"", 5, []string{""}},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, WrapText(tc.in, lipgloss.NewStyle(), tc.width))
		})
	}
}

func TestWrapKeepsAWordOfTwoStylesTogether(t *testing.T) {
	lines := wrapPieces([]piece{{"a ", lipgloss.NewStyle()}, {"bold", StyleHeader}, {", then", lipgloss.NewStyle()}}, 6)
	require.Equal(t, []string{"a", "bold,", "then"}, renderLines(lines))
}

func TestMarkdownLines(t *testing.T) {
	for name, tc := range map[string]struct {
		in   string
		want string
	}{
		"inline":        {"The **whole** `table`, _twice_ \\* &amp; ~~once~~", "The whole table, twice * & once"},
		"line breaks":   {"one\ntwo\n\nthree", "one\ntwo\n\nthree"},
		"list":          {"- one\n- two\n  - deep", "• one\n• two\n  • deep"},
		"numbers":       {"9. nine\n10. ten", " 9. nine\n10. ten"},
		"loose list":    {"- one\n\n- two", "• one\n\n• two"},
		"wrapped item":  {"- a sentence that is longer than the whole line", "• a sentence that is longer than\n  the whole line"},
		"code":          {"```go\nif x {\n\ty()\n}\n```", "│ if x {\n│     y()\n│ }"},
		"quote":         {"> said", "│ said"},
		"heading":       {"## Plan\ntext", "Plan\n\ntext"},
		"link":          {"[docs](https://example.com) <https://a.b>", "docs (https://example.com)\nhttps://a.b"},
		"tasks":         {"- [x] done\n- [ ] open", "• [x] done\n• [ ] open"},
		"table":         {"| a | n |\n|---|--:|\n| long | 1 |", "a     n\n────  ─\nlong  1"},
		"html":          {"<b>bold</b>", "<b>bold</b>"},
		"no steering":   {"&#27;[2J and \x1b[2J", "␛[2J and ␛[2J"},
		"an empty line": {"", ""},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, strings.Join(markdownLines(tc.in, 34), "\n"))
		})
	}
}

func TestMarkdownTableFitsItsWidth(t *testing.T) {
	cell := strings.Repeat("words that wrap ", 6)
	for _, line := range markdownLines("| a | b |\n|---|---|\n| "+cell+" | "+cell+" |", 40) {
		require.LessOrEqual(t, lipgloss.Width(line), 40)
	}
}

func TestStylesEndWithTheirLine(t *testing.T) {
	before := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(before) })

	for _, line := range markdownLines("**bold words that go over more than one line of text**", 20) {
		require.True(t, strings.HasPrefix(line, "\x1b[1m"))
		require.True(t, strings.HasSuffix(line, "\x1b[0m"))
	}
}

func TestCompactNumbers(t *testing.T) {
	for n, want := range map[int64]string{
		0: "0", 999: "999", 1000: "1K", 5432: "5.4K", 99_950: "100K", 412_345: "412K", 999_600: "1M", 1_234_567: "1.2M", 2_500_000_000: "2.5B",
	} {
		require.Equal(t, want, compactInt(n))
	}
}

func TestWrapTextEndsWhenACharacterIsWiderThanTheLine(t *testing.T) {
	require.Equal(t, []string{"漢", "字", "a"}, WrapText("漢字a", lipgloss.NewStyle(), 1))
	require.Equal(t, []string{"漢", "字"}, WrapText("漢字", lipgloss.NewStyle(), 2))
}

func TestDeepNestingStaysInTheTerminal(t *testing.T) {
	list := ""
	for i := range 40 {
		list += strings.Repeat("  ", i) + "- 漢 item\n"
	}
	for _, content := range []string{strings.Repeat(">", 60) + " 漢", list, strings.Repeat("> - ", 30) + "漢"} {
		require.Contains(t, showTurns(t, SessionDetail{Width: 40}, session.Turn{Role: "assistant", Content: content}), "漢")
	}
}
