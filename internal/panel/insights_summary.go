package panel

import (
	"cmp"
	"html/template"
	"maps"
	"slices"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/charts"
)

const (
	summaryModelBars = 7
	summaryIssueBars = 5
	summaryAgents    = 4
)

// topicPanel is one topic on the summary: what it says right now and the
// picture that shows it.
type topicPanel struct {
	Slug, Label, URL string
	Text             template.HTML
	Grid             *punchcardView
	Plot             *miniPlot
	Legend           []legendRow
	Bars             []barRow
}

// miniPlot is a chart without a scale, so it names its top and its ends.
type miniPlot struct {
	charts.Plot
	Top, First, Last string
	Note             string // set when a column is a week or the start is cut
}

func newMiniPlot(spec charts.Spec, tl timeline) *miniPlot {
	m := &miniPlot{Plot: spec.Plot()}
	if m.Empty {
		return nil
	}
	if tl.step == "week" {
		m.Note = commas(tl.per(), tl.note)
	}
	m.Top = m.YTicks[len(m.YTicks)-1].Label
	m.First, m.Last = m.Rows[0].Label, m.Rows[len(m.Rows)-1].Label
	return m
}

func (s *insightsScope) summary() []topicPanel {
	l, tl := s.l, s.timeline()
	panel := func(slug string) topicPanel {
		label, _ := topicLabel(slug)
		return topicPanel{Slug: slug, Label: l.T(label), URL: s.carry(insightsPath(slug))}
	}

	punch, grid := buildPunchcardTZ(l, slotRows(s.facts), 0)
	when := panel(topicTime)
	when.Text, when.Grid = timeSentence(l, grid), &punch

	spend := panel(topicSpend)
	spend.Text = spendSentence(l, s.total, spendByDay(s.facts))
	spend.Plot = newMiniPlot(charts.Spec{
		Type: "line", Lang: l, Labels: tl.labels, RegionFill: true, Unit: charts.Dollars,
		Datasets: []charts.Dataset{{Name: l.T("spend // a series in a chart"), Values: tl.values(s.facts, measureSpend)}},
	}, tl)

	models := panel(topicModels)
	models.Text, models.Bars = summaryModels(l, s.facts)

	tools := panel(topicTools)
	trend, legend, _ := agentTrend(l, s.facts, tl, summaryAgents)
	tools.Text = toolSentence(l, s.facts, buildBarRows(l, s.reports.tools.GetRows(), 1))
	tools.Plot, tools.Legend = newMiniPlot(trend, tl), legend

	delegation := panel(topicDelegation)
	delegation.Text, delegation.Plot = s.delegationText(), newMiniPlot(delegationTrend(l, s.facts, tl), tl)

	issues := panel(topicIssues)
	ran := s.checked()
	flagged := buildIssues(l, s.flagged(), ran)
	issues.Text = issueSentence(l, flagged, ran)
	issues.Bars = flagged.PerModelBars[:min(summaryIssueBars, len(flagged.PerModelBars))]

	return []topicPanel{when, spend, models, tools, delegation, issues}
}

// summaryModels ranks models by the sessions they ran. A session counts for
// its main model, so bars show shares and leave exact counts to the topic.
func summaryModels(l *i18n.Locale, facts []*fact) (template.HTML, []barRow) {
	uses := modelUses(l, facts, nil)
	var all int64
	for _, u := range uses {
		all += u.Sessions
	}
	bars := make([]barRow, 0, summaryModelBars)
	for _, u := range uses[:min(summaryModelBars, len(uses))] {
		bars = append(bars, barRow{
			Name: u.Name, Value: l.Share(float64(u.Sessions), float64(all)), Percent: percentOf(u.Sessions, uses[0].Sessions),
		})
	}
	return modelSentence(l, uses), bars
}

// modelUses counts sessions by main model, busiest first, and adds the spend
// known per model id. Ids that read the same are one model. Models that only
// helped in a session come last.
func modelUses(l *i18n.Locale, facts []*fact, spend map[string]float64) []modelUse {
	names, groups := splitFacts(facts, factModel)
	for _, name := range slices.Sorted(maps.Keys(spend)) {
		if groups[name] == nil {
			names = append(names, name)
		}
	}
	uses, at := make([]modelUse, 0, len(names)), map[string]int{}
	for _, name := range names {
		shown := displayModel(l, name)
		i, seen := at[shown]
		if !seen {
			i, at[shown] = len(uses), len(uses)
			uses = append(uses, modelUse{Name: shown})
		}
		uses[i].Sessions += int64(len(groups[name]))
		uses[i].Spend += spend[name]
	}
	slices.SortStableFunc(uses, func(a, b modelUse) int { return cmp.Compare(b.Sessions, a.Sessions) })
	return uses
}

// flaggedModels adds to each count the share of the model's sessions it is.
func flaggedModels(l *i18n.Locale, rows []*prosav1.AnalyticsRow, limit int) []barRow {
	rate := map[string]string{}
	for _, row := range rows {
		if len(row.Values) > 2 {
			rate[row.Values[0]] = l.Share(float64(parsePanelInt(row.Values[1])), float64(parsePanelInt(row.Values[2])))
		}
	}
	bars := buildBarRows(l, rows, limit)
	for i, b := range bars {
		bars[i].Rate = rate[b.Name]
		bars[i].Name, bars[i].Title = displayModel(l, b.Name), b.Name
	}
	return bars
}
