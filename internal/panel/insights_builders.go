package panel

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/panel/charts"
	"github.com/c3-oss/prosa/internal/panel/render"
)

// insightsTrendClampDays clamps the daily-resolution reports on last=all
// so the zero-filled heatmap doesn't return ~36k rows for no visual gain.
const insightsTrendClampDays = 365

// weeklyBucketCutoverDays is where daily columns become unreadable and the
// spend/share charts switch to ISO-week buckets.
const weeklyBucketCutoverDays = 120

// seriesColors gives each model one chart color for the whole page.
type seriesColors map[string]string

const otherSeries = "s8"

// modelColors follows the order of names, busiest first.
func modelColors(names []string) seriesColors {
	out := seriesColors{}
	for i, name := range names[:min(modelShareTopN, len(names))] {
		if _, ok := out[displayModel(name)]; !ok {
			out[displayModel(name)] = "s" + strconv.Itoa(i+1)
		}
	}
	return out
}

func (c seriesColors) of(name string) string {
	if class, ok := c[name]; ok {
		return class
	}
	return otherSeries
}

func (c seriesColors) paint(chart *charts.Spec, legend []legendRow) {
	for i := range chart.Datasets {
		chart.Datasets[i].Class = c.of(chart.Datasets[i].Name)
	}
	for i := range legend {
		legend[i].Class = c.of(legend[i].Name)
	}
}

// agentColors is fixed, so an agent looks the same on every page.
var agentColors = seriesColors{
	"claude-code": "s1", "codex": "s2", "opencode": "s3", "antigravity": "s4",
	"hermes": "s5", "grok-build": "s6", "gemini": "s7", "cursor": otherSeries,
}

// withOther gives the series of the remaining agents a color that none of names
// has.
func (c seriesColors) withOther(names []string) seriesColors {
	used := map[string]bool{}
	for _, name := range names {
		if name != otherName {
			used[c.of(name)] = true
		}
	}
	for i := len(c); i > 0 && used[otherSeries]; i-- {
		if class := "s" + strconv.Itoa(i); !used[class] {
			c = maps.Clone(c)
			c[otherName] = class
			return c
		}
	}
	return c
}

func (c seriesColors) paintAgents(chart *charts.Spec, legend []legendRow) {
	c.paint(chart, legend)
	for i := range chart.Datasets {
		chart.Datasets[i].Name = displayAgent(chart.Datasets[i].Name)
	}
	for i := range legend {
		legend[i].Name = displayAgent(legend[i].Name)
	}
}

// weekStart maps a YYYY-MM-DD day to its ISO week's Monday, with the year so
// weeks sort correctly across New Year.
func weekStart(day string) string {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return day
	}
	return t.AddDate(0, 0, -sinceMonday(t)).Format(time.DateOnly)
}

// weekStartLabel is weekStart as MM-DD.
func weekStartLabel(day string) string {
	return dayAndMonth(weekStart(day))
}

func dayAndMonth(day string) string {
	if len(day) == len(time.DateOnly) {
		return day[5:]
	}
	return day
}

// modelShareTopN caps the model charts at seven models plus "Other", which
// fills the eight tones of the palette.
const modelShareTopN = 7

// stackModels draws the busiest models as a series each and the rest as one.
// A session counts for its main model.
func stackModels(facts []*fact, values func([]*fact) []float64) (series []charts.Dataset, legend []legendRow) {
	names, groups := splitFacts(facts, factModel)
	add := func(title, name string, in []*fact) {
		drawn := values(in)
		series = append(series, charts.Dataset{Name: name, Values: drawn})
		legend = append(legend, legendRow{Name: name, Title: title, Value: formatAmount(measureSessions, sum(drawn))})
	}
	top := min(modelShareTopN, len(names))
	for _, name := range names[:top] {
		add(name, displayModel(name), groups[name])
	}
	var rest []*fact
	for _, name := range names[top:] {
		rest = append(rest, groups[name]...)
	}
	if len(rest) > 0 {
		add("", "Other", rest)
	}
	modelColors(names).paint(&charts.Spec{Datasets: series}, legend)
	return series, legend
}

