package panel

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/panel/charts"
	"github.com/c3-oss/prosa/pkg/session"
)

// buildBarRows turns analytics rows whose first column is the label and
// second column is a count into bar rows (sorted desc, capped at limit),
// formatted with thousands separators. Shared machinery lives in
// barsFromPairs.
func buildBarRows(rows []*prosav1.AnalyticsRow, limit int) []barRow {
	labels := make([]string, 0, len(rows))
	counts := make([]int64, 0, len(rows))
	for _, row := range rows {
		if len(row.Values) < 2 {
			continue
		}
		labels = append(labels, row.Values[0])
		counts = append(counts, parsePanelInt(row.Values[1]))
	}
	return barsFromPairs(labels, counts, limit, formatPanelInt)
}

// barsFromPairs builds a sorted, capped bar leaderboard from parallel
// label/count slices, formatting each count with the given formatter. It is
// the shared core behind buildBarRows and the per-model
// token bars (whose counts live in a column other than 1, or want compact
// formatting). Empty labels and non-positive counts are dropped; each bar
// gets a minimum 3% width so a non-zero value is always visible.
func barsFromPairs(labels []string, counts []int64, limit int, format func(int64) string) []barRow {
	type parsed struct {
		label string
		count int64
	}
	xs := make([]parsed, 0, len(labels))
	var max int64
	for i, label := range labels {
		label = strings.TrimSpace(label)
		if label == "" || counts[i] <= 0 {
			continue
		}
		xs = append(xs, parsed{label: label, count: counts[i]})
		if counts[i] > max {
			max = counts[i]
		}
	}
	sort.SliceStable(xs, func(i, j int) bool {
		if xs[i].count == xs[j].count {
			return xs[i].label < xs[j].label
		}
		return xs[i].count > xs[j].count
	})
	if limit > 0 && len(xs) > limit {
		xs = xs[:limit]
	}
	out := make([]barRow, 0, len(xs))
	for _, x := range xs {
		percent := 0
		if max > 0 {
			percent = int((x.count*100 + max - 1) / max)
			if percent < 3 {
				percent = 3
			}
		}
		out = append(out, barRow{Name: x.label, Value: format(x.count), Percent: float64(percent)})
	}
	return out
}

// clampRows returns at most limit rows. Convenience for dashboard
// cards that surface "the last N" without bothering to compute a
// dedicated query.
func clampRows(rows []*prosav1.AnalyticsRow, limit int) []*prosav1.AnalyticsRow {
	if limit > 0 && len(rows) > limit {
		return rows[:limit]
	}
	return rows
}

type heatmapCell struct {
	Date   string
	Day    string // "Sat, 12 Dec 2026"
	First  bool   // the Tab key lands here
	Count  int64
	Level  int
	Blank  bool
	Agents []heatmapAgentSlice
}

// Label reads the cell out.
func (c heatmapCell) Label() string {
	parts := []string{c.Day + ": " + pluralize(c.Count, "session", "sessions")}
	for _, a := range c.Agents {
		parts = append(parts, displayAgent(a.Name)+" "+formatPanelInt(a.Count))
	}
	return commas(parts...)
}

// heatmapAgentSlice is one row of the per-day breakdown surfaced in
// the hover tooltip; the slice is sorted by Count desc.
type heatmapAgentSlice struct {
	Name  string
	Count int64
}

// heatmapView is the rendered heatmap: the flat cell stream (laid out
// column-by-column, 7 rows each), plus the axis labels the template
// needs to draw weekday rows and month headers, plus the summary.
type heatmapView struct {
	Cells    []heatmapCell
	Weekdays []string
	Months   []heatmapMonth
	Columns  int
	Total    int64
	Max      int64
	Scale    relief
}

// heatmapMonth is one band of the month axis. Span is the number of
// weekly columns this month covers in the current window; Label is the
// short month name, or empty when the band is too narrow to fit it
// without crashing into the next band.
type heatmapMonth struct {
	Label string
	Span  int
}

