package i18n

import (
	"strconv"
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
		"pt ;q=0.9, es;q=0.5":           "pt-BR",
		"en ; Q=0.4,\tes\t;\tQ = 0.7":   "es-ES",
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

	// The words follow the number that is shown.
	require.Equal(t, "1\u00a0mi de tokens", l.N(l.CompactNum(999_990), msg))
	for n, want := range map[int64]string{1_010_000: "1 milhão", 1_940_000: "1,9 milhão", 1_990_000: "2 milhões"} {
		require.Equal(t, want, ptBR.InWords(n).Text)
	}
	for n, want := range map[int64]string{1_010_000: "1 millón", 1_100_000: "1,1 millones", 1_990_000: "2 millones"} {
		require.Equal(t, want, esES.InWords(n).Text)
	}
}

func TestLengthsAndAges(t *testing.T) {
	require.Equal(t, "—", English.Duration(0))
	require.Equal(t, "4m 5s", English.Duration(4*time.Minute+5*time.Second))
	require.Equal(t, "1h 30min", ptBR.Duration(90*time.Minute))
	require.Equal(t, "2d 3h", esES.Duration(51*time.Hour))
	require.Equal(t, "<1min", esES.Length(time.Second))
	require.Equal(t, "1.240h", ptBR.Hours(1240))
	require.Equal(t, "9h 30m", English.Hours(9.5))
	require.Equal(t, "há 1\u00a0dia", ptBR.Ago(30*time.Hour))
	require.Equal(t, "hace 3\u00a0meses", esES.Ago(100*24*time.Hour))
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

func TestDurationsHaveTwoParts(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want string
	}{
		{0, "—"},
		{-1 * time.Second, "—"},
		{30 * time.Second, "30s"},
		{59 * time.Second, "59s"},
		{2 * time.Minute, "2m"},
		{2*time.Minute + 14*time.Second, "2m 14s"},
		{5 * time.Minute, "5m"},
		{18 * time.Minute, "18m"},
		{1 * time.Hour, "1h"},
		{1*time.Hour + 30*time.Minute, "1h 30m"},
		{23*time.Hour + 59*time.Minute, "23h 59m"},
		{24 * time.Hour, "1d"},
		{4*24*time.Hour + 6*time.Hour, "4d 6h"},
	}
	for _, c := range cases {
		require.Equal(t, c.want, English.Duration(c.in), c.in.String())
	}
}

func TestCompactKeepsOneDecimal(t *testing.T) {
	tests := []struct {
		n    int64
		want string
	}{
		{0, "0"},
		{850, "850"},
		{999, "999"},
		{1000, "1K"},
		{1200, "1.2K"},
		{2000, "2K"},
		{999_499, "999.5K"},
		{999_990, "1M"},
		{1_000_000, "1M"},
		{1_234_567, "1.2M"},
		{2_363_628_148, "2.4B"},
		{-1500, "-1.5K"},
	}
	for _, tc := range tests {
		t.Run(strconv.FormatInt(tc.n, 10), func(t *testing.T) {
			require.Equal(t, tc.want, English.Compact(tc.n))
		})
	}
}

func TestFileSize(t *testing.T) {
	t.Parallel()
	for n, want := range map[int64]string{0: "0 B", 1023: "1,023 B", 1536: "1.5 KB", 65536: "64 KB", 105 << 20: "105 MB"} {
		require.Equal(t, want, English.Size(n))
	}
}
