package panel

import (
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/panel/charts"
)

// sessionRef is the readable side of a session listed by a report.
type sessionRef struct {
	Title  string
	Place  string
	Land   string
	Ago    string
	Exists bool
}

func (x *sessionIndex) ref(id string, fam *families) sessionRef {
	f := x.byID(id)
	if f == nil {
		return sessionRef{}
	}
	title, _ := promptTitle(f.Prompt)
	return sessionRef{Title: title, Place: f.Place.Name, Land: fam.land(*f.Place), Ago: relativeTime(f.Start), Exists: true}
}

func (s *insightsScope) timeline() timeline { return newTimeline(s.facts, s.since, s.until) }

type timeView struct {
	Text                   []textPart
	Punchcard              punchcardView
	Schedule               scheduleView
	Hours                  charts.Spec
	PeakHour, PeakSessions string
	Heatmap                heatmapView
	Streaks                streaksView
	Durations              durationsView
}

func (s *insightsScope) timeTopic() timeView {
	punch, grid := buildPunchcardTZ(slotRows(s.facts), 0)
	hours := buildHourChartTZ(hourRows(grid), 0)
	hours.Chart.Type, hours.Chart.RegionFill, hours.Chart.Height = "bar", false, 130
	peak := 0
	for h, n := range hours.Chart.Datasets[0].Values {
		if n > hours.Chart.Datasets[0].Values[peak] {
			peak = h
		}
	}

	since := s.since
	if s.last == "all" && len(s.facts) > 0 {
		since = s.facts[len(s.facts)-1].Start
	}
	year := dayRows(s.year, heatmapStart(s.now), s.until)
	return timeView{
		Text: timeSentence(grid), Punchcard: punch, Schedule: buildScheduleKPIs(grid),
		Hours: hours.Chart, PeakHour: hours.Chart.Labels[peak],
		PeakSessions: pluralize(int64(hours.Chart.Datasets[0].Values[peak]), "session", "sessions"),
		Heatmap:      buildHeatmap(year),
		Streaks:      buildStreaks(year, dayRows(s.facts, since, s.until), s.now.In(time.Local)),
		Durations:    buildDurations(s.reports.durations.GetRows(), s.reports.durationStats.GetRows()),
	}
}

type spendView struct {
	Text        []textPart
	Step, Note  string
	Spend       charts.Spec
	SpendTotal  string
	SpendDelta  *kpiDelta
	Unpriced    string // tokens left out of the spend
	Tokens      charts.Spec
	TokensTotal string
	TokensFull  string
	TokensDelta *kpiDelta
	Cached      string // share of the tokens read from cache
	Agents      []usagePanelRow
}

func (s *insightsScope) spendTopic() spendView {
	tl := s.timeline()
	line := func(name, measure string, height int) charts.Spec {
		return charts.Spec{
			Type: "line", Labels: tl.labels, RegionFill: true, Height: height,
			Datasets: []charts.Dataset{{Name: name, Values: tl.values(s.facts, measure)}},
		}
	}
	usage, _ := sumUsage(s.facts)
	v := spendView{
		Text: spendSentence(s.total, spendByDay(s.facts)), Step: "per " + tl.step, Note: tl.note,
		Spend: line("spend", measureSpend, 260), SpendTotal: costSummaryLabel(s.total.Cost),
		Tokens: line("tokens", measureTokens, 160), TokensTotal: formatTokensCompact(s.total.Tokens),
		TokensFull: formatPanelInt(s.total.Tokens),
		Cached:     formatShare(float64(usage.CachedTokens), float64(usage.TotalTokens)),
	}
	v.Spend.ValuePrefix, v.Tokens.ValueSuffix = "$", " tokens"
	if n := s.total.Cost.UnpricedTokens; n > 0 {
		v.Unpriced = formatTokensCompact(n)
	}
	if len(s.prev) > 0 {
		v.SpendDelta = buildKPIDelta(s.total.usd(), s.before.usd(), deltaNeutral)
		v.TokensDelta = buildKPIDelta(float64(s.total.Tokens), float64(s.before.Tokens), deltaNeutral)
	}
	v.Agents, _, _, _ = buildUsage(usageRowsByAgent(s.facts))
	return v
}

type modelsView struct {
	Text  []textPart
	Note  string
	Share modelShareView
	Board []modelBoardRow
	Day   dayByModelView
}

func (s *insightsScope) modelsTopic() modelsView {
	byModel := s.reports.usageByModel.GetRows()
	colors := modelColors(byModel)
	v := modelsView{
		Note: s.note, Share: buildModelShare(s.reports.usageByDay.GetRows()),
		Board: buildModelBoard(byModel, 0), Day: buildDayByModel(s.reports.usageByHour.GetRows()),
	}
	spend := map[string]float64{}
	for _, row := range byModel {
		if len(row.Values) < 6 {
			continue
		}
		if cost := reportCost(row.Values, 5, 0); cost.USD != nil {
			spend[strings.TrimSpace(row.Values[0])] = *cost.USD
		}
	}
	for i := range v.Board {
		v.Board[i].Class = colors.of(v.Board[i].Model)
	}
	v.Text = modelSentence(modelUses(s.facts, spend))
	colors.paint(&v.Share.Chart, v.Share.Legend)
	v.Share.Chart.Height = 300
	colors.paint(&v.Day.SessionsChart, v.Day.Legend)
	for i := range v.Day.Legend {
		v.Day.Legend[i].Sessions = ""
	}
	return v
}