// buildHeatmap consumes per-(day, agent) rows and folds them into one
// cell per calendar day. Server emits (date, agent, sessions); days
// with zero sessions arrive as (date, "", 0). The Cells slice is laid
// out column-major (7 rows per column) for the GitHub-style grid.
func buildHeatmap(rows []*prosav1.AnalyticsRow) heatmapView {
	type dayBucket struct {
		date   string
		total  int64
		agents []heatmapAgentSlice
	}
	order := []string{}
	buckets := map[string]*dayBucket{}
	for _, row := range rows {
		if len(row.Values) == 0 {
			continue
		}
		date := row.Values[0]
		if date == "" {
			continue
		}
		b, ok := buckets[date]
		if !ok {
			b = &dayBucket{date: date}
			buckets[date] = b
			order = append(order, date)
		}
		if len(row.Values) < 3 {
			continue
		}
		agent := row.Values[1]
		n, _ := strconv.ParseInt(row.Values[2], 10, 64)
		if agent == "" || n == 0 {
			continue
		}
		b.total += n
		b.agents = append(b.agents, heatmapAgentSlice{Name: agent, Count: n})
	}

	var max, total int64
	for _, b := range buckets {
		if b.total > max {
			max = b.total
		}
		total += b.total
		sort.Slice(b.agents, func(i, j int) bool {
			if b.agents[i].Count == b.agents[j].Count {
				return b.agents[i].Name < b.agents[j].Name
			}
			return b.agents[i].Count > b.agents[j].Count
		})
	}

	view := heatmapView{
		Weekdays: calWeekdays,
		Total:    total,
		Max:      max,
		Scale:    newRelief(max),
	}

	var leadingBlanks int
	if len(order) > 0 {
		if t, err := time.Parse("2006-01-02", order[0]); err == nil {
			leadingBlanks = sinceMonday(t)
			for i := 0; i < leadingBlanks; i++ {
				view.Cells = append(view.Cells, heatmapCell{Blank: true})
			}
		}
	}
	for i, date := range order {
		b := buckets[date]
		day := date
		if t, err := time.Parse(time.DateOnly, date); err == nil {
			day = t.Format("Mon, 2 Jan 2006")
		}
		view.Cells = append(view.Cells, heatmapCell{
			Date:   date,
			Day:    day,
			First:  i == len(order)-1,
			Count:  b.total,
			Level:  view.Scale.level(b.total),
			Agents: b.agents,
		})
	}

	view.Columns = (len(view.Cells) + 6) / 7
	view.Months = monthBands(view.Cells, view.Columns)
	return view
}

// monthBands collapses adjacent columns of the same calendar month into
// one band so the template can render each month label with
// `grid-column: span N` instead of overflowing into the next month.
// Bands narrower than two columns drop their label (no room for "Apr"
// in 12 px) but still occupy their grid slot.
func monthBands(cells []heatmapCell, columns int) []heatmapMonth {
	bands := make([]heatmapMonth, 0, columns)
	var lastMonth time.Month
	for col := 0; col < columns; col++ {
		var t time.Time
		var found bool
		for row := 0; row < 7; row++ {
			idx := col*7 + row
			if idx >= len(cells) {
				break
			}
			c := cells[idx]
			if c.Blank || c.Date == "" {
				continue
			}
			parsed, err := time.Parse("2006-01-02", c.Date)
			if err != nil {
				continue
			}
			t = parsed
			found = true
			break
		}
		if !found {
			if len(bands) == 0 {
				bands = append(bands, heatmapMonth{Span: 1})
				continue
			}
			bands[len(bands)-1].Span++
			continue
		}
		if t.Month() != lastMonth {
			bands = append(bands, heatmapMonth{Label: t.Month().String()[:3], Span: 1})
			lastMonth = t.Month()
			continue
		}
		bands[len(bands)-1].Span++
	}
	for i := range bands {
		if bands[i].Span < 2 {
			bands[i].Label = ""
		}
	}
	return bands
}

type usagePanelRow struct {
	Agent     string
	Sessions  string
	Measured  string
	Total     string
	TotalFull string // exact token count, revealed on hover
	Input     string
	Output    string
	Cached    string
	Cost      string
	CostFull  string
	Percent   int
}

