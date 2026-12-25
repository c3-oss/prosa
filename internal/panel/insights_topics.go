package panel

import (
	"cmp"
	"html/template"
	"net/url"
	"slices"
	"strings"
	"time"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/charts"
)

// reportLine is a session as a report names it.
func reportLine(l *i18n.Locale, id, agent, project, started string) sessionLine {
	id = strings.TrimSpace(id)
	at := placeOf(project)
	name := at.label(l)
	if at.Repo {
		name = projectDisplayFromLabel(project).Label
	}
	s := sessionLine{
		ID: id, URL: "/sessions?session=" + url.QueryEscape(id),
		When: started, Place: name, Agent: displayAgent(agent), Mark: agentMark(agent),
	}
	if at, err := time.Parse(time.RFC3339, started); err == nil {
		s.at, s.When, s.WhenFull = at, dayTime(l, at), stamp(l, at)
	}
	return s
}

func (s *insightsScope) line(f *fact, url string) sessionLine {
	return newSessionLine(s.l, f, url).inPlace(s.l, f.Place.label(s.l), s.fam.land(*f.Place))
}

// delegators are the sessions that used subagents, those with the most first.
func (s *insightsScope) delegators() []*fact {
	out := slices.DeleteFunc(standing(s.facts, s.held.up), func(f *fact) bool { return f.Subs.Count == 0 })
	slices.SortStableFunc(out, func(a, b *fact) int { return cmp.Compare(b.Subs.Count, a.Subs.Count) })
	return out
}

func (s *insightsScope) topDelegators(limit int) []sessionLine {
	top := s.delegators()
	out := make([]sessionLine, 0, limit)
	for _, f := range top[:min(limit, len(top))] {
		out = append(out, s.line(f, withQuery("/sessions", url.Values{"session": {f.ID}}, "who", s.viewer.who())))
	}
	return out
}

func (s *insightsScope) timeline() timeline { return newTimeline(s.l, s.facts, s.since, s.until) }

type timeView struct {
	Text                   template.HTML
	Punchcard              punchcardView
	ScaleKey               []reliefKey
	Schedule               scheduleView
	Hours                  charts.Spec
	PeakHour, PeakSessions string
	Active, ActiveNote     string
	Durations              durationsView
}

func (s *insightsScope) timeTopic() timeView {
	l := s.l
	punch, grid := buildPunchcardTZ(l, slotRows(s.facts), 0)
	hours := buildHourChartTZ(l, hourRows(grid), 0)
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
	active, note := activeDays(l, dayRows(s.facts, since, s.until))
	return timeView{
		Text: timeSentence(l, grid), Punchcard: punch, ScaleKey: punch.Scale.Legend(l), Schedule: buildScheduleKPIs(l, grid),
		Hours: hours.Chart, PeakHour: hours.Chart.Labels[peak],
		PeakSessions: l.N(int64(hours.Chart.Datasets[0].Values[peak]), "{n} session|{n} sessions"),
		Active:       active, ActiveNote: note,
		Durations: buildDurations(l, s.facts),
	}
}

type spendView struct {
	Text        template.HTML
	Step, Note  string
	Spend       charts.Spec
	SpendTotal  string
	SpendNote   string
	SpendFull   string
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
	l, tl := s.l, s.timeline()
	line := func(name, measure string, unit charts.Unit, height int) charts.Spec {
		return charts.Spec{
			Type: "line", Lang: l, Labels: tl.labels, Unit: unit, RegionFill: true, Height: height,
			Datasets: []charts.Dataset{{Name: name, Values: tl.values(s.facts, measure)}},
		}
	}
	usage, _ := sumUsage(s.facts)
	spend, note := spendFigure(l, s.total)
	v := spendView{
		Text: spendSentence(l, s.total, spendByDay(s.facts)), Step: tl.per(), Note: tl.note,
		Spend: line(l.T("spend // a series in a chart"), measureSpend, charts.Dollars, 260), SpendTotal: spend, SpendNote: note, SpendFull: costSummaryLabel(l, s.total.Cost),
		Tokens: line(l.T("tokens // a series in a chart"), measureTokens, charts.Tokens, 160), TokensTotal: l.Compact(s.total.Tokens),
		TokensFull: l.Int(s.total.Tokens),
		Cached:     l.Share(float64(usage.CachedTokens), float64(usage.TotalTokens)),
	}
	if n := s.total.Cost.UnpricedTokens; n > 0 {
		v.Unpriced = l.Compact(n)
	}
	if len(s.prev) > 0 {
		v.SpendDelta = measureDelta(l, measureSpend, s.total.usd(), s.before.usd())
		v.TokensDelta = measureDelta(l, measureTokens, float64(s.total.Tokens), float64(s.before.Tokens))
	}
	v.Agents, _, _, _ = buildUsage(l, usageRowsByAgent(s.facts))
	return v
}