// modelShareView splits each step of the timeline by model, up to 100%.
type modelShareView struct {
	Chart   charts.Spec
	Legend  []legendRow
	HasData bool
}

func buildModelShare(facts []*fact, tl timeline) modelShareView {
	series, legend := stackModels(facts, func(in []*fact) []float64 { return tl.values(in, measureSessions) })
	for i := range tl.labels {
		var all float64
		for _, d := range series {
			all += d.Values[i]
		}
		for _, d := range series {
			if all > 0 {
				d.Values[i] = d.Values[i] / all * 100
			}
		}
	}
	return modelShareView{
		Chart:  charts.Spec{Type: "bar", Labels: tl.labels, Datasets: series, Stacked: true, ValueSuffix: "%", Height: 300},
		Legend: legend, HasData: len(series) > 0,
	}
}

// punchcardCell is one (weekday, hour) slot of the punch card grid.
type punchcardCell struct {
	First bool // the Tab key lands here
	Count int64
	Level int
	Slot  string // tooltip date label: "Mon 14h"
	Label string // hover/a11y: "Mon 14h: 3 sessions"
}

// punchcardRow is one weekday row of the punch card.
type punchcardRow struct {
	Label string
	Cells []punchcardCell
}

// punchcardView powers the punch card card: 7 weekday rows × 24 local hours.
type punchcardView struct {
	Rows  []punchcardRow
	Scale relief
	Total int64
}

// punchcardGrid carries the rotated local-time counts shared with the schedule KPIs.
type punchcardGrid [7][24]int64

// buildPunchcardTZ lays weekday and hour counts out as a grid, moved by
// offsetHours. Moving past midnight carries into the adjacent weekday.
func buildPunchcardTZ(rows []*prosav1.AnalyticsRow, offsetHours int) (punchcardView, punchcardGrid) {
	var grid punchcardGrid
	var total int64
	for _, row := range rows {
		if len(row.Values) < 3 {
			continue
		}
		dow := int(parsePanelInt(row.Values[0]))
		hour := int(parsePanelInt(row.Values[1]))
		n := parsePanelInt(row.Values[2])
		if dow < 0 || dow > 6 || hour < 0 || hour > 23 || n <= 0 {
			continue
		}
		shifted := hour + offsetHours
		localHour := ((shifted % 24) + 24) % 24
		dayCarry := 0
		switch {
		case shifted >= 24:
			dayCarry = 1
		case shifted < 0:
			dayCarry = -1
		}
		localDow := ((dow+dayCarry)%7 + 7) % 7
		grid[localDow][localHour] += n
		total += n
	}

	var max int64
	for d := range grid {
		for h := range grid[d] {
			if grid[d][h] > max {
				max = grid[d][h]
			}
		}
	}

	scale := newRelief(max)
	view := punchcardView{Total: total, Rows: make([]punchcardRow, 7), Scale: scale}
	for row, day := range calWeekdays {
		d := (row + 1) % 7 // the grid counts from Sunday
		cells := make([]punchcardCell, 24)
		for h := range grid[d] {
			n := grid[d][h]
			cells[h] = punchcardCell{
				First: row == 0 && h == 0,
				Count: n,
				Level: scale.level(n),
				Slot:  fmt.Sprintf("%s %02dh", day, h),
				Label: fmt.Sprintf("%s %02dh: %s", day, h, pluralize(n, "session", "sessions")),
			}
		}
		view.Rows[row] = punchcardRow{Label: day, Cells: cells}
	}
	return view, grid
}

// scheduleView powers the schedule-profile KPIs, derived from the punch card grid.
type scheduleView struct {
	WeekendPct  string
	OffHoursPct string // outside 09–18h local
	BusiestDay  string
	HasData     bool
}

