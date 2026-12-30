package render

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/store"
)

func TestAnalyticsTTYEmptyState(t *testing.T) {
	var b bytes.Buffer
	err := Analytics(&b, store.AnalyticsResult{Headers: []string{"AGENT", "SESSIONS"}}, true, 80)
	require.NoError(t, err)
	require.Equal(t, "no rows\n", b.String())
}

func TestAnalyticsPlainHasNoANSI(t *testing.T) {
	var b bytes.Buffer
	err := Analytics(&b, store.AnalyticsResult{
		Headers: []string{"AGENT", "SESSIONS"},
		Rows: []store.AnalyticsRow{
			{Values: []any{"codex", "2"}},
		},
	}, false, 80)
	require.NoError(t, err)
	out := b.String()

	require.Equal(t, "AGENT\tSESSIONS\ncodex\t2\n", out)
	require.False(t, strings.Contains(out, "\x1b["), "plain output must not contain ANSI escapes")
}

func rowsOf(rows ...[]any) []store.AnalyticsRow {
	out := make([]store.AnalyticsRow, len(rows))
	for i, values := range rows {
		out[i] = store.AnalyticsRow{Values: values}
	}
	return out
}

func analyticsLines(t *testing.T, r store.AnalyticsResult, width int) []string {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, Analytics(&b, r, true, width))
	lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	for _, line := range lines {
		require.LessOrEqual(t, lipgloss.Width(line), width, line)
	}
	return lines
}

func TestAnalyticsTTYDrawsBarsInProportion(t *testing.T) {
	r := store.AnalyticsResult{Headers: []string{"TOOL", "USES", "SESSIONS"}, Rows: rowsOf(
		[]any{"Bash", "2000", "19"}, []any{"Read", "1000", "17"}, []any{"Glob", "1", "1"},
	)}
	lines := analyticsLines(t, r, 80)
	require.Len(t, lines, 5)
	require.Contains(t, lines[2], "2,000")
	full, half := strings.Count(lines[2], "━"), strings.Count(lines[3], "━")
	require.InDelta(t, full, 2*half, 1)
	require.Contains(t, lines[4], "╸", "a value next to nothing still shows")
	require.True(t, strings.HasSuffix(lines[2], "19"))

	require.NotContains(t, strings.Join(analyticsLines(t, r, 28), ""), "━", "no room, no bars")
}

func TestAnalyticsTTYCutsNamesNotNumbers(t *testing.T) {
	long := strings.Repeat("very-long-model-name-", 5)
	lines := analyticsLines(t, store.AnalyticsResult{
		Headers: []string{"MODEL", "SESSIONS"}, Rows: rowsOf([]any{long, "1234567"}),
	}, 60)
	require.Contains(t, lines[2], "1,234,567")
	require.Contains(t, lines[2], "…")
}

func TestAnalyticsUsageTTYSumsUp(t *testing.T) {
	headers := []string{"AGENT", "SESSIONS", "MEASURED", "TOTAL", "INPUT", "OUTPUT", "CACHED", "EST_COST_USD", "COST_STATUS", "PRICED_TOKENS", "UNPRICED_TOKENS"}
	out := strings.Join(analyticsLines(t, store.AnalyticsResult{Headers: headers, Rows: rowsOf(
		[]any{"codex", 2, 2, 100, 90, 10, 0, "1.25", "estimated", 100, 0},
		[]any{"claude-code", 3, 3, 200, 180, 20, 50, "2.50", "partial", 100, 100},
	)}, 100), "\n")
	require.Regexp(t, `total +5 +300 +\$3\.75 \(partial\)`, out)
	require.Contains(t, out, "input 180 · output 20 · cached 50")
	require.NotContains(t, out, "measured", "every session is measured")
	require.NotContains(t, out, "priced")

	out = strings.Join(analyticsLines(t, store.AnalyticsResult{Headers: headers, Rows: rowsOf(
		[]any{"claude-code", 3, 3, 123_456_789, 120_000_000, 3_456_789, 110_000_000, "2.50", "estimated", 100, 0},
	)}, 60), "\n")
	require.Contains(t, out, "input 120M · output 3.5M · cached 110M", "whole numbers do not fit")

	out = strings.Join(analyticsLines(t, store.AnalyticsResult{Headers: headers, Rows: rowsOf(
		[]any{"cursor", 4, 1, 100, 90, 10, 0, "", "unpriced", 0, 100},
	)}, 100), "\n")
	require.Contains(t, out, "measured")
	require.Contains(t, out, "n/a")
	require.NotContains(t, out, "total", "one row needs no sum")
}

func heatmapYear() store.AnalyticsResult {
	r := store.AnalyticsResult{Headers: []string{"DATE", "SESSIONS"}}
	day := time.Date(2025, 5, 25, 0, 0, 0, 0, time.UTC)
	for i := range 53*7 - 3 {
		r.Rows = append(r.Rows, store.AnalyticsRow{Values: []any{day.AddDate(0, 0, i).Format("2006-01-02"), i % 9}})
	}
	return r
}

