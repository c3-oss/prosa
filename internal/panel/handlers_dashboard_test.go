package panel

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

func aRow(vals ...string) *prosav1.AnalyticsRow {
	return &prosav1.AnalyticsRow{Values: vals}
}

func modelFact(id, model string, at time.Time) *fact {
	f := testFact(id, "", at, 0, 0)
	f.Model = model
	return f
}

func TestModelBoardCountsMainModels(t *testing.T) {
	t.Parallel()
	at := time.Now()
	facts := []*fact{modelFact("1", "gpt-5-codex", at), modelFact("2", "gpt-5-codex", at), modelFact("3", "claude-opus-4-5", at)}
	board := buildModelBoard(facts, []*prosav1.AnalyticsRow{
		aRow("claude-opus-4-5", "3", "1500", "1200", "300", "0.1200"), // also helped in the other two
		aRow("gpt-5-codex", "2", "300", "200", "100", ""),
		aRow("claude-haiku-4-5", "1", "50", "25", "25", "0.50"),
		aRow("", "9", "1", "1", "0", ""),
		aRow("short"),
	})
	require.Len(t, board, 4)
	require.Equal(t, []string{"GPT-5 Codex", "2", "300", "n/a", "s1"}, []string{board[0].Model, board[0].Sessions, board[0].Tokens, board[0].Cost, board[0].Class})
	require.Equal(t, []string{"Opus 4.5", "1", "1.5k", "~$0.12", "s2"}, []string{board[1].Model, board[1].Sessions, board[1].Tokens, board[1].Cost, board[1].Class})
	require.Equal(t, []string{"Haiku 4.5", "0", otherSeries}, []string{board[2].Model, board[2].Sessions, board[2].Class})
	require.Equal(t, []string{"Unknown model", "0", "1"}, []string{board[3].Model, board[3].Sessions, board[3].Tokens})
	require.Equal(t, []float64{100, 50, 0}, []float64{board[0].Percent, board[1].Percent, board[2].Percent})
	require.Empty(t, buildModelBoard(nil, nil))
}

func TestBuildIssuesRateAndLines(t *testing.T) {
	t.Parallel()
	errModel := []*prosav1.AnalyticsRow{
		aRow("claude-opus-4-5", "3", "9", "20", `[["2026-05-30T09:00:00Z", "claude-code", "proj-a", "s1"]]`),
		aRow("gpt-5-codex", "1", "9", "20", `[["2026-05-30T08:00:00Z", "codex", "proj-b", "s2"]]`),
	}
	iv := buildIssues(errModel, 20)
	require.Equal(t, int64(4), iv.Flagged)
	require.Equal(t, "20%", iv.Rate)
	require.Equal(t, "Opus 4.5", iv.TopModel) // highest flagged count, prettified
	require.Len(t, iv.PerModelBars, 2)
	lines, unlisted := flaggedLines(errModel)
	require.Equal(t, lines[0].at, unlisted, "the first model has two more")
	recent := latestLines(lines, recentFlagged)
	require.Len(t, recent, 2)
	require.Equal(t, "/sessions?session=s1", recent[0].URL)
	require.Equal(t, stamp(time.Date(2026, 5, 30, 9, 0, 0, 0, time.UTC)), recent[0].WhenFull)
	require.Equal(t, "Claude Code", recent[0].Agent)
	require.Equal(t, "proj-a", recent[0].Place)
}

func TestBuildIssuesZeroSessions(t *testing.T) {
	t.Parallel()
	iv := buildIssues(nil, 0)
	require.Equal(t, int64(0), iv.Flagged)
	require.Equal(t, "0%", iv.Rate)
	require.Equal(t, "—", iv.TopModel)
}

func TestBuildHourChartRotatesToLocalOffset(t *testing.T) {
	t.Parallel()
	rows := []*prosav1.AnalyticsRow{aRow("09", "2"), aRow("14", "1")}

	// UTC (offset 0): peak stays at 09h (label index 9 carries the value).
	utc := buildHourChartTZ(rows, 0)
	require.Equal(t, "peak 09h local", utc.PeakLabel)
	require.Equal(t, "09h", utc.Chart.Labels[9])
	require.Equal(t, 2.0, utc.Chart.Datasets[0].Values[9])

	// America/Sao_Paulo style (offset -3): 09 UTC → 06 local.
	br := buildHourChartTZ(rows, -3)
	require.Equal(t, "peak 06h local", br.PeakLabel)
	require.Equal(t, 2.0, br.Chart.Datasets[0].Values[6])

	// Wrap across midnight (offset +5): 14 + 5 = 19; 09 + 5 = 14 (peak still 14 local, value 2).
	ist := buildHourChartTZ(rows, 5)
	require.Equal(t, "peak 14h local", ist.PeakLabel)
}

func TestBuildHourChartEmpty(t *testing.T) {
	t.Parallel()
	hv := buildHourChartTZ(nil, 0)
	require.Equal(t, "no activity", hv.PeakLabel)
	require.Equal(t, "line", hv.Chart.Type)
	require.Len(t, hv.Chart.Datasets[0].Values, 24)
}

func TestBuildKPIDelta(t *testing.T) {
	t.Parallel()
	require.Nil(t, buildKPIDelta(0, 0, deltaUpGood), "both zero → no badge")

	d := buildKPIDelta(5, 0, deltaUpGood)
	require.Equal(t, "new", d.Text)
	require.Equal(t, "good", d.Tone)

	d = buildKPIDelta(112, 100, deltaUpGood)
	require.Equal(t, "+12%", d.Text)
	require.Equal(t, "up", d.Dir)
	require.Equal(t, "good", d.Tone)

	d = buildKPIDelta(80, 100, deltaUpGood)
	require.Equal(t, "-20%", d.Text)
	require.Equal(t, "down", d.Dir)
	require.Equal(t, "bad", d.Tone)

	// Error rate inverts: rising is bad, falling is good.
	d = buildKPIDelta(20, 10, deltaUpBad)
	require.Equal(t, "+100%", d.Text)
	require.Equal(t, "bad", d.Tone)
	d = buildKPIDelta(5, 10, deltaUpBad)
	require.Equal(t, "good", d.Tone)

	// Spend is informational either way.
	d = buildKPIDelta(20, 10, deltaNeutral)
	require.Equal(t, "muted", d.Tone)
	d = buildKPIDelta(5, 10, deltaNeutral)
	require.Equal(t, "muted", d.Tone)

	// Sub-half-percent movements flatten to 0%.
	d = buildKPIDelta(1001, 1000, deltaUpGood)
	require.Equal(t, "+0%", d.Text)
	require.Equal(t, "flat", d.Dir)
	require.Equal(t, "muted", d.Tone)
}

func TestChangeNeedsAWindowToCompareWith(t *testing.T) {
	t.Parallel()
	require.Equal(t, "+900%", changeFrom(1, 10, deltaUpBad).Text)
	require.Nil(t, changeFrom(1, 1021, deltaUpBad))
}