// buildScheduleKPIs reduces the punch card grid to weekend share, off-hours
// share (before 09h or 18h+), and the busiest weekday.
func buildScheduleKPIs(grid punchcardGrid) scheduleView {
	var total, weekend, offHours int64
	var busiest int64 = -1
	busiestDay := time.Sunday
	for d := range grid {
		var dayTotal int64
		for h := range grid[d] {
			n := grid[d][h]
			dayTotal += n
			total += n
			if d == 0 || d == 6 {
				weekend += n
			}
			if h < 9 || h >= 18 {
				offHours += n
			}
		}
		if dayTotal > busiest {
			busiest = dayTotal
			busiestDay = time.Weekday(d)
		}
	}
	if total == 0 {
		return scheduleView{WeekendPct: "—", OffHoursPct: "—", BusiestDay: "—"}
	}
	pct := func(n int64) string {
		return fmt.Sprintf("%.0f%%", float64(n)/float64(total)*100)
	}
	return scheduleView{
		WeekendPct:  pct(weekend),
		OffHoursPct: pct(offHours),
		BusiestDay:  busiestDay.String(),
		HasData:     true,
	}
}

// streaksView powers the consistency KPIs: streaks from the trailing 53-week
// heatmap, active-day share from the filtered window.
type streaksView struct {
	Current    string // "4 days"
	Longest    string // "11 days"
	ActivePct  string // "62%"
	ActiveDays string // "45 / 72 days"
}

// buildStreaks computes the current streak (active days ending today, or
// yesterday when today is quiet), the longest streak, and the active-day
// share over the filtered window. Days are dates in now's zone.
func buildStreaks(trailingRows, windowRows []*prosav1.AnalyticsRow, now time.Time) streaksView {
	trailing := foldDayTotals(trailingRows)

	y, m, d := now.Date()
	cursor := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	if trailing[cursor.Format("2006-01-02")] == 0 {
		cursor = cursor.AddDate(0, 0, -1)
	}
	var current int64
	for trailing[cursor.Format("2006-01-02")] > 0 {
		current++
		cursor = cursor.AddDate(0, 0, -1)
	}

	dates := make([]string, 0, len(trailing))
	for d := range trailing {
		dates = append(dates, d)
	}
	sort.Strings(dates)
	var longest, run int64
	prev := ""
	for _, d := range dates {
		if trailing[d] == 0 {
			run = 0
			prev = d
			continue
		}
		if prev != "" && dateAfter(prev) != d {
			run = 0
		}
		run++
		prev = d
		if run > longest {
			longest = run
		}
	}

	window := foldDayTotals(windowRows)
	var active int64
	for _, n := range window {
		if n > 0 {
			active++
		}
	}
	total := int64(len(window))
	activePct := "—"
	if total > 0 {
		activePct = fmt.Sprintf("%.0f%%", float64(active)/float64(total)*100)
	}
	return streaksView{
		Current:    pluralize(current, "day", "days"),
		Longest:    pluralize(longest, "day", "days"),
		ActivePct:  activePct,
		ActiveDays: fmt.Sprintf("%d / %s", active, pluralize(total, "day", "days")),
	}
}

// foldDayTotals sums heatmap rows per day. The server zero-fills missing days,
// so the key set spans the whole queried window.
func foldDayTotals(rows []*prosav1.AnalyticsRow) map[string]int64 {
	out := map[string]int64{}
	for _, row := range rows {
		if len(row.Values) == 0 || row.Values[0] == "" {
			continue
		}
		if _, ok := out[row.Values[0]]; !ok {
			out[row.Values[0]] = 0
		}
		if len(row.Values) < 3 {
			continue
		}
		out[row.Values[0]] += parsePanelInt(row.Values[2])
	}
	return out
}

// dateAfter advances a YYYY-MM-DD string by one calendar day.
func dateAfter(day string) string {
	t, err := time.Parse("2006-01-02", day)
	if err != nil {
		return ""
	}
	return t.AddDate(0, 0, 1).Format("2006-01-02")
}

