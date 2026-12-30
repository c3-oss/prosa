package panel

import (
	"html/template"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/c3-oss/prosa/internal/i18n"
)

// projectRow is one project in a list of them.
type projectRow struct {
	Name, Region, Land, URL  string
	RepoURL, Provider        string
	SessionsURL              string
	Sessions, Hours          string
	Tokens, Spend, SpendFull string
	Agents                   string
	SessionsUnit, TokensUnit string // where no column says it
	Marks                    []template.HTML
	Last, LastFull           string
	Percent                  float64
	Find                     string
	sum                      *tally
}

type projectGroup struct {
	Name, Land, URL string
	Count           string
	Sessions        string
	Rows            []projectRow
}

// handleProjects draws the window's projects as a map and lists them below
// it. A region narrows both.
func (p *Panel) handleProjects(w http.ResponseWriter, r *http.Request) {
	l := langOf(r)
	wf := p.loadPage(w, r, windowPageProjects, "/projects", nil)
	if wf == nil {
		return
	}
	q := stripQuery(wf.Params, "session", "page")
	by, sortKey := q.Get("by"), q.Get("sort")
	if validMeasure(sortKey) == sortKey { // links may sort by a measure
		by, sortKey = sortKey, ""
		q.Del("sort")
	}
	measure := validMeasure(by)
	if sortKey != "last" && sortKey != "name" {
		sortKey = ""
	}

	zoom := q.Get("region")
	inZoom := func(f *fact) bool { return zoom == "" || f.Place.Region == zoom }
	scoped, scopedPrev := wf.Now.where(inZoom), wf.Prev.where(inZoom)
	measure = scoped.measure(measure)
	places, regions := wf.Now.places(measure)
	names := make([]string, 0, len(regions))
	for _, rs := range regions {
		names = append(names, rs.Name)
	}
	fam := p.familiesFor(r, names)
	total := wf.Now.sum()
	carry := wf.Query

	scopedPlaces, scopedRegions := places, regions
	if zoom != "" {
		scopedPlaces, scopedRegions = nil, nil
		for _, rs := range regions {
			if rs.Name == zoom {
				scopedPlaces, scopedRegions = rs.Places, []*regionSum{rs}
			}
		}
	}
	opts := mapOptions{
		l:       l,
		Measure: measure, Zoom: zoom, True: q.Get("scale") == "true", Families: fam, Total: total.amount(measure),
		PlaceURL:  func(slug string) string { return withQuery(placeURL(slug), carry) },
		RegionURL: func(name string) string { return withQuery("/projects", q, "region", name) },
	}

	sorts := projectSorts(l, q, sortKey)
	voice := viewerFrom(r.Context()).voice(l)
	measures := buildMeasures(voice, "/projects", q, wf, scoped, scopedPrev, total, measure)
	// The list below is the menu of projects.
	wf.Filters.Menus = slices.DeleteFunc(wf.Filters.Menus, func(m filterMenu) bool { return m.Param == "project" && !m.Active })
	p.render(w, r, "projects", map[string]any{
		"Title":    l.T("Projects"),
		"Nav":      "projects",
		"CSRF":     p.csrfFromRequest(r),
		"Filters":  wf.Filters,
		"Headline": projectsHeadline(voice, measure, places, regions, total, zoom, scopedPlaces, scoped.sum()),
		"Measures": measures,
		"Measure":  measure,
		"MapLabel": l.T(mapLabels[measure]),
		"Regions":  regionTabs(regions, opts, q, zoom),
		"AllURL":   withQuery("/projects", q, "region", ""),
		"Zoom":     zoom,
		"Single":   len(scopedPlaces) == 1,
		"Map":      buildMap(scopedRegions, opts),
		"ScaleURL": withQuery("/projects", q, "scale", map[bool]string{false: "true"}[opts.True]),
		"Trend":    buildRegionTrend(scoped, scopedRegions, wf.Since, wf.Until, opts),
		"Groups":   projectGroups(scoped.all(), scopedPlaces, scopedRegions, sortKey, opts, carry),
		"Sorts":    sorts,
		"Heads":    projectHeads(l, sorts, measures, sortKey == ""),
		"Window":   windowTitle(l, wf.Last),
	})
}

func projectSorts(l *i18n.Locale, q url.Values, sortKey string) []choice {
	return []choice{
		{Label: l.T("Size on the map"), URL: withQuery("/projects", q, "sort", "") + "#list", Current: sortKey == ""},
		{Label: l.T("Last active"), URL: withQuery("/projects", q, "sort", "last") + "#list", Current: sortKey == "last"},
		{Label: l.T("Name"), URL: withQuery("/projects", q, "sort", "name") + "#list", Current: sortKey == "name"},
	}
}

// projectHeads names the columns of the list. The measures sort it by size on
// the map.
func projectHeads(l *i18n.Locale, sorts []choice, measures []figure, bySize bool) []sessionHead {
	name, last := sorts[2], sorts[1]
	name.Label, name.Arrow, last.Arrow = l.T("Project"), "up", "down"
	heads := []sessionHead{{name, ""}, {choice{}, ""}}
	for i, m := range measures {
		class := []string{"n by-sessions", "n by-hours", "n by-tokens", "n by-spend"}[i]
		heads = append(heads, sessionHead{choice{Label: m.Label, URL: dropSort(m.URL) + "#list", Current: bySize && m.Current, Arrow: "down"}, class})
	}
	return append(heads, sessionHead{last, "n project-last"}, sessionHead{choice{Label: l.T("Agents")}, "project-agents"})
}

