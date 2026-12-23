package i18n

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestMatchPicksTheNearestLanguage(t *testing.T) {
	for header, want := range map[string]string{
		"":                              "en-US",
		"pt-BR,pt;q=0.9,en;q=0.8":       "pt-BR",
		"pt-PT":                         "pt-BR",
		"es-MX,es;q=0.9,en-US;q=0.8":    "es-ES",
		"fr-FR, fr;q=0.9, es;q=0.5":     "es-ES",
		"en;q=0.4, pt;q=0.7":            "pt-BR",
		"de, ja":                        "en-US",
		"es;q=0, en":                    "en-US",
		"en-XA":                         "en-US",
		"pt;q=x":                        "en-US",
		" PT-br ":                       "pt-BR",
		"en-GB,en;q=0.9,pt-BR;q=0.8, *": "en-US",
	} {
		require.Equal(t, want, Match(header).Tag, header)
	}
}

func TestMessagesTakeValuesByName(t *testing.T) {
	require.Equal(t, "Page 2 of 1,234", English.T("Page {page} of {pages}", "pages", 1234, "page", 2))
	require.Equal(t, "Most", English.T("Most // subagents in one session"))
	require.Equal(t, "1 session", English.N(1, "{n} session|{n} sessions"))
	require.Equal(t, "2,000 sessions in x", English.N(int64(2000), "{n} session in {place}|{n} sessions in {place}", "place", "x"))
	require.Equal(t, "{gone}", English.T("{gone}"))
}

func TestMarkupComesFromTheMessageAlone(t *testing.T) {
	got := English.Rich("*{name}* ran `{name}`. [See {name}]({url}) & more", "name", "<b>*x*</b>", "url", `/a?b="1"`)
	require.Equal(t, "<b>&lt;b&gt;*x*&lt;/b&gt;</b> ran <code>&lt;b&gt;*x*&lt;/b&gt;</code>. "+
		`<a href="/a?b=&#34;1&#34;">See &lt;b&gt;*x*&lt;/b&gt;</a> &amp; more`, string(got))
	require.Contains(t, string(English.Rich("[a]({u})", "u", "javascript:alert(1)")), `href="#"`)
}

func TestLargeNumbersAskForTheirOwnForm(t *testing.T) {
	l := *ptBR
	l.Words = map[string]string{"{n} token|{n} tokens": "{n} token|{n} tokens|{n} de tokens"}
	msg := "{n} token|{n} tokens"
	require.Equal(t, "0 tokens", l.N(0, msg))
	require.Equal(t, "1 token", l.N(1, msg))
	require.Equal(t, "1,2\u00a0mil tokens", l.N(l.CompactNum(1200), msg))
	require.Equal(t, "3,4\u00a0mi de tokens", l.N(l.CompactNum(3_400_000), msg))
	require.Equal(t, "3.400.000 tokens", l.N(3_400_000, msg))
}

func TestLengthsAndAges(t *testing.T) {
	require.Equal(t, "—", English.Duration(0))
	require.Equal(t, "4m 5s", English.Duration(4*time.Minute+5*time.Second))
	require.Equal(t, "1h 30min", ptBR.Duration(90*time.Minute))
	require.Equal(t, "2d 3h", esES.Duration(51*time.Hour))
	require.Equal(t, "<1min", esES.Length(time.Second))
	require.Equal(t, "1.240h", ptBR.Hours(1240))
	require.Equal(t, "9h 30m", English.Hours(9.5))
	require.Equal(t, "há 1 dia", ptBR.Ago(30*time.Hour))
	require.Equal(t, "hace 3 meses", esES.Ago(100*24*time.Hour))
	require.Equal(t, "<0,1\u00a0%", esES.Share(1, 1e6))
	require.Equal(t, "+12%", English.Change(12))
}

func TestHoursOfTheDay(t *testing.T) {
	require.Equal(t, "12 AM", English.HourOf(24))
	require.Equal(t, "15h", ptBR.HourOf(15))
	require.Equal(t, "9\u00a0h", esES.HourOf(9))
	require.Equal(t, "12:00 PM", English.ClockOf(12))
	require.Equal(t, time.Monday, esES.Week()[0])
	require.Equal(t, 0, esES.Into(time.Monday))
	require.Equal(t, 6, ptBR.Into(time.Saturday))
}

func TestSpanishJoinsBeforeAnI(t *testing.T) {
	require.Equal(t, "a, b e insights", esES.List([]string{"a", "b", "insights"}))
	require.Equal(t, "agua y hielo", esES.List([]string{"agua", "hielo"}))
}

func TestPseudoKeepsWhatIsNotText(t *testing.T) {
	require.Equal(t, `⟦<a href="/x">Šéé 3</a> (3 möŕé) <code>prosa login</code> one two three four⟧`,
		string(Pseudo.Rich("[See {n}]({url}) ({n} more) `prosa login`", "n", 3, "url", "/x")))
}