// durationsView powers the session-duration card: a bucket histogram plus percentile stats.
type durationsView struct {
	Bars    []barRow
	Median  string
	P90     string
	Avg     string
	Longest string
	HasData bool
}

// durationBuckets lists the bars in order, each with where it ends.
var durationBuckets = []struct {
	name  string
	below time.Duration
}{
	{"<5m", 5 * time.Minute}, {"5-15m", 15 * time.Minute}, {"15-30m", 30 * time.Minute}, {"30-60m", time.Hour}, {"1-2h", 2 * time.Hour}, {">2h", math.MaxInt64},
}

func buildDurations(facts []*fact) durationsView {
	lengths := make([]time.Duration, 0, len(facts))
	counts := make([]int64, len(durationBuckets))
	var total time.Duration
	for _, f := range facts {
		d := f.End.Sub(f.Start)
		lengths, total = append(lengths, d), total+d
		for i, bucket := range durationBuckets {
			if d < bucket.below {
				counts[i]++
				break
			}
		}
	}
	slices.Sort(lengths)
	most := slices.Max(counts)
	bars := make([]barRow, 0, len(durationBuckets))
	for i, bucket := range durationBuckets {
		percent := 0
		if n := counts[i]; n > 0 {
			percent = max(3, int((n*100+most-1)/most))
		}
		bars = append(bars, barRow{Name: bucket.name, Value: formatPanelInt(counts[i]), Percent: float64(percent)})
	}

	say := func(d time.Duration) string {
		if len(lengths) == 0 {
			return "—"
		}
		return render.HumanDuration(d.Round(time.Second))
	}
	// under is the length that a share of the sessions stays below, between the
	// two nearest ones.
	under := func(share float64) time.Duration {
		if len(lengths) == 0 {
			return 0
		}
		at, part := math.Modf(share * float64(len(lengths)-1))
		low, high := lengths[int(at)], lengths[min(int(at)+1, len(lengths)-1)]
		return low + time.Duration(part*float64(high-low))
	}
	return durationsView{
		Bars:    bars,
		Median:  say(under(0.5)),
		P90:     say(under(0.9)),
		Avg:     say(total / time.Duration(max(1, len(lengths)))),
		Longest: say(under(1)),
		HasData: len(lengths) > 0,
	}
}

// subagentPanelRow is one per-agent line of the subagents card.
type subagentPanelRow struct {
	Agent    string
	Parents  string
	Children string
	MaxFan   string
}

// subagentsView powers the subagent fan-out card: totals plus the per-parent-agent breakdown.
type subagentsView struct {
	Parents  string
	Children string
	MaxFan   string
	Rows     []subagentPanelRow
	HasData  bool
}

// sessionKindsView powers the "Agentic session kinds" card: one row per
// special-session classification with its count and a bar sized against
// the largest kind in the window.
type sessionKindsView struct {
	Rows    []barRow
	HasData bool
}

func buildSessionKinds(rows []*prosav1.AnalyticsRow) sessionKindsView {
	view := sessionKindsView{}
	type item struct {
		kind string
		n    int64
	}
	var items []item
	var maxCount int64
	for _, row := range rows {
		if len(row.Values) < 2 {
			continue
		}
		n := parsePanelInt(row.Values[1])
		items = append(items, item{kind: row.Values[0], n: n})
		maxCount = max(maxCount, n)
	}
	for _, it := range items {
		pct := 0
		if maxCount > 0 {
			pct = int(it.n * 100 / maxCount)
		}
		view.Rows = append(view.Rows, barRow{
			Badge:   kindBadge(it.kind),
			Value:   formatPanelInt(it.n),
			Percent: float64(pct),
		})
	}
	view.HasData = len(view.Rows) > 0
	return view
}