type toolsView struct {
	Text       []textPart
	Step, Note string
	Total      int64
	Trend      charts.Spec
	Legend     []shareLegendRow
	Tools      []barRow
	Kinds      sessionKindsView
}

func (s *insightsScope) toolsTopic() toolsView {
	tl := s.timeline()
	trend, legend, counts := agentTrend(s.facts, tl)
	tools := buildBarRows(s.reports.tools.GetRows(), 12)
	return toolsView{
		Text: toolSentence(legend, counts, tools), Step: "per " + tl.step, Note: tl.note, Total: s.total.Sessions,
		Trend: trend, Legend: legend, Tools: tools, Kinds: buildSessionKinds(s.reports.kinds.GetRows()),
	}
}

type delegationView struct {
	Text       []textPart
	Step, Note string
	Children   int64
	Trend      charts.Spec
	Share      string
	Spend      string
	Parents    subagentsView
	Fanout     fanoutView
	Top        []delegatorRow
}

func (s *insightsScope) delegationTopic() delegationView {
	tl := s.timeline()
	sub := subagentFacts(s.facts)
	parents := s.reports.subagentParents.GetRows()
	v := delegationView{
		Text: s.delegationText(), Step: "Per " + tl.step, Note: tl.note, Children: int64(len(sub)),
		Trend: delegationTrend(s.facts, tl), Share: formatShare(delegatedShare(s.facts), 1),
		Spend: costSummaryLabel(sumFacts(sub).Cost), Parents: buildSubagents(s.reports.subagents.GetRows()),
		Fanout: buildFanoutHistogram(parents), Top: buildTopDelegators(parents, 8),
	}
	for i := range v.Top {
		v.Top[i].Ref = s.index.ref(v.Top[i].ID, s.fam)
	}
	return v
}

func (s *insightsScope) delegationText() []textPart {
	before := -1.0
	if s.before.Tokens > 0 {
		before = delegatedShare(s.prev)
	}
	return delegationSentence(int64(len(subagentFacts(s.facts))), delegatedShare(s.facts), before, s.last)
}

type issuesTopicView struct {
	issuesView
	Text     []textPart
	Models   []flaggedModel
	Delta    *kpiDelta
	Before   string
	Sessions string
}

// flaggedModel is one model's flagged sessions, as a count and as a share of
// the sessions it ran.
type flaggedModel struct {
	barRow
	Rate string
}

func (s *insightsScope) issuesTopic() issuesTopicView {
	byModel := s.reports.errorsByModel.GetRows()
	v := issuesTopicView{
		issuesView: buildIssues(byModel, s.reports.errors.GetRows(), s.total.Sessions),
		Models:     flaggedModels(s.facts, s.reports.errorsByModel.GetRows(), 10),
		Before:     windowBefore(s.last), Sessions: formatPanelInt(s.total.Sessions),
	}
	v.Text = issueSentence(v.issuesView, s.total.Sessions)
	// Zero means the server kept no text from back then, not a clean window.
	if before := flaggedTotal(s.reports.prevErrors.GetRows()); before > 0 {
		v.Delta = buildKPIDelta(float64(v.Flagged), float64(before), deltaUpBad)
	}
	for i := range v.Recent {
		v.Recent[i].Ref = s.index.ref(v.Recent[i].ID, s.fam)
	}
	return v
}

// delegationTrend is that share for each step of the timeline.
func delegationTrend(facts []*fact, tl timeline) charts.Spec {
	part, whole := tl.values(subagentFacts(facts), measureTokens), tl.values(facts, measureTokens)
	for i, all := range whole {
		if all > 0 {
			part[i] = part[i] / all * 100
		}
	}
	return charts.Spec{
		Type: "bar", Labels: tl.labels, ValueSuffix: "%", Height: 280,
		Datasets: []charts.Dataset{{Name: "delegated", Values: part}},
	}
}

// agentTrend stacks sessions over time by agent. Counts follow the legend.
func agentTrend(facts []*fact, tl timeline) (spec charts.Spec, legend []shareLegendRow, counts []int64) {
	names, groups := splitFacts(facts, factAgent)
	spec = charts.Spec{Type: "bar", Labels: tl.labels, Stacked: true, ValueSuffix: " sessions", Height: 280}
	for _, name := range names {
		n := int64(len(groups[name]))
		spec.Datasets = append(spec.Datasets, charts.Dataset{Name: name, Values: tl.values(groups[name], measureSessions)})
		legend = append(legend, shareLegendRow{Model: name, Sessions: formatPanelInt(n)})
		counts = append(counts, n)
	}
	paintAgents(&spec, legend)
	return spec, legend, counts
}
