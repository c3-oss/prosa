package panel

import (
	"maps"
	"slices"
	"strconv"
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
	mon := view.Rows[0]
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
	s := buildStreaks(trailing, window)
	require.Equal(t, "3 days", s.Current) // 06-07..06-09
	require.Equal(t, "3 days", s.Longest)
	require.Equal(t, "80%", s.ActivePct) // 4 of 5
	require.Equal(t, "4 / 5 days", s.ActiveDays)
}

func TestBuildStreaksQuietTodayFallsBackToYesterday(t *testing.T) {
	t.Parallel()
	trailing := []*prosav1.AnalyticsRow{
		aRow("2026-06-07", "claude-code", "1"),
		aRow("2026-06-08", "claude-code", "1"),
		aRow("2026-06-09", "", "0"), // nothing yet today
	}
	s := buildStreaks(trailing, trailing)
	require.Equal(t, "2 days", s.Current)
}

// Samoa went from 29 to 31 December 2011.
func TestStreaksPassASkippedDate(t *testing.T) {
	zone(t, "Pacific/Apia")
	from := time.Date(2011, 12, 28, 12, 0, 0, 0, time.Local)
	var facts []*fact
	for i := range 4 { // the 28th, 29th, 31st and 1st
		facts = append(facts, testFact(strconv.Itoa(i), "", from.Add(time.Duration(i)*24*time.Hour), time.Hour, 1))
	}
	rows := dayRows(facts, from, from.Add(3*24*time.Hour))
	s := buildStreaks(rows, rows)
	require.Equal(t, []string{"4 days", "4 days", "4 / 4 days"}, []string{s.Current, s.Longest, s.ActiveDays})
}

func TestBuildDurations(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(-24 * time.Hour)
	var facts []*fact
	for _, length := range []time.Duration{0, 30 * time.Second, 5*time.Minute - time.Second, 5 * time.Minute, 90 * time.Minute, 3 * time.Hour} {
		facts = append(facts, testFact(length.String(), "", at, length, 1))
	}
	d := buildDurations(facts)
	require.True(t, d.HasData)
	var bars []string
	for _, bar := range d.Bars {
		bars = append(bars, bar.Name+" "+bar.Value)
	}
	require.Equal(t, []string{"<5m 3", "5-15m 1", "15-30m 0", "30-60m 0", "1-2h 1", "2h+ 1"}, bars)
	require.InDelta(t, 100, d.Bars[0].Percent, 0.01)
	require.InDelta(t, 34, d.Bars[1].Percent, 0.01)
	require.Zero(t, d.Bars[2].Percent, "an empty bar is listed")
	require.Equal(t, []string{"5m", "2h 15m", "46m", "3h"}, []string{d.Median, d.P90, d.Avg, d.Longest})

	require.Equal(t, "1", buildDurations([]*fact{testFact("two", "", at, 2*time.Hour, 1)}).Bars[5].Value)
	long := &fact{Start: at.AddDate(0, 0, -90), End: at}
	many := buildDurations(slices.Repeat([]*fact{long}, 1200))
	require.Equal(t, many.Median, many.Avg, "a sum past what a duration can hold")
}

func TestBuildDurationsEmpty(t *testing.T) {
	t.Parallel()
	d := buildDurations(nil)
	require.False(t, d.HasData)
	require.Len(t, d.Bars, 6)
	require.Equal(t, "—", d.Median)
	require.Equal(t, "—", d.Longest)
}

func TestOtherAgentsHaveTheirOwnColor(t *testing.T) {
	t.Parallel()
	now := time.Now()
	var facts []*fact
	for i, agent := range []string{"codex", "claude-code", "cursor", "gemini", "hermes", "opencode"} {
		for range 9 - i {
			f := testFact(agent, "", now.Add(-time.Hour), time.Minute, 1)
			f.Agent = agent
			facts = append(facts, f)
		}
	}
	class := func(facts []*fact) map[string]string {
		chart, legend, _ := agentTrend(facts, newTimeline(facts, now.Add(-6*time.Hour), now), summaryAgents)
		out := map[string]string{}
		for i, row := range legend {
			require.Equal(t, row.Class, chart.Datasets[i].Class)
			require.NotContains(t, slices.Collect(maps.Values(out)), row.Class, row.Name)
			out[row.Name] = row.Class
		}
		return out
	}
	require.Equal(t, map[string]string{"Codex": "s2", "Claude Code": "s1", "Cursor": otherSeries, "Gemini": "s7", "Other": "s6"}, class(facts))
	facts = slices.DeleteFunc(facts, func(f *fact) bool { return f.Agent == "cursor" })
	facts = append(facts, modelFact("grok", "", now.Add(-time.Hour)))
	facts[len(facts)-1].Agent = "grok-build"
	require.Equal(t, otherSeries, class(facts)["Other"], "its usual one when no agent has it")
}

