package panel

import (
	"cmp"
	"encoding/json"
	"math"
	"slices"
	"sort"
	"strings"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/charts"
	"github.com/c3-oss/prosa/pkg/session"
)

// buildBarRows turns analytics rows whose first column is the label and
// second column is a count into bar rows, sorted desc and capped at limit.
// Each bar gets a minimum width so a small value is always visible.
func buildBarRows(l *i18n.Locale, rows []*prosav1.AnalyticsRow, limit int) []barRow {
	type parsed struct {
		label string
		count int64
	}
	xs := make([]parsed, 0, len(rows))
	var max int64
	for _, row := range rows {
		if len(row.Values) < 2 {
			continue
		}
		one := parsed{strings.TrimSpace(row.Values[0]), parsePanelInt(row.Values[1])}
		if one.label == "" || one.count <= 0 {
			continue
		}
		xs = append(xs, one)
		if one.count > max {
			max = one.count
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
		out = append(out, barRow{Name: x.label, Value: l.Int(x.count), Count: x.count, Percent: float64(percent)})
	}
	return out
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

	// The exact amounts, to sort by.
	TotalN, InputN, OutputN, CachedN int64
	CostN                            string
}

func buildUsage(l *i18n.Locale, rows []*prosav1.AnalyticsRow) ([]usagePanelRow, int64, float64, bool) {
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
				Sessions:  l.Int(parsePanelInt(row.Values[1])),
				Measured:  l.Int(parsePanelInt(row.Values[2])),
				Total:     l.Compact(total),
				TotalFull: l.Int(total),
				Input:     l.Compact(parsePanelInt(row.Values[4])),
				Output:    l.Compact(parsePanelInt(row.Values[5])),
				Cached:    l.Compact(parsePanelInt(row.Values[6])),
				Cost:      spendLabel(l, summary),
				CostFull:  costSummaryLabel(l, summary),
				TotalN:    total,
				InputN:    parsePanelInt(row.Values[4]),
				OutputN:   parsePanelInt(row.Values[5]),
				CachedN:   parsePanelInt(row.Values[6]),
				CostN:     exactCost(summary),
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
	TokensN    int64  // to sort by
	CostN      string // to sort by
}

// buildModelBoard lists every model, most sessions first. A session counts
// for its main model; tokens and spend, from the usage_by_model report, count
// every model that ran in it.
func buildModelBoard(l *i18n.Locale, facts []*fact, usage []*prosav1.AnalyticsRow) []modelBoardRow {
	names, groups := splitFacts(facts, factModel)
	type used struct {
		tokens int64
		cost   session.CostSummary
	}
	by := map[string]used{}
	for _, row := range usage {
		if len(row.Values) < 6 {
			continue
		}
		name, tokens := firstNonEmpty(row.Values[0], noModel), parsePanelInt(row.Values[2])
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
	colors := modelColors(l, names[:ranked])
	board := make([]modelBoardRow, 0, len(names))
	for _, name := range names {
		n, u := int64(len(groups[name])), by[name]
		board = append(board, modelBoardRow{
			Model: displayModel(l, name), ModelRaw: name, Class: colors.of(displayModel(l, name)),
			Sessions: l.Int(n), Percent: percentOf(n, int64(len(groups[names[0]]))),
			Tokens: l.Compact(u.tokens), TokensFull: l.Int(u.tokens),
			Cost: spendLabel(l, u.cost), CostFull: costSummaryLabel(l, u.cost),
			TokensN: u.tokens, CostN: exactCost(u.cost),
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
func buildHourChartTZ(l *i18n.Locale, rows []*prosav1.AnalyticsRow, offsetHours int) hourChartView {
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
		labels[h] = l.HourOf(h)
		values[h] = float64(local[h])
		if local[h] > peakVal {
			peakVal = local[h]
			peakHour = h
		}
	}
	peakLabel := l.T("no activity")
	if total > 0 {
		peakLabel = l.T("peak {hour}", "hour", l.HourOf(peakHour))
	}
	return hourChartView{
		Chart: charts.Spec{
			Type:       "line",
			Lang:       l,
			Labels:     labels,
			Datasets:   []charts.Dataset{{Name: l.T("sessions // a series in a chart"), Values: values}},
			RegionFill: true,
			Height:     240,
		},
		PeakLabel: peakLabel,
	}
}

// issuesView powers the Issues section: an error-rate indicator, the top
// error-prone model, an errors-per-model leaderboard, and the recent flagged
// sessions. All built from the heuristic error report — honestly a content
// heuristic, not structured failures.
type issuesView struct {
	Flagged      int64
	Rate         string
	TopModel     string
	TopModelRaw  string // exact model id, revealed on hover
	PerModelBars []barRow
}

// buildIssues derives the Issues section from error_rates (the per-model
// flagged counts and latest sessions), plus the total session count for the
// rate.
func buildIssues(l *i18n.Locale, errModelRows []*prosav1.AnalyticsRow, totalSessions int64) issuesView {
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
	rate := l.Percent(errorRatePct(flagged, totalSessions), 0)
	rawTopModel := topModel
	if topModel == "" {
		topModel = "—"
	} else {
		topModel = displayModel(l, topModel)
	}
	perModelBars := buildBarRows(l, errModelRows, 8)
	for i := range perModelBars {
		perModelBars[i].Name = displayModel(l, perModelBars[i].Name)
	}
	return issuesView{
		Flagged:      flagged,
		Rate:         rate,
		TopModel:     topModel,
		TopModelRaw:  rawTopModel,
		PerModelBars: perModelBars,
	}
}

const recentFlagged = 8

// flaggedLines are the latest flagged sessions of each model.
func flaggedLines(l *i18n.Locale, rows []*prosav1.AnalyticsRow) (out []sessionLine) {
	for _, row := range rows {
		var latest [][4]string
		if len(row.Values) < 5 || json.Unmarshal([]byte(row.Values[4]), &latest) != nil {
			continue
		}
		for _, one := range latest {
			out = append(out, reportLine(l, one[3], one[1], one[2], one[0]))
		}
	}
	return out
}

func latestLines(lines []sessionLine, limit int) []sessionLine {
	slices.SortFunc(lines, func(a, b sessionLine) int { return cmp.Or(b.at.Compare(a.at), cmp.Compare(a.ID, b.ID)) })
	return lines[:min(limit, len(lines))]
}

// flaggedTotal sums the per-model flagged-session counts of an error_rates report.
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
func buildKPIDelta(l *i18n.Locale, curr, prev float64, tone deltaTone) *kpiDelta {
	if curr == 0 && prev == 0 {
		return nil
	}
	d := &kpiDelta{}
	if prev == 0 {
		d.Text = l.T("new // nothing before to compare with")
		d.Dir = "up"
	} else {
		pct := int(math.Round((curr - prev) / prev * 100))
		if d.Text = l.Change(pct); pct == 0 {
			d.Text = l.T("about the same // as before")
		}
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