// buildSubagents adds up the sessions that used subagents, by their agent.
func buildSubagents(delegators []*fact) subagentsView {
	type sum struct{ parents, children, most int64 }
	var all sum
	by := map[string]*sum{}
	for _, f := range delegators {
		if by[f.Agent] == nil {
			by[f.Agent] = &sum{}
		}
		n := f.Subs.Count
		for _, one := range []*sum{&all, by[f.Agent]} {
			one.parents, one.children, one.most = one.parents+1, one.children+n, max(one.most, n)
		}
	}
	view := subagentsView{
		Parents: formatPanelInt(all.parents), Children: formatPanelInt(all.children), MaxFan: formatPanelInt(all.most), HasData: len(by) > 0,
	}
	agents := slices.Collect(maps.Keys(by))
	slices.SortFunc(agents, func(a, b string) int { return cmp.Or(cmp.Compare(by[b].children, by[a].children), cmp.Compare(a, b)) })
	for _, agent := range agents {
		one := by[agent]
		view.Rows = append(view.Rows, subagentPanelRow{
			Agent: displayAgent(agent), Parents: formatPanelInt(one.parents), Children: formatPanelInt(one.children), MaxFan: formatPanelInt(one.most),
		})
	}
	return view
}

func pricingTimeFromDay(day string) time.Time {
	t, err := time.Parse("2006-01-02", strings.TrimSpace(day))
	if err != nil {
		return time.Time{}
	}
	return t
}

// fanoutView powers the fan-out histogram: how many spawning sessions ran
// 1, 2, … children.
type fanoutView struct {
	Bars    []barRow
	HasData bool
}

// fanoutBuckets is the canonical bucket order for the fan-out histogram.
var fanoutBuckets = []string{"1", "2", "3-4", "5-8", "9+"}

// buildFanoutHistogram buckets sessions by how many subagents they have.
func buildFanoutHistogram(delegators []*fact) fanoutView {
	counts := map[string]int64{}
	var max, total int64
	for _, f := range delegators {
		c := f.Subs.Count
		var bucket string
		switch {
		case c == 1:
			bucket = "1"
		case c == 2:
			bucket = "2"
		case c <= 4:
			bucket = "3-4"
		case c <= 8:
			bucket = "5-8"
		default:
			bucket = "9+"
		}
		counts[bucket]++
		total++
		if counts[bucket] > max {
			max = counts[bucket]
		}
	}
	bars := make([]barRow, 0, len(fanoutBuckets))
	for _, bucket := range fanoutBuckets {
		n := counts[bucket]
		percent := 0
		if max > 0 && n > 0 {
			percent = int((n*100 + max - 1) / max)
			if percent < 3 {
				percent = 3
			}
		}
		bars = append(bars, barRow{Name: bucket, Value: formatPanelInt(n), Percent: float64(percent)})
	}
	return fanoutView{Bars: bars, HasData: total > 0}
}

// dayByModelView stacks the sessions started in each local hour by model.
type dayByModelView struct {
	Chart        charts.Spec
	Legend       []legendRow
	PeakLabel    string
	BusiestModel string
	HasData      bool
}

func buildDayByModel(facts []*fact) dayByModelView {
	series, legend := stackModels(facts, func(in []*fact) []float64 {
		values := make([]float64, 24)
		for _, f := range in {
			values[f.Start.In(time.Local).Hour()]++
		}
		return values
	})
	if len(series) == 0 {
		return dayByModelView{}
	}
	labels, all := make([]string, 24), make([]float64, 24)
	peak := 0
	for h := range labels {
		labels[h] = fmt.Sprintf("%02dh", h)
		for _, d := range series {
			all[h] += d.Values[h]
		}
		if all[h] > all[peak] {
			peak = h
		}
	}
	return dayByModelView{
		Chart:  charts.Spec{Type: "bar", Labels: labels, Datasets: series, Stacked: true, ValueSuffix: " sessions", Height: 260},
		Legend: legend, PeakLabel: "peak " + labels[peak], BusiestModel: series[0].Name, HasData: true,
	}
}
