package panel

import (
	"cmp"
	"html/template"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/charts"
)

const (
	fleetSeriesLimit   = 7 // the last chart color is kept for "Other"
	fleetTrendHeight   = 230
	fleetProjectLimit  = 8
	fleetSessionLimit  = 10
	fleetNeutralSeries = "f0 t0"
)

// factGroup is the facts that share a key, newest first, with their sum.
type factGroup[K comparable] struct {
	Key   K
	Facts []*fact
	Sum   *tally
}

// groupFacts splits facts by key, most sessions first.
func groupFacts[K comparable](facts []*fact, key func(*fact) K, order func(a, b K) int) []factGroup[K] {
	at := map[K]int{}
	var out []factGroup[K]
	for _, f := range facts {
		k := key(f)
		i, ok := at[k]
		if !ok {
			i = len(out)
			at[k] = i
			out = append(out, factGroup[K]{Key: k, Sum: &tally{}})
		}
		out[i].Facts = append(out[i].Facts, f)
		out[i].Sum.add(f)
	}
	slices.SortFunc(out, func(a, b factGroup[K]) int {
		return cmp.Or(cmp.Compare(b.Sum.Sessions, a.Sum.Sessions), order(a.Key, b.Key))
	})
	return out
}

// groupSelection is groupFacts and then the groups that only have sessions from
// before the window.
func groupSelection[K comparable](s selection, key func(*fact) K, order func(a, b K) int) []factGroup[K] {
	out := groupFacts(s.Facts, key, order)
	for _, g := range groupFacts(s.Running, key, order) {
		if !slices.ContainsFunc(out, func(o factGroup[K]) bool { return o.Key == g.Key }) {
			sum := &tally{until: s.Until}
			for _, f := range g.Facts {
				sum.run(f)
			}
			out = append(out, factGroup[K]{Key: g.Key, Sum: sum})
		}
	}
	return out
}

// startedOrRan counts the sessions of a group, or its hours when all it had were
// sessions from before the window.
func startedOrRan(l *i18n.Locale, sum *tally) string {
	if hours := sum.Busy().Hours(); sum.Sessions == 0 && hours > 0 {
		return l.Hours(hours)
	}
	return l.Int(sum.Sessions)
}

// fleetSeries is one color of a sessions-over-time chart.
type fleetSeries struct {
	Name, Class, URL string
	Facts            []*fact
}

// fleetTrend stacks sessions over time. Series past the limit share one color.
func fleetTrend(l *i18n.Locale, facts []*fact, since, until time.Time, series []fleetSeries) regionTrend {
	if len(series) > fleetSeriesLimit+1 {
		other := fleetSeries{Name: l.N(len(series)-fleetSeriesLimit, "{n} other|{n} others // profiles or agents"), Class: fleetNeutralSeries}
		for _, s := range series[fleetSeriesLimit:] {
			other.Facts = append(other.Facts, s.Facts...)
		}
		series = append(slices.Clone(series[:fleetSeriesLimit]), other)
	}
	tl := newTimeline(l, facts, since, until)
	out := tl.trend()
	out.Chart.Type, out.Chart.Stacked = "bar", true
	out.Chart.Height = fleetTrendHeight
	for _, s := range series {
		values := tl.values(s.Facts, measureSessions)
		out.Chart.Datasets = append(out.Chart.Datasets, charts.Dataset{Name: s.Name, Values: values, Class: s.Class})
		out.Legend = append(out.Legend, legendRow{Name: s.Name, Class: s.Class, Value: formatAmount(l, measureSessions, sum(values)), URL: s.URL})
	}
	return out
}

func seriesClass(i int) string {
	if i > fleetSeriesLimit {
		return fleetNeutralSeries
	}
	return "s" + strconv.Itoa(i+1)
}

// fleetFigures sums one profile or device and says what part of the window's
// total it is.
func fleetFigures(l *i18n.Locale, sum, prev, total *tally, compare bool) []figure {
	out := placeFigures(l, sum, prev, total, compare)
	out[1].Note = l.T("with a session running")
	return out
}

func spendFigure(l *i18n.Locale, t *tally) (value, note string) {
	switch {
	case t.Cost.USD == nil && t.Tokens == 0:
		return l.T("n/a"), l.T("no tokens recorded")
	case t.Cost.USD == nil:
		return l.T("n/a"), l.T("no price is known for these models")
	}
	if t.Cost.UnpricedTokens > 0 {
		return l.USDShort(t.usd()), l.T("estimated, {share} of tokens have no price", "share", l.Share(float64(t.Cost.UnpricedTokens), float64(t.Cost.UnpricedTokens+t.Cost.PricedTokens)))
	}
	return l.USDShort(t.usd()), l.T("estimated // spend")
}

// fleetProjects lists the busiest projects of facts. query filters the
// sessions each count opens.
func fleetProjects(l *i18n.Locale, places []*placeSum, fam *families, limit int, query url.Values) []projectRow {
	out := make([]projectRow, 0, limit)
	for _, ps := range places[:min(limit, len(places))] {
		out = append(out, projectRow{
			Name: ps.label(l), Land: fam.land(ps.place), URL: withQuery(ps.URL(), placeQuery(query)),
			SessionsURL: withQuery("/sessions", query, "place", ps.Slug),
			Sessions:    l.Int(ps.Sessions), Hours: l.Hours(ps.Busy().Hours()),
			Tokens: l.Compact(ps.Tokens), Spend: spendLabel(l, ps.Cost), SpendFull: costSummaryLabel(l, ps.Cost),
			Last: relativeTime(l, ps.Last), LastFull: stamp(l, ps.Last),
			Percent: percentOf(ps.Sessions, places[0].Sessions),
		})
	}
	return out
}

func percentOf(part, whole int64) float64 {
	if whole <= 0 {
		return 0
	}
	return math.Round(float64(part)/float64(whole)*1000) / 10
}

// latestSessions lists the newest sessions a person started.
func latestSessions(l *i18n.Locale, facts []*fact, fam *families, limit int, query url.Values) []sessionLine {
	var out []sessionLine
	for _, f := range facts {
		if f.Parent != "" {
			continue
		}
		line := newSessionLine(l, f, withQuery("/sessions", query, "session", f.ID))
		out = append(out, line.inPlace(l, f.Place.label(l), fam.land(*f.Place)))
		if len(out) == limit {
			break
		}
	}
	return out
}

func regionNames(regions []*regionSum) []string {
	out := make([]string, 0, len(regions))
	for _, rs := range regions {
		out = append(out, rs.Name)
	}
	return out
}

// drawnMarks are the agents whose logo is in the fleet-marks sprite.
var drawnMarks = map[string]bool{
	"claude-code": true, "codex": true, "grok-build": true, "opencode": true,
	"gemini": true, "cursor": true, "antigravity": true,
}

// agentMark draws an agent's logo, or its initial when the sprite has none.
func agentMark(agent string) template.HTML {
	agent = strings.TrimSpace(agent)
	if agent == "grok" {
		agent = "grok-build"
	}
	if drawnMarks[agent] {
		return template.HTML(`<svg class="mark" aria-hidden="true"><use href="#mark-` + agent + `"/></svg>`)
	}
	initial := "?"
	for _, r := range displayAgent(agent) {
		initial = strings.ToUpper(string(r))
		break
	}
	return template.HTML(`<span class="mark mark-letter" aria-hidden="true">` + template.HTMLEscapeString(initial) + `</span>`)
}