type modelsView struct {
	Text  template.HTML
	Step  string
	Note  string
	Share modelShareView
	Board []modelBoardRow
	Day   dayByModelView
}

func (s *insightsScope) modelsTopic() modelsView {
	l, tl := s.l, s.timeline()
	usage := s.reports.usageByModel.GetRows()
	spend := map[string]float64{}
	for _, row := range usage {
		if len(row.Values) < 6 {
			continue
		}
		if cost := reportCost(row.Values, 5, 0); cost.USD != nil {
			spend[firstNonEmpty(row.Values[0], noModel)] = *cost.USD
		}
	}
	return modelsView{
		Text: modelSentence(l, modelUses(l, s.facts, spend)), Step: tl.per(), Note: tl.note,
		Share: buildModelShare(l, s.facts, tl), Board: buildModelBoard(l, s.facts, usage), Day: buildDayByModel(l, s.facts),
	}
}

type toolsView struct {
	Text       template.HTML
	Step, Note string
	Total      int64
	Trend      charts.Spec
	Legend     []legendRow
	Tools      []barRow
	Kinds      sessionKindsView

	ToolsNote, KindsNote string // what is listed
	NoTools, NoKinds     string // why there are none
}

func (s *insightsScope) toolsTopic() toolsView {
	l, tl := s.l, s.timeline()
	trend, legend, total := agentTrend(l, s.facts, tl, len(s.facts))
	tools := buildBarRows(l, s.reports.tools.GetRows(), 12)
	return toolsView{
		Text: toolSentence(l, s.facts, tools), Step: tl.per(), Note: tl.note, Total: total,
		Trend: trend, Legend: legend, Tools: tools, Kinds: buildSessionKinds(l, s.reports.kinds.GetRows()),
		ToolsNote: readOnly(l, s.facts, mostUsed), KindsNote: readOnly(l, s.facts, specialKinds), NoTools: notShown(l, s.facts, noToolCalls), NoKinds: notShown(l, s.facts, noKinds),
	}
}

type delegationView struct {
	Text       template.HTML
	Step, Note string
	Children   int64
	Outside    string // subagents of sessions that are not here
	Trend      charts.Spec
	Share      string
	Spend      string
	SpendNote  string
	SpendFull  string
	Parents    subagentsView
	Fanout     fanoutView
	Top        []sessionLine
}

func (s *insightsScope) delegationTopic() delegationView {
	l, tl := s.l, s.timeline()
	sub := subagentFacts(s.facts)
	delegators := s.delegators()
	total := sumFacts(sub)
	spend, note := spendFigure(l, total)
	v := delegationView{
		Text: s.delegationText(), Step: tl.per(), Note: tl.note, Children: int64(len(sub)),
		Trend: delegationTrend(l, s.facts, tl), Share: l.Share(delegatedShare(s.facts), 1),
		Spend: spend, SpendNote: note, SpendFull: costSummaryLabel(l, total.Cost), Parents: buildSubagents(l, delegators),
		Fanout: buildFanoutHistogram(l, delegators), Top: s.topDelegators(8),
	}
	outside := int64(len(sub))
	for _, f := range delegators {
		outside -= f.Subs.Count
	}
	if outside > 0 {
		v.Outside = l.N(outside, "{n} more subagent was started by a session outside this selection.|{n} more subagents were started by sessions outside this selection.")
	}
	return v
}

func (s *insightsScope) delegationText() template.HTML {
	before := -1.0
	if s.before.Tokens > 0 {
		before = delegatedShare(s.prev)
	}
	return delegationSentence(s.l, int64(len(subagentFacts(s.facts))), delegatedShare(s.facts), before, s.last)
}

type issuesTopicView struct {
	issuesView
	Text   template.HTML
	Models []barRow
	Before string // what the window before had
	Note   string // what the models are ranked by
	None   string // why nothing is flagged
	Hidden bool   // none of the sessions can be read
	Recent []sessionLine
}