func buildUsage(rows []*prosav1.AnalyticsRow) ([]usagePanelRow, int64, float64, bool) {
	type parsedRow struct {
		values usagePanelRow
		total  int64
		cost   float64
		priced bool
	}
	// Agents with zero total tokens are hidden: Cursor (and any other
	// source that doesn't record per-message token usage on disk) would
	// otherwise show as a perpetual "n/a" row. The user only wants the
	// panel to surface agents where at least one session was measured.
	parsed := make([]parsedRow, 0, len(rows))
	var maxTotal int64
	for _, row := range rows {
		if len(row.Values) < 8 {
			continue
		}
		total := parsePanelInt(row.Values[3])
		if total == 0 {
			continue
		}
		if total > maxTotal {
			maxTotal = total
		}
		summary := reportCost(row.Values, 7, total)
		var costFloat float64
		priced := summary.USD != nil
		if priced {
			costFloat = *summary.USD
		}

		parsed = append(parsed, parsedRow{
			total:  total,
			cost:   costFloat,
			priced: priced,
			values: usagePanelRow{
				Agent:     row.Values[0],
				Sessions:  formatPanelInt(parsePanelInt(row.Values[1])),
				Measured:  formatPanelInt(parsePanelInt(row.Values[2])),
				Total:     formatTokensCompact(total),
				TotalFull: formatPanelInt(total),
				Input:     formatTokensCompact(parsePanelInt(row.Values[4])),
				Output:    formatTokensCompact(parsePanelInt(row.Values[5])),
				Cached:    formatTokensCompact(parsePanelInt(row.Values[6])),
				Cost:      spendLabel(summary),
				CostFull:  costSummaryLabel(summary),
			},
		})
	}

	out := make([]usagePanelRow, 0, len(parsed))
	var totalTokens int64
	var totalCost float64
	priced := false
	for _, row := range parsed {
		percent := 0
		if maxTotal > 0 && row.total > 0 {
			percent = int((row.total*100 + maxTotal - 1) / maxTotal)
			if percent < 3 {
				percent = 3
			}
		}
		row.values.Percent = percent
		totalTokens += row.total
		if row.priced {
			totalCost += row.cost
			priced = true
		}
		out = append(out, row.values)
	}
	return out, totalTokens, totalCost, priced
}

// modelBoardRow is one row of the Home "Models" leaderboard: a palette index
// for the dot, the model name, its formatted sessions/tokens/cost, and the
// session count as a percentage of the busiest model so the row draws a bar.
type modelBoardRow struct {
	Class      string // chart color
	Model      string
	ModelRaw   string // exact model id, revealed on hover
	Sessions   string
	Tokens     string
	TokensFull string // exact token count, revealed on hover
	Cost       string
	CostFull   string
	Percent    float64
}

// buildModelBoard lists every model, most sessions first. A session counts
// for its main model; tokens and spend, from the usage_by_model report, count
// every model that ran in it.
func buildModelBoard(facts []*fact, usage []*prosav1.AnalyticsRow) []modelBoardRow {
	names, groups := splitFacts(facts, factModel)
	type used struct {
		tokens int64
		cost   session.CostSummary
	}
	by := map[string]used{}
	for _, row := range usage {
		if len(row.Values) < 6 || strings.TrimSpace(row.Values[0]) == "" {
			continue
		}
		name, tokens := strings.TrimSpace(row.Values[0]), parsePanelInt(row.Values[2])
		by[name] = used{tokens, reportCost(row.Values, 5, tokens)}
	}
	ranked := len(names)
	for name := range by {
		if groups[name] == nil {
			names = append(names, name)
		}
	}
	sort.Slice(names[ranked:], func(i, j int) bool {
		a, b := names[ranked+i], names[ranked+j]
		if by[a].tokens != by[b].tokens {
			return by[a].tokens > by[b].tokens
		}
		return a < b
	})
	colors := modelColors(names[:ranked])
	board := make([]modelBoardRow, 0, len(names))
	for _, name := range names {
		n, u := int64(len(groups[name])), by[name]
		board = append(board, modelBoardRow{
			Model: displayModel(name), ModelRaw: name, Class: colors.of(displayModel(name)),
			Sessions: formatPanelInt(n), Percent: percentOf(n, int64(len(groups[names[0]]))),
			Tokens: formatTokensCompact(u.tokens), TokensFull: formatPanelInt(u.tokens),
			Cost: spendLabel(u.cost), CostFull: costSummaryLabel(u.cost),
		})
	}
	return board
}

// hourChartView is the "activity by hour" card: the area chart spec plus a
// peak-hour label for the card subtitle.
type hourChartView struct {
	Chart     charts.Spec
	PeakLabel string
}

// buildHourChartTZ is buildHourChart with the local hour offset injected, so
// the rotation is unit-testable without mutating the process timezone.
func buildHourChartTZ(rows []*prosav1.AnalyticsRow, offsetHours int) hourChartView {
	var utc [24]int64
	for _, row := range rows {
		if len(row.Values) < 2 {
			continue
		}
		h := int(parsePanelInt(row.Values[0]))
		if h < 0 || h > 23 {
			continue
		}
		utc[h] += parsePanelInt(row.Values[1])
	}
	var local [24]int64
	var total int64
	for h := range 24 {
		lh := ((h+offsetHours)%24 + 24) % 24
		local[lh] += utc[h]
		total += utc[h]
	}
	labels := make([]string, 24)
	values := make([]float64, 24)
	peakHour := 0
	var peakVal int64
	for h := range 24 {
		labels[h] = fmt.Sprintf("%02dh", h)
		values[h] = float64(local[h])
		if local[h] > peakVal {
			peakVal = local[h]
			peakHour = h
		}
	}
	peakLabel := "no activity"
	if total > 0 {
		peakLabel = fmt.Sprintf("peak %02dh local", peakHour)
	}
	return hourChartView{
		Chart: charts.Spec{
			Type:        "line",
			Labels:      labels,
			Datasets:    []charts.Dataset{{Name: "sessions", Values: values}},
			RegionFill:  true,
			ValueSuffix: " sessions",
			Height:      240,
		},
		PeakLabel: peakLabel,
	}
}

