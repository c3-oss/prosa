package render

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/i18n"
)

func TestAnswerReadsJSON(t *testing.T) {
	t.Parallel()
	body, source := Answer(i18n.English, `{"verdict":"request_changes","riskLevel":"low","summary":"The `+"`retry`"+` loop stops early.\n\nOne line fixes it.",
		"findings":[{"id":"R1","severity":"major","file":"retry.go","line":113,"problem":"The last attempt is never stored, so the person never hears of it again."},{"id":"R2","severity":"minor"}],"checked":["build","tests"],"notes":"","steps":["Stop the queue, then wait","Start it"],"blocking":true,"open":[]}`)
	got := string(body)
	require.Contains(t, got, `<span class="tag is-bad" title="Verdict">request changes</span>`)
	require.Contains(t, got, `<div><dt>Risk level</dt><dd>low</dd></div>`)
	require.Contains(t, got, `<h4>Summary</h4><p>The <code>retry</code> loop stops early.</p>`)
	require.Contains(t, got, `<li><p class="answer-head"><span class="tag is-bad" title="Severity">major</span> <b>R1</b> <code>retry.go:113</code></p>`)
	require.Contains(t, got, `<span class="tag" title="Severity">minor</span> <b>R2</b> </p></li>`)
	require.Contains(t, got, `<div><dt>Checked</dt><dd>build, tests</dd></div>`)
	require.Contains(t, got, `<h4>Steps</h4><ul><li>Stop the queue, then wait</li><li>Start it</li></ul>`)
	require.Contains(t, got, `<div><dt>Blocking</dt><dd>yes</dd></div><div><dt>Open</dt><dd>none</dd></div>`)
	require.NotContains(t, got, "Notes")
	require.Less(t, strings.Index(got, "Risk level"), strings.Index(got, "Summary"))
	require.True(t, strings.HasPrefix(source, "{\n  \"verdict\": \"request_changes\","), source)
}

func TestAnswerReadsAFencedDocumentAndAList(t *testing.T) {
	t.Parallel()
	body, source := Answer(i18n.English, "```json\n[{\"name\":\"a\"},{\"name\":\"b\"}]\n```")
	require.Contains(t, string(body), `<ol class="answer-cards" data-more="20"><li><p class="answer-head"><b>a</b> </p></li>`)
	require.NotEmpty(t, source)
	for _, s := range []string{"```\n{\"ok\":true}\n```", "```json\r\n  {\"ok\":true}\r\n```", strings.Repeat(`{"x":`, 31) + `{"ok":true}` + strings.Repeat("}", 31)} {
		_, source = Answer(i18n.English, s)
		require.NotEmpty(t, source, s)
	}
}

func TestAnswerLeavesOutWhatIsEmpty(t *testing.T) {
	t.Parallel()
	body, source := Answer(i18n.English, `{"status":null,"file":"x.go","line":null,"title":" ","values":[null,"","foo"]}`)
	require.Equal(t, `<div class="answer"><p class="answer-head"><code>x.go</code></p><dl class="answer-facts"><div><dt>Values</dt><dd>foo</dd></div></dl></div>`, string(body))
	require.Contains(t, source, `"status": null`)
	body, _ = Answer(i18n.English, `{"text":"hello","line":3}`)
	require.Less(t, strings.Index(string(body), "Text"), strings.Index(string(body), "Line"), "without a file, a line stays in its place")
}

func TestAnswerLeavesTheRestAsMarkdown(t *testing.T) {
	t.Parallel()
	for _, s := range []string{
		"All **done**.", "{}", "[]", "[1]", `["a"]`, `{"cut":"in the mid`, `{"a":1} and more`, "Here:\n```json\n{\"a\":1}\n```", "",
		`{"note":null}`, `{"deep":` + strings.Repeat("[", 1000) + "1" + strings.Repeat("]", 1000) + "}",
		strings.Repeat(`{"x":`, 32) + "{}" + strings.Repeat("}", 32),
		`{"many":[` + strings.Repeat("1,", answerValues) + `1]}`,
	} {
		body, source := Answer(i18n.English, s)
		require.Equal(t, Markdown(s), body)
		require.Empty(t, source)
	}
}

func TestAnswerNeverWritesMarkup(t *testing.T) {
	t.Parallel()
	const evil = `<img src=x onerror=alert(1)>`
	body, _ := Answer(i18n.English, `{"status":"`+evil+`","title":"`+evil+`","file":"`+evil+`","`+evil+`":"`+evil+`","text":"`+strings.Repeat("x ", 60)+evil+`","list":["`+evil+`"],
		"link":"[a](javascript:alert(1))","deep":{"a":{"b":{"c":{"d":{"e":"`+evil+`"}}}}}}`)
	require.NotContains(t, string(body), "<img")
	require.NotContains(t, string(body), "javascript:")
	require.Contains(t, string(body), "<pre><code>", "what lies deep stays JSON")
}

func TestLabel(t *testing.T) {
	t.Parallel()
	for key, want := range map[string]string{
		"risk_level": "Risk level", "riskLevel": "Risk level", "prURL": "Pr URL", "retry.go": "retry.go", "Two words": "Two words", "URL": "URL",
	} {
		require.Equal(t, want, label(key))
	}
}
