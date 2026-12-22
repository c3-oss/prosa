package panel

import (
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// projectRow is one project of the Projects index.
type projectRow struct {
	Name, Region, Land, URL  string
	RepoURL, Provider        string
	SessionsURL              string
	Sessions, Hours          string
	Tokens, Spend, SpendFull string
	Agents                   string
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
	wf := p.loadPage(w, r, windowPageProjects, "/projects")
	if wf == nil {
		return
	}
	q := stripQuery(r.URL.Query(), "session", "page")
	by, sortKey := q.Get("by"), q.Get("sort")
	if validMeasure(sortKey) == sortKey { // links may sort by a measure
		by, sortKey = sortKey, ""
		q.Del("sort")
	}
	measure := validMeasure(by)
	if sortKey != "last" && sortKey != "name" {
		sortKey = ""
	}

	places, regions := sumPlaces(wf.Facts, measure)
	names := make([]string, 0, len(regions))
	for _, rs := range regions {
		names = append(names, rs.Name)
	}
	fam := p.familiesFor(r, names)
	total := sumFacts(wf.Facts)
	carry := wf.Query

	zoom := q.Get("region")
	scoped, scopedPrev, scopedPlaces, scopedRegions := wf.Facts, wf.Prev, places, regions
	if zoom != "" {
		scoped, scopedPrev, scopedPlaces, scopedRegions = inRegion(wf.Facts, zoom), inRegion(wf.Prev, zoom), nil, nil
		for _, rs := range regions {
			if rs.Name == zoom {
				scopedPlaces, scopedRegions = rs.Places, []*regionSum{rs}
			}
		}
	}
	opts := mapOptions{
		Measure: measure, Zoom: zoom, True: q.Get("scale") == "true", Families: fam, Total: total.amount(measure),
		PlaceURL:  func(slug string) string { return withQuery(placeURL(slug), carry) },
		RegionURL: func(name string) string { return withQuery("/projects", q, "region", name) },
	}

	sorts := []windowLink{
		{Label: "Size on the map", URL: withQuery("/projects", q, "sort", "") + "#list", Current: sortKey == ""},
		{Label: "Last active", URL: withQuery("/projects", q, "sort", "last") + "#list", Current: sortKey == "last"},
		{Label: "Name", URL: withQuery("/projects", q, "sort", "name") + "#list", Current: sortKey == "name"},
	}
	p.render(w, r, "projects", map[string]any{
		"Title":    "Projects",
		"Nav":      "projects",
		"CSRF":     p.csrfFromRequest(r),
		"Filters":  wf.Filters,
		"Headline": projectsHeadline(measure, places, regions, total, zoom, scopedPlaces, sumFacts(scoped)),
		"Measures": buildMeasures("/projects", q, wf, scoped, scopedPrev, total, measure),
		"Measure":  measure,
		"Regions":  regionTabs(regions, opts, zoom),
		"AllURL":   withQuery("/projects", q, "region", ""),
		"Zoom":     zoom,
		"Single":   len(scopedPlaces) == 1,
		"Map":      buildMap(scopedRegions, opts),
		"ScaleURL": withQuery("/projects", q, "scale", map[bool]string{false: "true"}[opts.True]),
		"Trend":    buildRegionTrend(scoped, scopedRegions, wf.Since, wf.Until, opts),
		"Groups":   projectGroups(scoped, scopedPlaces, scopedRegions, sortKey, opts, carry),
		"Sorts":    sorts,
		"Window":   windowTitle(wf.Last),
	})
}

func projectsHeadline(measure string, places []*placeSum, regions []*regionSum, total *tally, zoom string, zoomed []*placeSum, scoped *tally) string {
	if zoom == "" {
		return fmt.Sprintf("%s in %s", pluralizeInt(len(projectsOnly(places)), "project", "projects"), pluralizeInt(len(regions), "region", "regions"))
	}
	if len(zoomed) == 0 {
		return "Nothing from " + zoom + " in this window"
	}
	count := pluralizeInt(len(zoomed), "project", "projects")
	if measure == measureHours {
		return fmt.Sprintf("%s: %s with a session running, across %s", zoom, formatHours(scoped.Busy().Hours()), count)
	}
	return fmt.Sprintf("%s holds %s of your %s, in %s", zoom, formatShare(scoped.amount(measure), total.amount(measure)), measure, count)
}

func projectGroups(facts []*fact, places []*placeSum, regions []*regionSum, sortKey string, o mapOptions, carry url.Values) []projectGroup {
	byPlace := map[string][]*fact{}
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
			Name: rs.Name, Land: o.Families.region(rs.Name), URL: o.RegionURL(rs.Name),
			Count: pluralizeInt(len(rs.Places), "project", "projects"), Sessions: pluralize(rs.Sessions, "session", "sessions"),
		}
		for _, ps := range rs.Places {
			used, _ := countBy(byPlace[ps.Slug], 3, func(f *fact) string { return f.Agent }, func(k string) countRow { return countRow{Name: displayAgent(k)} })
			var list []string
			for _, a := range used {
				list = append(list, a.Name)
			}
			spend := "n/a"
			if ps.Cost.USD != nil {
				spend = formatUSDShort(ps.usd())
			}
			row := projectRow{
				Name: ps.Name, Region: ps.Region, Land: o.Families.land(ps.place), URL: o.PlaceURL(ps.Slug),
				RepoURL: ps.RepoURL, Provider: ps.Provider,
				SessionsURL: withQuery("/sessions", carry, "place", ps.Slug),
				Sessions:    formatPanelInt(ps.Sessions), Hours: formatHours(ps.Busy().Hours()),
				Tokens: formatTokensCompact(ps.Tokens), Spend: spend, SpendFull: costSummaryLabel(ps.Cost),
				Agents: strings.Join(list, ", "), Last: relativeTime(ps.Last), LastFull: ps.Last.In(time.Local).Format("2006-01-02 15:04"),
				Find: strings.ToLower(ps.Region + " " + ps.Name), sum: &ps.tally,
			}
			if most > 0 {
				row.Percent = math.Round(ps.amount(o.Measure)/most*1000) / 10
			}
			g.Rows = append(g.Rows, row)
		}
		sortProjects(g.Rows, sortKey)
		groups = append(groups, g)
	}
	if sortKey == "last" {
		sort.SliceStable(groups, func(i, j int) bool { return groups[i].Rows[0].sum.Last.After(groups[j].Rows[0].sum.Last) })
	}
	return groups
}

func sortProjects(rows []projectRow, key string) {
	switch key {
	case "name":
		sort.SliceStable(rows, func(i, j int) bool { return strings.ToLower(rows[i].Name) < strings.ToLower(rows[j].Name) })
	case "last":
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].sum.Last.After(rows[j].sum.Last) })
	}
}

func inRegion(facts []*fact, region string) []*fact {
	var out []*fact
	for _, f := range facts {
		if f.Place.Region == region {
			out = append(out, f)
		}
	}
	return out
}

type regionTab struct {
	Name, Land, URL, Share string
	Current                bool
}

const regionTabLimit = 9

func regionTabs(regions []*regionSum, o mapOptions, zoom string) []regionTab {
	var out []regionTab
	for i, rs := range regions {
		if i >= regionTabLimit && rs.Name != zoom {
			continue
		}
		v := rs.amount(o.Measure)
		share := o.share(v)
		if share == "" {
			share = formatAmount(o.Measure, v)
		}
		out = append(out, regionTab{rs.Name, o.Families.region(rs.Name), o.RegionURL(rs.Name), share, rs.Name == zoom})
	}
	return out
}
