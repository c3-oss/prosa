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

	"github.com/c3-oss/prosa/internal/panel/charts"
)

const (
	fleetSeriesLimit   = 7 // the last chart color is kept for "Other"
	fleetTrendHeight   = 230
	fleetProjectLimit  = 8
	fleetSessionLimit  = 10
	fleetNeutralSeries = "f0 t0"
)

// fleetLink is one entry of the list beside a profile's or device's detail.
type fleetLink struct {
	Mark       template.HTML
	Name, Note string
	Value      string
	URL        string
	Current    bool
}

// fleetProject is one project a profile or device worked on.
type fleetProject struct {
	Name, Land, URL          string
	SessionsURL              string
	Sessions, Hours          string
	Tokens, Spend, SpendFull string
	Last, LastFull           string
	Percent                  float64
}

// fleetSession is one of the latest sessions, with where it ran.
type fleetSession struct {
	placeSession
	Day, Place, Land, PlaceURL string
}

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

// fleetSeries is one color of a sessions-over-time chart.
type fleetSeries struct {
	Name, Class, URL string
	Facts            []*fact
}

// fleetTrend stacks sessions over time. Series past the limit share one color.
func fleetTrend(facts []*fact, since, until time.Time, series []fleetSeries) regionTrend {
	if len(series) > fleetSeriesLimit+1 {
		other := fleetSeries{Name: pluralizeInt(len(series)-fleetSeriesLimit, "other", "others"), Class: fleetNeutralSeries}
		for _, s := range series[fleetSeriesLimit:] {
			other.Facts = append(other.Facts, s.Facts...)
		}
		series = append(slices.Clone(series[:fleetSeriesLimit]), other)
	}
	tl := newTimeline(facts, since, until)
	out := tl.trend()
	out.Chart.Type, out.Chart.Stacked = "bar", true
	out.Chart.Height, out.Chart.ValueSuffix = fleetTrendHeight, " sessions"
	for _, s := range series {
		out.Chart.Datasets = append(out.Chart.Datasets, charts.Dataset{Name: s.Name, Values: tl.values(s.Facts, measureSessions), Class: s.Class})
		out.Legend = append(out.Legend, regionKey{s.Name, s.Class, formatPanelInt(int64(len(s.Facts))), s.URL})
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
func fleetFigures(sum, prev, total *tally, compare bool) []measureView {
	out := placeFigures(sum, prev, total, compare)
	out[1].Note = "with a session running"
	return out
}

func spendFigure(t *tally) (value, note string) {
	if t.Cost.USD == nil {
		return "n/a", "no priced tokens"
	}
	if t.Cost.UnpricedTokens > 0 {
		return formatUSDShort(t.usd()), "estimated, " + formatShare(float64(t.Cost.UnpricedTokens), float64(t.Cost.UnpricedTokens+t.Cost.PricedTokens)) + " of tokens have no price"
	}
	return formatUSDShort(t.usd()), "estimated"
}

// fleetProjects lists the busiest projects of facts. query filters the
// sessions each count opens.
func fleetProjects(places []*placeSum, fam *families, limit int, query url.Values) []fleetProject {
	last := query.Get("last")
	out := make([]fleetProject, 0, limit)
	for _, ps := range places[:min(limit, len(places))] {
		spend, _ := spendFigure(&ps.tally)
		out = append(out, fleetProject{
			Name: ps.Name, Land: fam.land(ps.place), URL: withQuery(ps.URL(), url.Values{"last": {last}}),
			SessionsURL: withQuery("/sessions", query, "place", ps.Slug),
			Sessions:    formatPanelInt(ps.Sessions), Hours: formatHours(ps.Busy().Hours()),
			Tokens: formatTokensCompact(ps.Tokens), Spend: spend, SpendFull: costSummaryLabel(ps.Cost),
			Last: relativeTime(ps.Last), LastFull: ps.Last.In(time.Local).Format("2006-01-02 15:04"),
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
func latestSessions(facts []*fact, fam *families, limit int, query url.Values) []fleetSession {
	var out []fleetSession
	for _, f := range facts {
		if f.Parent != "" {
			continue
		}
		out = append(out, fleetSession{
			placeSession: newPlaceSession(f, query), Day: dayBucket(f.Start), Place: f.Place.Name, Land: fam.land(*f.Place),
			PlaceURL: withQuery(f.Place.URL(), url.Values{"last": query["last"]}),
		})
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

// loaded returns every session in memory, newest first.
func (x *sessionIndex) loaded() []*fact {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return x.facts
}

// drawnMarks are the agents whose logo is in the fleet-marks sprite.
var drawnMarks = map[string]bool{
	"claude-code": true, "codex": true, "grok-build": true, "opencode": true,
	"gemini": true, "cursor": true, "antigravity": true,
}

// fleetMark draws an agent's logo, or its initial when the sprite has none.
func fleetMark(agent string) template.HTML {
	agent = strings.TrimSpace(agent)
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