// checked is how many sessions the error counts were taken from. It comes from
// the report, which may be older than the session index.
func (s *insightsScope) checked() int64 {
	for _, row := range s.reports.errors.GetRows() {
		if len(row.Values) > 3 {
			return parsePanelInt(row.Values[3])
		}
	}
	return 0
}

// flagged is the part of that report about models with flagged sessions.
func (s *insightsScope) flagged() []*prosav1.AnalyticsRow {
	var out []*prosav1.AnalyticsRow
	for _, row := range s.reports.errors.GetRows() {
		if len(row.Values) > 1 && parsePanelInt(row.Values[1]) > 0 {
			out = append(out, row)
		}
	}
	return out
}

func (s *insightsScope) issuesTopic() issuesTopicView {
	l, byModel, ran := s.l, s.flagged(), s.checked()
	v := issuesTopicView{
		issuesView: buildIssues(l, byModel, ran),
		Models:     flaggedModels(l, byModel, 10),
		Note:       readOnly(l, s.facts, flaggedNote), None: notShown(l, s.facts, noErrors), Hidden: unread(s.facts) == len(s.facts),
	}
	v.Text = issueSentence(l, v.issuesView, ran, s.facts)
	// Zero means the server kept no text from back then, not a clean window.
	if before := flaggedTotal(s.reports.errors.GetPreviousRows()); before > 0 {
		v.Before = l.N(before, "{n} flagged {when}|{n} flagged {when} // sessions; when: in the 30 days before", "when", windowBefore(l, s.last))
	}
	// The report may be older. Which sessions are the latest, and when they
	// started, is its word, and a session that has left the selection since stays
	// as the report has it.
	v.Recent = latestLines(flaggedLines(l, byModel), recentFlagged)
	at := map[string]int{}
	for i, line := range v.Recent {
		at[line.ID] = i
	}
	for _, f := range s.pick(s.since, s.until) {
		if i, ok := at[f.ID]; ok {
			was := v.Recent[i]
			now := s.line(f, was.URL)
			now.at, now.When, now.WhenFull = was.at, was.When, was.WhenFull
			v.Recent[i] = now
		}
	}
	return v
}

// delegationTrend is that share for each step of the timeline.
func delegationTrend(l *i18n.Locale, facts []*fact, tl timeline) charts.Spec {
	part, whole := tl.values(subagentFacts(facts), measureTokens), tl.values(facts, measureTokens)
	for i, all := range whole {
		if all > 0 {
			part[i] = part[i] / all * 100
		}
	}
	return charts.Spec{
		Type: "bar", Lang: l, Labels: tl.labels, Unit: charts.Percent, Height: 280,
		Datasets: []charts.Dataset{{Name: l.T("delegated // tokens, a series in a chart"), Values: part}},
	}
}

const otherName = "Other"

// agentTrend stacks sessions over time by agent, the most drawn first. Those
// past limit share a series. total is how many sessions are drawn.
func agentTrend(l *i18n.Locale, facts []*fact, tl timeline, limit int) (spec charts.Spec, legend []legendRow, total int64) {
	names, groups := splitFacts(facts, factAgent)
	drawn := make(map[string][]float64, len(names))
	for _, name := range names {
		drawn[name] = tl.values(groups[name], measureSessions)
	}
	names = slices.DeleteFunc(names, func(name string) bool { return sum(drawn[name]) == 0 })
	slices.SortStableFunc(names, func(a, b string) int { return cmp.Compare(sum(drawn[b]), sum(drawn[a])) })
	if len(names) > limit+1 {
		rest := make([]float64, len(tl.labels))
		for _, name := range names[limit:] {
			for i, v := range drawn[name] {
				rest[i] += v
			}
		}
		names = append(names[:limit:limit], otherName)
		drawn[otherName] = rest
	}
	colors := agentColors.withOther(names)
	spec = charts.Spec{Type: "bar", Lang: l, Labels: tl.labels, Stacked: true, Height: 280}
	for _, name := range names {
		n := sum(drawn[name])
		total += int64(n)
		spec.Datasets = append(spec.Datasets, charts.Dataset{Name: name, Values: drawn[name]})
		legend = append(legend, legendRow{Name: name, Value: formatAmount(l, measureSessions, n)})
	}
	colors.paintAgents(l, &spec, legend)
	return spec, legend, total
}
