package panel

import (
	"cmp"
	"net/url"
	"slices"
	"strings"
	"time"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/panel/charts"
)

// reportLine is a session as a report names it.
func reportLine(id, agent, project, started string) sessionLine {
	id = strings.TrimSpace(id)
	l := sessionLine{
		ID: id, URL: "/sessions?session=" + url.QueryEscape(id),
		When: started, Place: projectDisplayFromLabel(project).Label, Agent: displayAgent(agent), Mark: agentMark(agent),
	}
	if at, err := time.Parse(time.RFC3339, started); err == nil {
		l.at, l.When, l.WhenFull = at, dayTime(at), stamp(at)
	}
	return l
}

func (s *insightsScope) line(f *fact, url string) sessionLine {
	return newSessionLine(f, url).inPlace(f.Place.Name, s.fam.land(*f.Place))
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

func (s *insightsScope) timeline() timeline { return newTimeline(s.facts, s.since, s.until) }

type timeView struct {
	Text                   []textPart
	Punchcard              punchcardView
	Schedule               scheduleView
	Hours                  charts.Spec
	PeakHour, PeakSessions string
	Active, ActiveNote     string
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
	active, note := activeDays(dayRows(s.facts, since, s.until))
	return timeView{
		Text: s.tell(timeSentence(grid)), Punchcard: punch, Schedule: buildScheduleKPIs(grid),
		Hours: hours.Chart, PeakHour: hours.Chart.Labels[peak],
		PeakSessions: pluralize(int64(hours.Chart.Datasets[0].Values[peak]), "session", "sessions"),
		Active:       active, ActiveNote: note,
		Durations: buildDurations(s.facts),
	}
}

type spendView struct {
	Text        []textPart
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
	tl := s.timeline()
	line := func(name, measure string, height int) charts.Spec {
		return charts.Spec{
			Type: "line", Labels: tl.labels, RegionFill: true, Height: height,
			Datasets: []charts.Dataset{{Name: name, Values: tl.values(s.facts, measure)}},
		}
	}
	usage, _ := sumUsage(s.facts)
	spend, note := spendFigure(s.total)
	v := spendView{
		Text: s.tell(spendSentence(s.total, spendByDay(s.facts))), Step: "per " + tl.step, Note: tl.note,
		Spend: line("spend", measureSpend, 260), SpendTotal: spend, SpendNote: note, SpendFull: costSummaryLabel(s.total.Cost),
		Tokens: line("tokens", measureTokens, 160), TokensTotal: formatTokensCompact(s.total.Tokens),
		TokensFull: formatPanelInt(s.total.Tokens),
		Cached:     formatShare(float64(usage.CachedTokens), float64(usage.TotalTokens)),
	}
	v.Spend.ValuePrefix, v.Tokens.ValueSuffix = "$", " tokens"
	if n := s.total.Cost.UnpricedTokens; n > 0 {
		v.Unpriced = formatTokensCompact(n)
	}
	if len(s.prev) > 0 {
		v.SpendDelta = measureDelta(measureSpend, s.total.usd(), s.before.usd())
		v.TokensDelta = measureDelta(measureTokens, float64(s.total.Tokens), float64(s.before.Tokens))
	}
	v.Agents, _, _, _ = buildUsage(usageRowsByAgent(s.facts))
	return v
}

type modelsView struct {
	Text  []textPart
	Step  string
	Note  string
	Share modelShareView
	Board []modelBoardRow
	Day   dayByModelView
}

func (s *insightsScope) modelsTopic() modelsView {
	tl := s.timeline()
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
		Text: s.tell(modelSentence(modelUses(s.facts, spend))), Step: tl.step, Note: tl.note,
		Share: buildModelShare(s.facts, tl), Board: buildModelBoard(s.facts, usage), Day: buildDayByModel(s.facts),
	}
}

type toolsView struct {
	Text       []textPart
	Step, Note string
	Total      int64
	Trend      charts.Spec
	Legend     []legendRow
	Tools      []barRow
	Kinds      sessionKindsView
	OfRead     string // set when only a part of the sessions can be read

	NoTools, NoKinds string // why there are none
}

