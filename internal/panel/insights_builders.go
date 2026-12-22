package panel

import (
	"fmt"
	"html/template"
	"net/url"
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

func modelColors(usageByModel []*prosav1.AnalyticsRow) seriesColors {
	out := seriesColors{}
	for i, row := range buildModelBoard(usageByModel, modelShareTopN) {
		if _, ok := out[row.Model]; !ok {
			out[row.Model] = "s" + strconv.Itoa(i+1)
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

func (c seriesColors) paint(chart *charts.Spec, legend []shareLegendRow) {
	for i := range chart.Datasets {
		chart.Datasets[i].Class = c.of(chart.Datasets[i].Name)
	}
	for i := range legend {
		legend[i].Class = c.of(legend[i].Model)
	}
}

// agentColors is fixed, so an agent looks the same on every page.
var agentColors = seriesColors{
	"claude-code": "s1", "codex": "s2", "opencode": "s3", "antigravity": "s4",
	"hermes": "s5", "grok-build": "s6", "gemini": "s7", "cursor": otherSeries,
}

func paintAgents(chart *charts.Spec, legend []shareLegendRow) {
	agentColors.paint(chart, legend)
	for i := range chart.Datasets {
		chart.Datasets[i].Name = displayAgent(chart.Datasets[i].Name)
	}
	for i := range legend {
		legend[i].Model = displayAgent(legend[i].Model)
	}
}

// weekStart maps a YYYY-MM-DD day to its ISO week's Monday, with the year so
// weeks sort correctly across New Year.
func weekStart(day string) string {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return day
	}
	return t.AddDate(0, 0, -((int(t.Weekday()) + 6) % 7)).Format(time.DateOnly)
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

// shareLegendRow is one legend entry under a stacked chart: palette index,
// series name, and session count.
type shareLegendRow struct {
	ColorIdx int
	Model    string
	RawModel string // exact model id, revealed on hover
	Sessions string
	Class    string // chart color
}

// modelShareView powers the "Model share" card: each day or week adds up to
// 100% of its sessions, split by model.
type modelShareView struct {
	Chart      charts.Spec
	Legend     []shareLegendRow
	StartLabel string
	EndLabel   string
	Step       string // "day" or "week"
	HasData    bool
}

// shareBuckets lists the days from first to last, or their weeks once days
// get too thin to read, and where each day falls.
func shareBuckets(first, last string) (labels []string, index map[string]int, step string) {
	var days []string
	for day := first; day != "" && day <= last; day = nextDay(day) {
		days = append(days, day)
	}
	step = "day"
	if len(days) > weeklyBucketCutoverDays {
		step = "week"
	}
	labels, index = bucketDays(days)
	return labels, index, step
}

// modelShareTopN caps the share chart at top-7 models plus "other" (the
// categorical palette has eight tones, so 7 + other fills it).
const modelShareTopN = 7

// buildModelShare folds usage_by_day rows into session counts per model,
// keeps the top-N by volume, and normalizes each bucket to 100%.
func buildModelShare(rows []*prosav1.AnalyticsRow) modelShareView {
	first, last := "", ""
	for _, row := range rows {
		if len(row.Values) < 3 || strings.TrimSpace(row.Values[1]) == "" || parsePanelInt(row.Values[2]) <= 0 {
			continue
		}
		if day := row.Values[0]; first == "" || day < first {
			first = day
		}
		last = max(last, row.Values[0])
	}
	buckets, index, step := shareBuckets(first, last)
	if len(buckets) == 0 {
		return modelShareView{}
	}

	type key struct {
		bucket int
		model  string
	}
	counts := map[key]int64{}
	modelTotals := map[string]int64{}
	for _, row := range rows {
		if len(row.Values) < 3 {
			continue
		}
		model := strings.TrimSpace(row.Values[1])
		n := parsePanelInt(row.Values[2])
		if model == "" || n <= 0 {
			continue
		}
		counts[key{index[row.Values[0]], model}] += n
		modelTotals[model] += n
	}

	models := make([]string, 0, len(modelTotals))
	for m := range modelTotals {
		models = append(models, m)
	}
	sort.Slice(models, func(i, j int) bool {
		if modelTotals[models[i]] == modelTotals[models[j]] {
			return models[i] < models[j]
		}
		return modelTotals[models[i]] > modelTotals[models[j]]
	})
	top := models
	hasOther := false
	if len(models) > modelShareTopN {
		top = models[:modelShareTopN]
		hasOther = true
	}

	datasets := make([]charts.Dataset, 0, len(top)+1)
	legend := make([]shareLegendRow, 0, len(top)+1)
	addSeries := func(raw, name string, totals int64, values []float64) {
		legend = append(legend, shareLegendRow{
			ColorIdx: len(datasets),
			Model:    name,
			RawModel: raw,
			Sessions: formatPanelInt(totals),
		})
		datasets = append(datasets, charts.Dataset{Name: name, Values: values})
	}
	for _, m := range top {
		values := make([]float64, len(buckets))
		for i := range buckets {
			values[i] = float64(counts[key{i, m}])
		}
		addSeries(m, displayModel(m), modelTotals[m], values)
	}
	if hasOther {
		values := make([]float64, len(buckets))
		var otherTotal int64
		for _, m := range models[modelShareTopN:] {
			otherTotal += modelTotals[m]
			for i := range buckets {
				values[i] += float64(counts[key{i, m}])
			}
		}
		addSeries("other", "other", otherTotal, values)
	}

	// Each bucket adds up to 100%; empty ones stay at zero.
	for w := range buckets {
		var colTotal float64
		for _, d := range datasets {
			colTotal += d.Values[w]
		}
		if colTotal <= 0 {
			continue
		}
		for di := range datasets {
			datasets[di].Values[w] = datasets[di].Values[w] / colTotal * 100
		}
	}

	return modelShareView{
		Chart: charts.Spec{
			Type:        "bar",
			Labels:      buckets,
			Datasets:    datasets,
			Stacked:     true,
			ValueSuffix: "%",
			Height:      260,
		},
		Legend:     legend,
		StartLabel: buckets[0],
		EndLabel:   buckets[len(buckets)-1],
		Step:       step,
		HasData:    true,
	}
}

// punchcardCell is one (weekday, hour) slot of the punch card grid.
type punchcardCell struct {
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

	weekdays := []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}
	scale := newRelief(max)
	view := punchcardView{Total: total, Rows: make([]punchcardRow, 7), Scale: scale}
	for d := range grid {
		cells := make([]punchcardCell, 24)
		for h := range grid[d] {
			n := grid[d][h]
			cells[h] = punchcardCell{
				Count: n,
				Level: scale.level(n),
				Slot:  fmt.Sprintf("%s %02dh", weekdays[d], h),
				Label: fmt.Sprintf("%s %02dh: %s", weekdays[d], h, pluralize(n, "session", "sessions")),
			}
		}
		view.Rows[d] = punchcardRow{Label: weekdays[d], Cells: cells}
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
		if prev != "" && nextDay(prev) != d {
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

// nextDay advances a YYYY-MM-DD string by one calendar day.
func nextDay(day string) string {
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

// durationBuckets is the canonical bucket order; the server emits unordered pairs keyed by these labels.
var durationBuckets = []string{"<5m", "5-15m", "15-30m", "30-60m", "1-2h", ">2h"}

// buildDurations shapes the durations + duration_stats reports into the
// histogram card, keeping the canonical bucket order (not barsFromPairs, which sorts by count).
func buildDurations(bucketRows, statsRows []*prosav1.AnalyticsRow) durationsView {
	counts := map[string]int64{}
	var max, total int64
	for _, row := range bucketRows {
		if len(row.Values) < 2 {
			continue
		}
		n := parsePanelInt(row.Values[1])
		counts[row.Values[0]] = n
		total += n
		if n > max {
			max = n
		}
	}
	bars := make([]barRow, 0, len(durationBuckets))
	for _, bucket := range durationBuckets {
		n := counts[bucket]
		percent := 0
		if max > 0 && n > 0 {
			percent = int((n*100 + max - 1) / max)
			if percent < 3 {
				percent = 3
			}
		}
		bars = append(bars, barRow{Label: bucket, Count: formatPanelInt(n), Percent: percent})
	}

	stat := func(idx int) string {
		if len(statsRows) == 0 || len(statsRows[0].Values) <= idx {
			return "—"
		}
		s := parsePanelInt(statsRows[0].Values[idx])
		return render.HumanDuration(time.Duration(s) * time.Second)
	}
	return durationsView{
		Bars:    bars,
		Median:  stat(0),
		P90:     stat(1),
		Avg:     stat(2),
		Longest: stat(3),
		HasData: total > 0,
	}
}

// subagentPanelRow is one per-agent line of the subagents card.
type subagentPanelRow struct {
	Agent    template.HTML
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
	Rows    []sessionKindRow
	HasData bool
}

type sessionKindRow struct {
	Badge  template.HTML
	Count  string
	BarPct int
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
		view.Rows = append(view.Rows, sessionKindRow{
			Badge:  kindBadge(it.kind),
			Count:  formatPanelInt(it.n),
			BarPct: pct,
		})
	}
	view.HasData = len(view.Rows) > 0
	return view
}

func buildSubagents(rows []*prosav1.AnalyticsRow) subagentsView {
	view := subagentsView{}
	var parents, children, maxFan int64
	for _, row := range rows {
		if len(row.Values) < 4 {
			continue
		}
		p := parsePanelInt(row.Values[1])
		c := parsePanelInt(row.Values[2])
		f := parsePanelInt(row.Values[3])
		parents += p
		children += c
		maxFan = max(maxFan, f)
		view.Rows = append(view.Rows, subagentPanelRow{
			Agent:    agentBadge(row.Values[0]),
			Parents:  formatPanelInt(p),
			Children: formatPanelInt(c),
			MaxFan:   formatPanelInt(f),
		})
	}
	view.Parents = formatPanelInt(parents)
	view.Children = formatPanelInt(children)
	view.MaxFan = formatPanelInt(maxFan)
	view.HasData = len(view.Rows) > 0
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

// buildFanoutHistogram buckets subagent_parents rows by their child count,
// keeping the canonical bucket order (the buildDurations pattern).
func buildFanoutHistogram(parentRows []*prosav1.AnalyticsRow) fanoutView {
	counts := map[string]int64{}
	var max, total int64
	for _, row := range parentRows {
		if len(row.Values) < 5 {
			continue
		}
		c := parsePanelInt(row.Values[4])
		var bucket string
		switch {
		case c <= 0:
			continue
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
		bars = append(bars, barRow{Label: bucket, Count: formatPanelInt(n), Percent: percent})
	}
	return fanoutView{Bars: bars, HasData: total > 0}
}

// delegatorRow is one entry of the top-delegating-sessions list: a
// pre-rendered agent badge and project link, the start time, the child
// count, and a deep link into the session's transcript.
type delegatorRow struct {
	Agent    template.HTML
	Project  template.HTML
	When     string
	Children string
	URL      string
	ID       string
	Ref      sessionRef
}

// buildTopDelegators shapes the highest-fan-out subagent_parents rows (they
// arrive ordered by children desc) into the top-delegators list.
func buildTopDelegators(parentRows []*prosav1.AnalyticsRow, limit int) []delegatorRow {
	rows := clampRows(parentRows, limit)
	out := make([]delegatorRow, 0, len(rows))
	for _, row := range rows {
		if len(row.Values) < 5 {
			continue
		}
		out = append(out, delegatorRow{
			Agent:    agentBadge(row.Values[1]),
			Project:  projectLabel(projectDisplayFromLabel(row.Values[2])),
			When:     row.Values[0],
			Children: formatPanelInt(parsePanelInt(row.Values[4])),
			URL:      "/sessions?session=" + url.QueryEscape(row.Values[3]),
			ID:       row.Values[3],
		})
	}
	return out
}

// dayByModelView powers the "Across the day" card: sessions per local hour
// stacked by model, plus the token volume per hour, with a palette-matched
// legend and a peak summary for the subtitle.
type dayByModelView struct {
	SessionsChart charts.Spec
	TokensChart   charts.Spec
	Legend        []shareLegendRow
	PeakLabel     string
	BusiestModel  string
	TotalTokens   string
	HasData       bool
}

// buildDayByModel rotates the usage_by_hour report into the panel's local zone.
func buildDayByModel(rows []*prosav1.AnalyticsRow) dayByModelView {
	_, offsetSec := nowFn().In(time.Local).Zone()
	return buildDayByModelTZ(rows, offsetSec/3600)
}

// buildDayByModelTZ is buildDayByModel with the hour offset injected for
// tests. The rotation is whole-hour and DST-naive, same as the hour-of-day
// and punch card cards.
func buildDayByModelTZ(rows []*prosav1.AnalyticsRow, offsetHours int) dayByModelView {
	type key struct {
		hour  int
		model string
	}
	sessions := map[key]int64{}
	modelTotals := map[string]int64{}
	var tokens [24]int64
	var totalSessions, totalTokens int64
	for _, row := range rows {
		if len(row.Values) < 5 {
			continue
		}
		h := int(parsePanelInt(row.Values[0]))
		if h < 0 || h > 23 {
			continue
		}
		lh := ((h+offsetHours)%24 + 24) % 24
		model := strings.TrimSpace(row.Values[1])
		n := parsePanelInt(row.Values[2])
		if model != "" && n > 0 {
			sessions[key{lh, model}] += n
			modelTotals[model] += n
			totalSessions += n
		}
		tk := parsePanelInt(row.Values[4])
		tokens[lh] += tk
		totalTokens += tk
	}
	if totalSessions == 0 {
		return dayByModelView{}
	}

	models := make([]string, 0, len(modelTotals))
	for m := range modelTotals {
		models = append(models, m)
	}
	sort.Slice(models, func(i, j int) bool {
		if modelTotals[models[i]] == modelTotals[models[j]] {
			return models[i] < models[j]
		}
		return modelTotals[models[i]] > modelTotals[models[j]]
	})
	top := models
	hasOther := false
	if len(models) > modelShareTopN {
		top = models[:modelShareTopN]
		hasOther = true
	}

	labels := make([]string, 24)
	tokenValues := make([]float64, 24)
	peakHour := 0
	var peakVal int64
	for h := range 24 {
		labels[h] = fmt.Sprintf("%02dh", h)
		tokenValues[h] = float64(tokens[h])
		var hourTotal int64
		for _, m := range models {
			hourTotal += sessions[key{h, m}]
		}
		if hourTotal > peakVal {
			peakVal = hourTotal
			peakHour = h
		}
	}

	datasets := make([]charts.Dataset, 0, len(top)+1)
	legend := make([]shareLegendRow, 0, len(top)+1)
	addSeries := func(raw, name string, totals int64, values []float64) {
		legend = append(legend, shareLegendRow{
			ColorIdx: len(datasets),
			Model:    name,
			RawModel: raw,
			Sessions: formatPanelInt(totals),
		})
		datasets = append(datasets, charts.Dataset{Name: name, Values: values})
	}
	for _, m := range top {
		values := make([]float64, 24)
		for h := range 24 {
			values[h] = float64(sessions[key{h, m}])
		}
		addSeries(m, displayModel(m), modelTotals[m], values)
	}
	if hasOther {
		values := make([]float64, 24)
		var otherTotal int64
		for _, m := range models[modelShareTopN:] {
			otherTotal += modelTotals[m]
			for h := range 24 {
				values[h] += float64(sessions[key{h, m}])
			}
		}
		addSeries("other", "other", otherTotal, values)
	}

	return dayByModelView{
		SessionsChart: charts.Spec{
			Type:        "bar",
			Labels:      labels,
			Datasets:    datasets,
			Stacked:     true,
			ValueSuffix: " sessions",
			Height:      260,
		},
		TokensChart: charts.Spec{
			Type:        "line",
			Labels:      labels,
			Datasets:    []charts.Dataset{{Name: "tokens", Values: tokenValues}},
			RegionFill:  true,
			ValueSuffix: " tokens",
			Height:      160,
		},
		Legend:       legend,
		PeakLabel:    fmt.Sprintf("peak %02dh local", peakHour),
		BusiestModel: displayModel(top[0]),
		TotalTokens:  formatTokensCompact(totalTokens),
		HasData:      true,
	}
}