func dropSort(link string) string {
	path, query, _ := strings.Cut(link, "?")
	q, _ := url.ParseQuery(query)
	return withQuery(path, q, "sort", "")
}

func projectsHeadline(l *i18n.Locale, measure string, places []*placeSum, regions []*regionSum, total *tally, zoom string, zoomed []*placeSum, scoped *tally) string {
	if zoom == "" {
		return l.N(len(projectsOnly(places)), "{n} project in {regions}|{n} projects in {regions}", "regions", l.N(len(regions), "{n} region|{n} regions"))
	}
	region := regionName(l, zoom)
	if len(zoomed) == 0 {
		return l.T("Nothing from {region} in this window", "region", region)
	}
	count := l.N(len(zoomed), "{n} project|{n} projects")
	if measure == measureHours {
		return l.T("{region}: {hours} with a session running, across {projects}", "region", region, "hours", l.Hours(scoped.Busy().Hours()), "projects", count)
	}
	msg := map[string]string{
		measureSessions: i18n.Msg("{region} holds {share} of your sessions, in {projects}"),
		measureTokens:   i18n.Msg("{region} holds {share} of your tokens, in {projects}"),
		measureSpend:    i18n.Msg("{region} holds {share} of your spend, in {projects}"),
	}[measure]
	return l.T(msg, "region", region, "share", l.Share(scoped.amount(measure), total.amount(measure)), "projects", count)
}

func projectGroups(facts []*fact, places []*placeSum, regions []*regionSum, sortKey string, o mapOptions, carry url.Values) []projectGroup {
	l, byPlace := o.l, map[string][]*fact{}
	for _, f := range facts {
		byPlace[f.Place.Slug] = append(byPlace[f.Place.Slug], f)
	}
	most := 0.0
	for _, ps := range places {
		most = max(most, ps.amount(o.Measure))
	}
	groups := make([]projectGroup, 0, len(regions))
	for _, rs := range regions {
		g := projectGroup{
			Name: regionName(l, rs.Name), Land: o.Families.region(rs.Name), URL: o.RegionURL(rs.Name),
			Count: l.N(len(rs.Places), "{n} project|{n} projects"), Sessions: l.N(rs.Sessions, "{n} session|{n} sessions"),
		}
		if len(rs.Places) == 0 {
			continue
		}
		for _, ps := range rs.Places {
			used, _ := countBy(l, byPlace[ps.Slug], 3, func(f *fact) string { return f.Agent }, func(k string) barRow { return barRow{Name: displayAgent(k), Badge: agentMark(k)} })
			var list []string
			var marks []template.HTML
			for _, a := range used {
				list, marks = append(list, a.Name), append(marks, a.Badge)
			}
			row := projectRow{
				Name: ps.label(l), Region: regionName(l, ps.Region), Land: o.Families.land(ps.place), URL: o.PlaceURL(ps.Slug),
				RepoURL: ps.RepoURL, Provider: ps.Provider,
				SessionsURL: withQuery("/sessions", carry, "place", ps.Slug),
				Sessions:    l.Int(ps.Sessions), Hours: l.Hours(ps.Busy().Hours()),
				Tokens: l.Compact(ps.Tokens), Spend: spendLabel(l, ps.Cost), SpendFull: costSummaryLabel(l, ps.Cost),
				Agents: strings.Join(list, ", "), Marks: marks, Last: relativeTime(l, ps.Last), LastFull: stamp(l, ps.Last),
				SessionsUnit: l.N(ps.Sessions, "session|sessions // after the number"), TokensUnit: l.N(l.CompactNum(ps.Tokens), "token|tokens // after the number"),
				Find: strings.ToLower(regionName(l, ps.Region) + " " + ps.label(l)), sum: &ps.tally,
			}
			if most > 0 {
				row.Percent = math.Round(ps.amount(o.Measure)/most*1000) / 10
			}
			g.Rows = append(g.Rows, row)
		}
		sortProjects(l, g.Rows, sortKey)
		groups = append(groups, g)
	}
	if sortKey == "last" {
		sort.SliceStable(groups, func(i, j int) bool { return groups[i].Rows[0].sum.Last.After(groups[j].Rows[0].sum.Last) })
	}
	return groups
}

func sortProjects(l *i18n.Locale, rows []projectRow, key string) {
	switch key {
	case "name":
		sort.SliceStable(rows, func(i, j int) bool { return l.Compare(rows[i].Name, rows[j].Name) < 0 })
	case "last":
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].sum.Last.After(rows[j].sum.Last) })
	}
}

const regionTabLimit = 9

func regionTabs(regions []*regionSum, o mapOptions, carry url.Values, zoom string) []choice {
	l := o.l
	out := []choice{{Label: l.T("Whole map"), URL: withQuery("/projects", carry, "region", "")}}
	for i, rs := range regions {
		if i >= regionTabLimit && rs.Name != zoom {
			continue
		}
		v := rs.amount(o.Measure)
		share := o.share(v)
		if share == "" {
			share = formatAmount(l, o.Measure, v)
		}
		out = append(out, choice{Label: regionName(l, rs.Name), Land: o.Families.region(rs.Name), URL: o.RegionURL(rs.Name), Note: share, Current: rs.Name == zoom})
	}
	return out
}