func TestHeatmapFitsItsWidth(t *testing.T) {
	for width, cells := range map[int]int{40: 36, 60: 53, 80: 53, 120: 53} {
		lines := analyticsLines(t, heatmapYear(), width)
		require.Contains(t, lines[2], "Jan", "months above the weeks")
		monday := lines[4]
		require.True(t, strings.HasPrefix(monday, "Mon"))
		require.Equal(t, cells, strings.Count(monday, "·")+strings.Count(monday, "░")+strings.Count(monday, "▒")+
			strings.Count(monday, "▓")+strings.Count(monday, "█"), "width %d", width)
	}
	require.Contains(t, analyticsLines(t, heatmapYear(), 40)[0], "newest 36 weeks")
}

func TestHeatmapLegendCoversEveryCount(t *testing.T) {
	for most := int64(1); most <= 40; most++ {
		next := int64(1)
		for step := range int64(len(heatRamp)) {
			from, to := heatmapRange(step, most)
			for n := from; n <= to; n++ {
				require.Equal(t, next, n)
				require.Equal(t, step, heatmapStep(n, most))
				next++
			}
		}
		require.Equal(t, most+1, next)
	}
}

func TestHoursChart(t *testing.T) {
	r := store.AnalyticsResult{Headers: []string{"HOUR", "SESSIONS"}, Rows: rowsOf([]any{"09", "8"}, []any{"14", "4"})}
	lines := analyticsLines(t, r, 80)
	out := strings.Join(lines, "\n")
	require.Contains(t, lines[0], "UTC")
	require.Contains(t, lines[0], "12 sessions · most at 09:00")
	require.Contains(t, lines[len(lines)-1], "00 01 02")
	require.Equal(t, hoursHeight*2+hoursHeight, strings.Count(out, "█"), "the columns are as high as their counts")

	require.Contains(t, strings.Join(analyticsLines(t, r, 50), "\n"), "hour", "a table when the columns do not fit")
}

func TestFormatCostHumanizesDollars(t *testing.T) {
	t.Parallel()

	require.Equal(t, "$2,192.29", formatCost("2192.2861"))
	require.Equal(t, "$341.19", formatCost("341.1885"))
	require.Equal(t, "$0.00", formatCost("0"))
	require.Equal(t, "n/a", formatCost(""))
	require.Equal(t, "$oops", formatCost("oops"))
}

func TestDisplayTimestampLocalWallClock(t *testing.T) {
	t.Parallel()

	in := "2026-07-01T19:23:53.698Z"
	want := time.Date(2026, 7, 1, 19, 23, 53, 0, time.UTC).Local().Format("2006-01-02 15:04")
	require.Equal(t, want, displayTimestamp(in))
	require.Equal(t, "not-a-time", displayTimestamp("not-a-time"))
}

func TestDisplayProjectCollapsesRemotesKeepsPaths(t *testing.T) {
	t.Parallel()

	require.Equal(t, "mz-codes/mz-operator-1", displayProject("git@github.com:mz-codes/mz-operator-1.git"))
	require.Equal(t, "(unscoped)", displayProject("(unscoped)"))
	require.Equal(t, "/opt/work", displayProject("/opt/work"))
}

func TestFormatNumericText(t *testing.T) {
	t.Parallel()

	require.Equal(t, "25,400", formatNumericText("25400"))
	require.Equal(t, "7", formatNumericText("7"))
	require.Equal(t, "-", formatNumericText("-"))
}

func TestUsageByModelTotalDoesNotDoubleCountSessions(t *testing.T) {
	headers := []string{"MODEL", "SESSIONS", "TOTAL", "EST_COST_USD", "COST_STATUS", "PRICED_TOKENS", "UNPRICED_TOKENS"}
	calculated := []any{"alpha", 1, 2_000_000, "0.30", "calculated", 2_000_000, 0}
	unpriced := []any{"unknown", 1, 100, "", "unavailable", 0, 100}
	for _, tc := range []struct {
		left, right []any
		want        string
	}{
		{calculated, unpriced, "total 2,000,100 $0.30 (partial)"},
		{calculated, []any{"beta", 1, 100, "0.20", "estimated", 100, 0}, "total 2,000,100 ~$0.50"},
		{calculated, []any{"gamma", 1, 100, "0.20", "partial", 50, 50}, "total 2,000,100 $0.50 (partial)"},
		{calculated, []any{"delta", 1, 100, "0.20", "calculated", 100, 0}, "total 2,000,100 $0.50"},
		{unpriced, []any{"other", 1, 100, "", "unavailable", 0, 100}, "total 200 n/a"},
	} {
		for _, rows := range [][]store.AnalyticsRow{rowsOf(tc.left, tc.right), rowsOf(tc.right, tc.left)} {
			lines := analyticsLines(t, store.AnalyticsResult{Headers: headers, Rows: rows}, 100)
			require.Equal(t, tc.want, strings.Join(strings.Fields(lines[len(lines)-1]), " "))
		}
	}
}