func (s *insightsScope) toolsTopic() toolsView {
	tl := s.timeline()
	trend, legend, total := agentTrend(s.facts, tl, len(s.facts))
	tools := buildBarRows(s.reports.tools.GetRows(), 12)
	return toolsView{
		Text: s.tell(toolSentence(s.facts, tools)), Step: "per " + tl.step, Note: tl.note, Total: total,
		Trend: trend, Legend: legend, Tools: tools, Kinds: buildSessionKinds(s.reports.kinds.GetRows()),
		OfRead: ofRead(s.facts), NoTools: notShown(s.facts, "tool calls"), NoKinds: notShown(s.facts, "special kinds"),
	}
}

type delegationView struct {
	Text       []textPart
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
	tl := s.timeline()
	sub := subagentFacts(s.facts)
	delegators := s.delegators()
	total := sumFacts(sub)
	spend, note := spendFigure(total)
	v := delegationView{
		Text: s.delegationText(), Step: "per " + tl.step, Note: tl.note, Children: int64(len(sub)),
		Trend: delegationTrend(s.facts, tl), Share: formatShare(delegatedShare(s.facts), 1),
		Spend: spend, SpendNote: note, SpendFull: costSummaryLabel(total.Cost), Parents: buildSubagents(delegators),
		Fanout: buildFanoutHistogram(delegators), Top: s.topDelegators(8),
	}
	outside := int64(len(sub))
	for _, f := range delegators {
		outside -= f.Subs.Count
	}
	if outside > 0 {
		v.Outside = pluralize(outside, "more subagent was started by a session", "more subagents were started by sessions") + " outside this selection."
	}
	return v
}

func (s *insightsScope) delegationText() []textPart {
	before := -1.0
	if s.before.Tokens > 0 {
		before = delegatedShare(s.prev)
	}
	return s.tell(delegationSentence(int64(len(subagentFacts(s.facts))), delegatedShare(s.facts), before, s.last))
}

type issuesTopicView struct {
	issuesView
	Text   []textPart
	Models []barRow
	Before string // what the window before had
	OfRead string // set when only a part of the sessions can be read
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
	byModel, ran := s.flagged(), s.checked()
	v := issuesTopicView{
		issuesView: buildIssues(byModel, ran),
		Models:     flaggedModels(byModel, 10),
		OfRead:     ofRead(s.facts), None: notShown(s.facts, "mentions of an error"), Hidden: unread(s.facts) == len(s.facts),
	}
	v.Text = s.tell(issueSentence(v.issuesView, ran, s.facts))
	// Zero means the server kept no text from back then, not a clean window.
	if before := flaggedTotal(s.reports.errors.GetPreviousRows()); before > 0 {
		v.Before = formatPanelInt(before) + " flagged in " + windowBefore(s.last)
	}
	// The report may be older. Which sessions are the latest, and when they
	// started, is its word, and a session that has left the selection since stays
	// as the report has it.
	v.Recent = latestLines(flaggedLines(byModel), recentFlagged)
	at := map[string]int{}
	for i, l := range v.Recent {
		at[l.ID] = i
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

const otherName = "Other"

// agentTrend stacks sessions over time by agent, the most drawn first. Those
// past limit share a series. total is how many sessions are drawn.
func agentTrend(facts []*fact, tl timeline, limit int) (spec charts.Spec, legend []legendRow, total int64) {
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
	spec = charts.Spec{Type: "bar", Labels: tl.labels, Stacked: true, ValueSuffix: " sessions", Height: 280}
	for _, name := range names {
		n := sum(drawn[name])
		total += int64(n)
		spec.Datasets = append(spec.Datasets, charts.Dataset{Name: name, Values: drawn[name]})
		legend = append(legend, legendRow{Name: name, Value: formatAmount(measureSessions, n)})
	}
	colors.paintAgents(&spec, legend)
	return spec, legend, total
}
