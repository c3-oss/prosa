package panel

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

func TestBuildPunchcardTZRotatesWithDayCarry(t *testing.T) {
	t.Parallel()
	// Sunday 01:00 UTC at offset -3 lands on Saturday 22:00 local.
	_, grid := buildPunchcardTZ([]*prosav1.AnalyticsRow{aRow("0", "01", "2")}, -3)
	require.Equal(t, int64(2), grid[6][22])
	require.Equal(t, int64(0), grid[0][1])

	// Saturday 23:00 UTC at offset +5 lands on Sunday 04:00 local.
	_, grid = buildPunchcardTZ([]*prosav1.AnalyticsRow{aRow("6", "23", "1")}, 5)
	require.Equal(t, int64(1), grid[0][4])

	_, grid = buildPunchcardTZ([]*prosav1.AnalyticsRow{aRow("2", "14", "7")}, 0)
	require.Equal(t, int64(7), grid[2][14])
}

func TestBuildPunchcardLevelsAndLabels(t *testing.T) {
	t.Parallel()
	view, _ := buildPunchcardTZ([]*prosav1.AnalyticsRow{
		aRow("1", "09", "8"),
		aRow("1", "10", "1"),
	}, 0)
	require.Equal(t, int64(9), view.Total)
	mon := view.Rows[1]
	require.Equal(t, "Mon", mon.Label)
	require.Equal(t, reliefSteps, mon.Cells[9].Level)
	require.Equal(t, 1, mon.Cells[10].Level)
	require.Equal(t, 0, mon.Cells[11].Level)
	require.Equal(t, "Mon 09h: 8 sessions", mon.Cells[9].Label)
}

func TestBuildScheduleKPIs(t *testing.T) {
	t.Parallel()
	var grid punchcardGrid
	grid[0][10] = 2 // Sunday in-hours (weekend)
	grid[2][10] = 2 // Tuesday in-hours
	grid[2][20] = 1 // Tuesday off-hours
	s := buildScheduleKPIs(grid)
	require.True(t, s.HasData)
	require.Equal(t, "40%", s.WeekendPct)  // 2 of 5
	require.Equal(t, "20%", s.OffHoursPct) // 1 of 5
	require.Equal(t, "Tuesday", s.BusiestDay)
}

func TestBuildScheduleKPIsEmpty(t *testing.T) {
	t.Parallel()
	s := buildScheduleKPIs(punchcardGrid{})
	require.False(t, s.HasData)
	require.Equal(t, "—", s.WeekendPct)
	require.Equal(t, "—", s.BusiestDay)
}

func TestBuildStreaks(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 9, 15, 0, 0, 0, time.UTC)
	trailing := []*prosav1.AnalyticsRow{
		aRow("2026-06-04", "claude-code", "1"),
		aRow("2026-06-05", "claude-code", "2"),
		aRow("2026-06-06", "", "0"),
		aRow("2026-06-07", "claude-code", "1"),
		aRow("2026-06-08", "codex", "1"),
		aRow("2026-06-09", "claude-code", "3"),
	}
	window := []*prosav1.AnalyticsRow{
		aRow("2026-06-05", "claude-code", "2"),
		aRow("2026-06-06", "", "0"),
		aRow("2026-06-07", "claude-code", "1"),
		aRow("2026-06-08", "codex", "1"),
		aRow("2026-06-09", "claude-code", "3"),
	}
	s := buildStreaks(trailing, window, now)
	require.Equal(t, "3 days", s.Current) // 06-07..06-09
	require.Equal(t, "3 days", s.Longest)
	require.Equal(t, "80%", s.ActivePct) // 4 of 5
	require.Equal(t, "4 / 5 days", s.ActiveDays)
}

func TestBuildStreaksQuietTodayFallsBackToYesterday(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 9, 8, 0, 0, 0, time.UTC)
	trailing := []*prosav1.AnalyticsRow{
		aRow("2026-06-07", "claude-code", "1"),
		aRow("2026-06-08", "claude-code", "1"),
		aRow("2026-06-09", "", "0"), // nothing yet today
	}
	s := buildStreaks(trailing, trailing, now)
	require.Equal(t, "2 days", s.Current)
}

func TestBuildDurationsKeepsCanonicalOrder(t *testing.T) {
	t.Parallel()
	buckets := []*prosav1.AnalyticsRow{
		aRow(">2h", "1"),
		aRow("<5m", "4"),
		aRow("1-2h", "2"),
	}
	stats := []*prosav1.AnalyticsRow{aRow("600", "8640", "3408", "10800")}
	d := buildDurations(buckets, stats)
	require.True(t, d.HasData)
	require.Len(t, d.Bars, 6)
	require.Equal(t, "<5m", d.Bars[0].Label) // canonical order, not count order
	require.Equal(t, "4", d.Bars[0].Count)
	require.Equal(t, 100, d.Bars[0].Percent)
	require.Equal(t, "5-15m", d.Bars[1].Label)
	require.Equal(t, 0, d.Bars[1].Percent) // zero bucket still listed
	require.Equal(t, ">2h", d.Bars[5].Label)
	require.Equal(t, "10m", d.Median)
	require.Equal(t, "2h 24m", d.P90)
	require.Equal(t, "56m", d.Avg)
	require.Equal(t, "3h", d.Longest)
}

func TestBuildDurationsEmpty(t *testing.T) {
	t.Parallel()
	d := buildDurations(nil, nil)
	require.False(t, d.HasData)
	require.Equal(t, "—", d.Median)
	require.Equal(t, "—", d.Longest)
}

