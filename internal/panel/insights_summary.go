package panel

import (
	"math"
	"strings"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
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
	Text             []textPart
	Grid             *punchcardView
	Plot             *miniPlot
	Legend           []shareLegendRow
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
		m.Note = strings.TrimSuffix("per week, "+tl.note, ", ")
	}
	m.Top = m.YTicks[len(m.YTicks)-1].Label
	m.First, m.Last = m.Rows[0].Label, m.Rows[len(m.Rows)-1].Label
	return m
}

func (s *insightsScope) summary() []topicPanel {
	tl := s.timeline()
	panel := func(slug string) topicPanel {
		label, _ := topicLabel(slug)
		return topicPanel{Slug: slug, Label: label, URL: s.carry(insightsPath(slug))}
	}

	punch, grid := buildPunchcardTZ(slotRows(s.facts), 0)
	when := panel(topicTime)
	when.Text, when.Grid = timeSentence(grid), &punch

	spend := panel(topicSpend)
	spend.Text = spendSentence(s.total, spendByDay(s.facts))
	spend.Plot = newMiniPlot(charts.Spec{
		Type: "line", Labels: tl.labels, RegionFill: true, ValuePrefix: "$",
		Datasets: []charts.Dataset{{Name: "spend", Values: tl.values(s.facts, measureSpend)}},
	}, tl)

	models := panel(topicModels)
	models.Text, models.Bars = summaryModels(s.facts)

	tools := panel(topicTools)
	trend, legend, counts := agentTrend(s.facts, tl)
	tools.Text = toolSentence(legend, counts, buildBarRows(s.reports.tools.GetRows(), 1))
	tools.Plot, tools.Legend = newMiniPlot(trend, tl), legend[:min(summaryAgents, len(legend))]

	delegation := panel(topicDelegation)
	delegation.Text, delegation.Plot = s.delegationText(), newMiniPlot(delegationTrend(s.facts, tl), tl)

	issues := panel(topicIssues)
	flagged := buildIssues(s.reports.errorsByModel.GetRows(), nil, s.total.Sessions)
	issues.Text = issueSentence(flagged, s.total.Sessions)
	issues.Bars = flagged.PerModelBars[:min(summaryIssueBars, len(flagged.PerModelBars))]

	return []topicPanel{when, spend, models, tools, delegation, issues}
}

// summaryModels ranks models by the sessions they ran. A session counts for
// its main model, so bars show shares and leave exact counts to the topic.
func summaryModels(facts []*fact) ([]textPart, []barRow) {
	uses := modelUses(facts, nil)
	var all int64
	for _, u := range uses {
		all += u.Sessions
	}
	bars := make([]barRow, 0, summaryModelBars)
	for _, u := range uses[:min(summaryModelBars, len(uses))] {
		bars = append(bars, barRow{
			Label: u.Name, Count: formatShare(float64(u.Sessions), float64(all)),
			Percent: int(math.Round(float64(u.Sessions) / float64(uses[0].Sessions) * 100)),
		})
	}
	return modelSentence(uses), bars
}

// modelUses counts sessions by main model, busiest first, and adds the spend
// known per model id. Models that only helped in a session come last.
func modelUses(facts []*fact, spend map[string]float64) []modelUse {
	names, groups := splitFacts(facts, factModel)
	uses := make([]modelUse, 0, len(names))
	for _, name := range names {
		uses = append(uses, modelUse{Name: displayModel(name), Sessions: int64(len(groups[name])), Spend: spend[name]})
	}
	for name, usd := range spend {
		if groups[name] == nil {
			uses = append(uses, modelUse{Name: displayModel(name), Spend: usd})
		}
	}
	return uses
}

// flaggedModels adds to each count the share of the model's sessions it is.
func flaggedModels(facts []*fact, rows []*prosav1.AnalyticsRow, limit int) []flaggedModel {
	_, ran := splitFacts(facts, factModel)
	flagged := map[string]int64{}
	for _, row := range rows {
		if len(row.Values) > 1 {
			flagged[strings.TrimSpace(row.Values[0])] += parsePanelInt(row.Values[1])
		}
	}
	bars := buildBarRows(rows, limit)
	out := make([]flaggedModel, 0, len(bars))
	for _, b := range bars {
		m := flaggedModel{barRow: b}
		if n := len(ran[b.Label]); n > 0 {
			m.Rate = formatShare(float64(flagged[b.Label]), float64(n))
		}
		m.Label = displayModel(b.Label)
		out = append(out, m)
	}
	return out
}