func delegator(id, agent string, subagents int) *fact {
	f := testFact(id, "", time.Now(), 0, 1)
	f.Agent, f.Subs.Count = agent, int64(subagents)
	return f
}

func TestBuildSubagentsTotals(t *testing.T) {
	t.Parallel()
	v := buildSubagents([]*fact{delegator("a", "codex", 2), delegator("b", "claude-code", 3), delegator("c", "claude-code", 2)})
	require.True(t, v.HasData)
	require.Equal(t, "3", v.Parents)
	require.Equal(t, "7", v.Children)
	require.Equal(t, "3", v.MaxFan)
	require.Equal(t, []subagentPanelRow{
		{Agent: "Claude Code", Parents: "2", Children: "5", MaxFan: "3"}, {Agent: "Codex", Parents: "1", Children: "2", MaxFan: "2"},
	}, v.Rows)
}

func TestBuildFanoutBuckets(t *testing.T) {
	t.Parallel()
	var delegators []*fact
	for _, n := range []int{1, 1, 2, 4, 8, 30} {
		delegators = append(delegators, delegator(strconv.Itoa(n), "codex", n))
	}
	v := buildFanoutHistogram(delegators)
	require.True(t, v.HasData)
	labels := make([]string, 0, len(v.Bars))
	counts := map[string]string{}
	for _, b := range v.Bars {
		labels = append(labels, b.Name)
		counts[b.Name] = b.Value
	}
	require.Equal(t, fanoutBuckets, labels) // canonical order, all buckets present
	require.Equal(t, "2", counts["1"])
	require.Equal(t, "1", counts["2"])
	require.Equal(t, "1", counts["3-4"])
	require.Equal(t, "1", counts["5-8"])
	require.Equal(t, "1", counts["9+"])

	require.False(t, buildFanoutHistogram(nil).HasData)
}

func TestTopDelegatorsLinksAndCap(t *testing.T) {
	t.Parallel()
	var facts []*fact
	for i := range 10 {
		id := string(rune('a' + i))
		facts = append(facts, testFact(id, "github.com/a/x", time.Now(), 0, 1))
		for n := range 10 - i {
			sub := testFact(id+strconv.Itoa(n), "github.com/a/x", time.Now(), 0, 1)
			sub.Parent = id
			facts = append(facts, sub)
		}
	}
	up := lineageOf(facts)
	s := &insightsScope{held: &sessionList{up: up}, facts: foldSubagents(facts, up), fam: newFamilies()}
	out := s.topDelegators(8)
	require.Len(t, out, 8)
	require.Equal(t, "/sessions?session=a", out[0].URL)
	require.Equal(t, int64(10), out[0].Subagents)
	require.Equal(t, "11", out[0].TokensFull)
}

func TestModelChartsAgreeOnSessions(t *testing.T) {
	t.Parallel()
	until := time.Date(2026, 6, 7, 18, 0, 0, 0, time.Local)
	var facts []*fact
	for i := range 9 { // model-a runs nine sessions, model-i one
		for range 9 - i {
			facts = append(facts, modelFact("x", "model-"+string(rune('a'+i)), until.AddDate(0, 0, -i).Add(-time.Duration(i)*time.Hour)))
		}
	}
	facts = append(facts, modelFact("y", "", until.AddDate(0, 0, -9)))

	v := buildModelShare(facts, newTimeline(facts, until.AddDate(0, 0, -30), until))
	require.True(t, v.HasData)
	require.Len(t, v.Legend, modelShareTopN+1)
	require.Equal(t, legendRow{Name: "Model A", Title: "model-a", Class: "s1", Value: "9"}, v.Legend[0])
	require.Equal(t, legendRow{Name: "Other", Class: otherSeries, Value: "4"}, v.Legend[modelShareTopN])
	require.Len(t, v.Chart.Labels, 31, "the axis is the window, quiet days included")
	for i := range v.Chart.Labels {
		var sum float64
		for _, d := range v.Chart.Datasets {
			sum += d.Values[i]
		}
		require.True(t, sum == 0 || (sum > 99.9 && sum < 100.1), "column %d sums to %v", i, sum)
	}

	day := buildDayByModel(facts)
	require.Equal(t, "peak 18h", day.PeakLabel)
	require.Equal(t, "Model A", day.BusiestModel)
	require.Equal(t, v.Legend, day.Legend)
	require.Equal(t, 9.0, day.Chart.Datasets[0].Values[18])
	require.Equal(t, 8.0, day.Chart.Datasets[1].Values[17])

	require.False(t, buildModelShare(nil, newTimeline(nil, until.AddDate(0, 0, -30), until)).HasData)
	require.False(t, buildDayByModel(nil).HasData)
}