// issuesView powers the Issues section: an error-rate indicator, the top
// error-prone model, an errors-per-model leaderboard, and the recent flagged
// sessions. All built from the heuristic error reports — honestly a content
// heuristic, not structured failures.
type issuesView struct {
	Flagged      int64
	Rate         string
	TopModel     string
	TopModelRaw  string // exact model id, revealed on hover
	PerModelBars []barRow
	Recent       []sessionLine
}

// buildIssues derives the Issues section from errors_by_model (the full
// per-model flagged counts) and errors (the recent-rows list), plus the total
// session count for the rate.
func buildIssues(errModelRows, errRows []*prosav1.AnalyticsRow, totalSessions int64) issuesView {
	flagged := flaggedTotal(errModelRows)
	var topCount int64
	topModel := ""
	for _, row := range errModelRows {
		if len(row.Values) < 2 {
			continue
		}
		if c := parsePanelInt(row.Values[1]); c > topCount {
			topCount = c
			topModel = strings.TrimSpace(row.Values[0])
		}
	}
	rate := "0%"
	if totalSessions > 0 {
		rate = fmt.Sprintf("%.0f%%", errorRatePct(flagged, totalSessions))
	}
	rawTopModel := topModel
	if topModel == "" {
		topModel = "—"
	} else {
		topModel = displayModel(topModel)
	}
	recentRows := clampRows(errRows, 8)
	recent := make([]sessionLine, 0, len(recentRows))
	for _, row := range recentRows {
		if len(row.Values) < 4 {
			continue
		}
		id := strings.TrimSpace(row.Values[3])
		recent = append(recent, reportLine(id, row.Values[1], row.Values[2], row.Values[0]))
	}
	perModelBars := buildBarRows(errModelRows, 8)
	for i := range perModelBars {
		perModelBars[i].Name = displayModel(perModelBars[i].Name)
	}
	return issuesView{
		Flagged:      flagged,
		Rate:         rate,
		TopModel:     topModel,
		TopModelRaw:  rawTopModel,
		PerModelBars: perModelBars,
		Recent:       recent,
	}
}

// flaggedTotal sums the per-model flagged-session counts of an errors_by_model report.
func flaggedTotal(rows []*prosav1.AnalyticsRow) int64 {
	var flagged int64
	for _, row := range rows {
		if len(row.Values) < 2 {
			continue
		}
		flagged += parsePanelInt(row.Values[1])
	}
	return flagged
}

// errorRatePct is the error-rate percentage (0..100); zero sessions yield zero.
func errorRatePct(flagged, totalSessions int64) float64 {
	if totalSessions <= 0 {
		return 0
	}
	return float64(flagged) / float64(totalSessions) * 100
}

// kpiDelta is the movement badge beside a KPI value.
type kpiDelta struct {
	Text string // "+12%", "-8%", "0%", "new"
	Dir  string // "up" | "down" | "flat"
	Tone string // "good" | "bad" | "muted"
}

// deltaTone says how to read a KPI's movement direction.
type deltaTone int

const (
	deltaUpGood  deltaTone = iota // more is better (sessions, tokens, …)
	deltaUpBad                    // more is worse (error rate)
	deltaNeutral                  // informational (est. spend)
)

// buildKPIDelta compares a KPI against the previous window. Nil when both
// windows are zero; "new" when the metric only exists in the current window.
func buildKPIDelta(curr, prev float64, tone deltaTone) *kpiDelta {
	if curr == 0 && prev == 0 {
		return nil
	}
	d := &kpiDelta{}
	if prev == 0 {
		d.Text = "new"
		d.Dir = "up"
	} else {
		pct := int(math.Round((curr - prev) / prev * 100))
		d.Text = fmt.Sprintf("%+d%%", pct)
		switch {
		case pct > 0:
			d.Dir = "up"
		case pct < 0:
			d.Dir = "down"
		default:
			d.Dir = "flat"
		}
	}
	switch {
	case tone == deltaNeutral || d.Dir == "flat":
		d.Tone = "muted"
	case (d.Dir == "up") == (tone == deltaUpGood):
		d.Tone = "good"
	default:
		d.Tone = "bad"
	}
	return d
}