func TestBuildModelShareTopNPlusOther(t *testing.T) {
	t.Parallel()
	// Nine models so the top-7 each get a series and the rest fold into "other".
	rows := []*prosav1.AnalyticsRow{
		aRow("2026-05-25", "model-a", "10"),
		aRow("2026-05-26", "model-b", "9"),
		aRow("2026-06-01", "model-c", "8"),
		aRow("2026-06-02", "model-d", "7"),
		aRow("2026-06-03", "model-e", "6"),
		aRow("2026-06-04", "model-f", "5"),
		aRow("2026-06-05", "model-g", "4"),
		aRow("2026-06-06", "model-h", "3"),
		aRow("2026-06-07", "model-i", "2"),
	}
	v := buildModelShare(rows)
	require.True(t, v.HasData)
	require.Len(t, v.Legend, modelShareTopN+1)
	require.Equal(t, "Model A", v.Legend[0].Model) // raw id prettified for display
	require.Equal(t, "other", v.Legend[modelShareTopN].Model)
	require.Equal(t, "5", v.Legend[modelShareTopN].Sessions) // model-h (3) + model-i (2)
	require.Equal(t, "day", v.Step)
	require.Equal(t, "05-25", v.StartLabel)
	require.Equal(t, "06-07", v.EndLabel)
	require.Len(t, v.Chart.Labels, 14, "quiet days keep their place")
	require.True(t, v.Chart.Stacked)
	require.Equal(t, "%", v.Chart.ValueSuffix)
	for w := range v.Chart.Labels {
		var sum float64
		for _, d := range v.Chart.Datasets {
			sum += d.Values[w]
		}
		require.True(t, sum == 0 || (sum > 99.9 && sum < 100.1), "column %d sums to %v", w, sum)
	}
}

func TestBuildModelShareEmpty(t *testing.T) {
	t.Parallel()
	v := buildModelShare(nil)
	require.False(t, v.HasData)
}

func TestBuildSubagentsTotals(t *testing.T) {
	t.Parallel()
	v := buildSubagents([]*prosav1.AnalyticsRow{
		aRow("claude-code", "2", "5", "3"),
		aRow("codex", "1", "2", "2"),
	})
	require.True(t, v.HasData)
	require.Equal(t, "3", v.Parents)
	require.Equal(t, "7", v.Children)
	require.Equal(t, "3", v.MaxFan)
	require.Len(t, v.Rows, 2)
	require.Contains(t, string(v.Rows[0].Agent), "claude-code")
}

func TestBuildFanoutBuckets(t *testing.T) {
	t.Parallel()
	mk := func(id string, children string) *prosav1.AnalyticsRow {
		return aRow("2026-05-30 09:00", "claude-code", "(unscoped)", id, children)
	}
	v := buildFanoutHistogram([]*prosav1.AnalyticsRow{
		mk("a", "1"), mk("b", "1"), mk("c", "2"), mk("d", "4"), mk("e", "8"), mk("f", "30"),
	})
	require.True(t, v.HasData)
	labels := make([]string, 0, len(v.Bars))
	counts := map[string]string{}
	for _, b := range v.Bars {
		labels = append(labels, b.Label)
		counts[b.Label] = b.Count
	}
	require.Equal(t, fanoutBuckets, labels) // canonical order, all buckets present
	require.Equal(t, "2", counts["1"])
	require.Equal(t, "1", counts["2"])
	require.Equal(t, "1", counts["3-4"])
	require.Equal(t, "1", counts["5-8"])
	require.Equal(t, "1", counts["9+"])

	require.False(t, buildFanoutHistogram(nil).HasData)
}

func TestBuildTopDelegatorsLinksAndCap(t *testing.T) {
	t.Parallel()
	rows := make([]*prosav1.AnalyticsRow, 0, 10)
	for i := range 10 {
		rows = append(rows, aRow("2026-05-30 09:00", "claude-code", "(unscoped)", string(rune('a'+i)), "3"))
	}
	out := buildTopDelegators(rows, 8)
	require.Len(t, out, 8)
	require.Equal(t, "/sessions?session=a", out[0].URL)
	require.Equal(t, "3", out[0].Children)
	require.Contains(t, string(out[0].Agent), "claude-code")
}

func TestBuildDayByModelRotation(t *testing.T) {
	t.Parallel()
	rows := []*prosav1.AnalyticsRow{
		aRow("01", "model-a", "3", "3", "900", "0", "0", "0", "0", "0"),
		aRow("01", "model-b", "1", "1", "100", "0", "0", "0", "0", "0"),
		aRow("23", "model-a", "1", "1", "200", "0", "0", "0", "0", "0"),
	}
	// Offset -3: 01h UTC → 22h local; 23h UTC → 20h local.
	v := buildDayByModelTZ(rows, -3)
	require.True(t, v.HasData)
	require.Equal(t, "peak 22h local", v.PeakLabel)
	require.Equal(t, "Model A", v.BusiestModel) // prettified for display
	require.Equal(t, "1.2k", v.TotalTokens)
	require.Len(t, v.SessionsChart.Labels, 24)
	require.True(t, v.SessionsChart.Stacked)
	require.Equal(t, "Model A", v.SessionsChart.Datasets[0].Name)
	require.Equal(t, float64(3), v.SessionsChart.Datasets[0].Values[22])
	require.Equal(t, float64(1), v.SessionsChart.Datasets[0].Values[20])
	require.Equal(t, float64(1), v.SessionsChart.Datasets[1].Values[22])
	require.Equal(t, float64(1000), v.TokensChart.Datasets[0].Values[22])
	require.Len(t, v.Legend, 2)

	require.False(t, buildDayByModelTZ(nil, 0).HasData)
}
