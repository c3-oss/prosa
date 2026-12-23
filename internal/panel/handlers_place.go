package panel

import (
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/panel/charts"
)

const (
	placeDays        = 10
	placeDaySessions = 8
	placeToolKeys    = 12
)

// placeDay is one day of a project's log.
type placeDay struct {
	Label    string
	Sessions string
	Rows     []sessionLine
	More     int
	MoreURL  string
}

// handlePlace renders one project at /projects/<slug>: what was done there,
// when, with what, and at what cost. A folder's page also covers the
// sessions run below it.
func (p *Panel) handlePlace(w http.ResponseWriter, r *http.Request) {
	slug := strings.Trim(strings.TrimPrefix(r.URL.Path, "/projects/"), "/")
	if slug == "" {
		http.Redirect(w, r, "/projects", http.StatusFound)
		return
	}
	q := r.URL.Query()
	last, defaultLast := p.resolvePageWindow(r, windowPagePlace)
	since, until, err := parseDashboardWindow(last, nowFn().UTC())
	if err != nil {
		http.Error(w, "bad last= "+err.Error(), http.StatusBadRequest)
		return
	}
	loadFrom, compare := since, last != "all"
	if compare {
		loadFrom = since.Add(-until.Sub(since))
	}
	all, err := p.index.Facts(r.Context(), loadFrom.Add(-openCutoff))
	if err != nil {
		slog.Error("place session index failed", "slug", slug, "err", err)
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	sel := pickFilters(q)
	sel.Projects = nil
	deviceNames, lookup := p.deviceLookup(r)
	ff := factFilter{
		Agents: sel.Agents, Devices: sel.Devices, Profiles: sel.Profiles,
		Since: since, Until: until, DeviceNames: lookup,
	}
	inside := func(f *fact) bool { return f.Place.Holds(slug) }
	window := ff.pick(all)
	now, prev := window.where(inside), selection{}
	facts := now.Facts
	if compare {
		pf := ff
		pf.Since, pf.Until = loadFrom, since.Add(-1)
		prev = pf.pick(all).where(inside)
	}

	here, lastSeen, known := p.index.find(slug)
	if !known {
		here = guessPlace(slug)
	}
	if here.Slug != slug {
		here = guessPlace(slug)
	}
	if here.Slug != slug {
		here.Name = firstNonEmpty(slugLabel(slug)[strings.LastIndex(slugLabel(slug), "/")+1:], "/")
		here.RepoURL, here.Provider = "", ""
	}

	places, regions := window.places(measureSessions)
	names := make([]string, 0, len(regions))
	for _, rs := range regions {
		names = append(names, rs.Name)
	}
	if known {
		names = append(names, here.Region)
	}
	fam := p.familiesFor(r, names)
	total, sum := window.sum(), now.sum()

	carry := stripQuery(q, "region", "scale", "by", "project", "session", "page", "place")
	carry.Set("last", last)
	opts := mapOptions{
		Measure: measureSessions, Families: fam, Total: float64(total.Sessions), Here: here,
		PlaceURL:  func(s string) string { return withQuery(placeURL(s), carry) },
		RegionURL: func(name string) string { return withQuery("/projects", carry, "region", name) },
	}
	rank := 0
	var neighbours []sideItem
	ranked := projectsOnly(places)
	for i, ps := range ranked {
		if ps.Slug == here.Slug {
			rank = i + 1
		}
	}
	for _, rs := range regions {
		if rs.Name != here.Region {
			continue
		}
		for _, row := range buildIndex(rs.Places, opts) {
			row.Current = row.URL == opts.PlaceURL(here.Slug)
			neighbours = append(neighbours, row)
		}
	}
	var tools []barRow
	toolsNote := ""
	if len(facts) > 0 {
		if tools, toolsNote, err = p.placeTools(r, facts, window.Facts, since, until, sel); err != nil {
			slog.Warn("place tools report failed", "slug", slug, "err", err)
			toolsNote = "The tool report did not load. Reload the page to try again."
		}
	}
	sessionsQuery := cloneValues(carry)
	sessionsQuery.Set("place", slug)
	agents, _ := countBy(facts, 8, func(f *fact) string { return f.Agent }, func(k string) barRow {
		return barRow{Name: displayAgent(k), URL: withQuery("/sessions", sessionsQuery, "agent", k)}
	})
	models, modelCount := countBy(facts, 8, func(f *fact) string { return f.Model }, func(k string) barRow {
		return barRow{Name: displayModel(k), Title: k}
	})
	devices, _ := countBy(facts, 6, func(f *fact) string { return firstNonEmpty(lookup[f.DeviceID], f.DeviceID) }, func(k string) barRow {
		return barRow{Name: k, URL: withQuery("/sessions", sessionsQuery, "device", k)}
	})
	profiles, _ := countBy(facts, 6, func(f *fact) string { return f.Profile }, func(k string) barRow {
		return barRow{Name: k, URL: withQuery("/sessions", sessionsQuery, "profile", k)}
	})

	active := buildDashboardActiveFilters(stripQuery(q, "project"), placeURL(slug), last, defaultLast, sel.Agents, nil, sel.Devices, sel.Profiles)
	menus := p.menus(r, sel, nil, deviceNames, distinct(all, func(f *fact) string { return f.Profile }))
	menus = append(menus[:1], menus[2:]...)

	p.render(w, r, "place", map[string]any{
		"Title":       here.Name,
		"Nav":         "projects",
		"CSRF":        p.csrfFromRequest(r),
		"Filters":     newPageFilters(r, placeURL(slug), last, active, defaultLast, menus...),
		"Here":        here,
		"Slug":        slug,
		"Parent":      parentFolder(here, slug, opts),
		"Land":        fam.land(here),
		"RegionLand":  fam.region(here.Region),
		"RegionURL":   opts.RegionURL(here.Region),
		"RepoIcon":    providerIcon(here.Provider),
		"Figures":     placeFigures(sum, prev.sum(), total, compare),
		"Standing":    placeStanding(sum, rank, len(ranked), here.Slug == slug),
		"LastSeen":    lastSeen,
		"LastSeenRel": relativeTime(lastSeen),
		"Known":       known,
		"AllTimeURL":  withQuery(placeURL(slug), carry, "last", "all"),
		"Trend":       placeTrend(facts, since, until, fam.land(here)),
		"Days":        buildPlaceDays(facts, sessionsQuery),
		"DayLimit":    placeDays,
		"SessionsURL": withQuery("/sessions", sessionsQuery),
		"Agents":      agents,
		"Models":      models, "ModelCount": modelCount,
		"Tools": tools, "ToolsNote": toolsNote,
		"Devices": devices, "Profiles": profiles,
		"Sites":      placeSites(facts, slug, opts),
		"Neighbours": neighbours,
		"Map":        buildMap(regions, opts),
		"Window":     windowTitle(last),
		"HasData":    len(facts) > 0,
	})
}

// find looks a slug up in everything loaded so far and says when it was
// last active.
func (x *sessionIndex) find(slug string) (place, time.Time, bool) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	var out place
	var last time.Time
	for _, f := range x.facts {
		if !f.Place.Holds(slug) {
			continue
		}
		if out.Slug == "" {
			out = *f.Place
		}
		if f.End.After(last) {
			last = f.End
		}
	}
	return out, last, out.Slug != ""
}

func guessPlace(slug string) place {
	if slug == "~" || strings.HasPrefix(slug, "~/") || strings.HasPrefix(slug, rootMark+"/") {
		return folderPlace(slugLabel(slug))
	}
	region, name, ok := strings.Cut(slug, "/")
	if !ok {
		name = slug
	}
	return place{Region: region, Name: name, Slug: slug, Site: slug}
}

func parentFolder(here place, slug string, o mapOptions) *choice {
	cut := strings.LastIndex(slug, "/")
	if here.Slug == slug || cut < 0 {
		return nil
	}
	return &choice{Label: slugLabel(slug[:cut]), URL: o.PlaceURL(slug[:cut])}
}

func placeFigures(sum, prev, total *tally, compare bool) []figure {
	delta := func(m string) *kpiDelta {
		if !compare {
			return nil
		}
		return measureDelta(m, sum.amount(m), prev.amount(m))
	}
	spend, spendNote := spendFigure(sum)
	if sum.Cost.USD != nil {
		spendNote = formatShare(sum.usd(), total.usd()) + " of all spend"
		if sum.Cost.UnpricedTokens > 0 {
			spendNote += ", partly priced"
		}
	}
	return []figure{
		{Label: "Sessions", Value: formatPanelInt(sum.Sessions), Note: formatShare(float64(sum.Sessions), float64(total.Sessions)) + " of all sessions", Delta: delta(measureSessions)},
		{Label: "Hours", Value: formatHours(sum.Busy().Hours()), Note: "with a session running here", Delta: delta(measureHours)},
		{Label: "Tokens", Value: formatTokensCompact(sum.Tokens), Title: formatPanelInt(sum.Tokens), Note: formatShare(float64(sum.Tokens), float64(total.Tokens)) + " of all tokens", Delta: delta(measureTokens)},
		{Label: "Spend", Value: spend, Title: costSummaryLabel(sum.Cost), Note: spendNote, Delta: delta(measureSpend)},
	}
}

func placeStanding(sum *tally, rank, places int, whole bool) string {
	if sum.Sessions == 0 || rank == 0 || !whole {
		return ""
	}
	if rank == 1 {
		return "Your busiest project of " + formatPanelInt(int64(places))
	}
	return ordinal(rank) + " busiest of " + formatPanelInt(int64(places)) + " projects"
}

func placeTrend(facts []*fact, since, until time.Time, land string) regionTrend {
	tl := newTimeline(facts, since, until)
	out := tl.trend()
	out.Chart.Height, out.Chart.ValueSuffix = 120, " sessions"
	out.Chart.Datasets = []charts.Dataset{{Name: "sessions", Values: tl.values(facts, measureSessions), Class: land}}
	return out
}

func buildPlaceDays(facts []*fact, sessionsQuery url.Values) []placeDay {
	var out []placeDay
	for start := 0; start < len(facts) && len(out) < placeDays; {
		label := dayBucket(facts[start].Start)
		end := start
		for end < len(facts) && dayBucket(facts[end].Start) == label {
			end++
		}
		d := placeDay{Label: label, Sessions: dayCount(facts[start:end]), MoreURL: withQuery("/sessions", sessionsQuery)}
		batch := facts[start:end]
		start = end
		tops := make([]*fact, 0, len(batch))
		for _, f := range batch {
			if f.Parent == "" {
				tops = append(tops, f)
			}
		}
		if len(tops) == 0 {
			tops = batch
		}
		for i, f := range tops {
			if i == placeDaySessions {
				d.More = len(tops) - i
				break
			}
			d.Rows = append(d.Rows, newSessionLine(f, withQuery("/sessions", sessionsQuery, "session", f.ID)))
		}
		out = append(out, d)
	}
	return out
}

func dayCount(facts []*fact) string {
	if n := len(facts); subagentCount(facts) == 0 {
		return pluralizeInt(n, "session", "sessions")
	}
	return sessionsNote(facts)
}

// placeSites lists the exact folders behind a project, when there are more
// than one.
func placeSites(facts []*fact, slug string, o mapOptions) []barRow {
	counts := map[string]int64{}
	for _, f := range facts {
		site := f.Place.Site
		if !f.Place.Repo && len(site) > len(slug) {
			rest := strings.TrimPrefix(site, slug+"/")
			next, _, _ := strings.Cut(rest, "/")
			site = slug + "/" + next
		}
		counts[site]++
	}
	if len(counts) < 2 {
		return nil
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if counts[keys[i]] != counts[keys[j]] {
			return counts[keys[i]] > counts[keys[j]]
		}
		return keys[i] < keys[j]
	})
	out := make([]barRow, 0, len(keys))
	for _, k := range keys {
		s := barRow{
			Name: strings.TrimPrefix(k, slug+"/"), URL: o.PlaceURL(k), Value: formatPanelInt(counts[k]),
			Percent: float64(counts[k]) / float64(counts[keys[0]]) * 100,
		}
		if k == slug {
			s.Name, s.URL = "directly here", ""
		}
		out = append(out, s)
	}
	return out
}

// placeTools adds up the tools report over the project's exact remotes and
// folders. Only the busiest are asked for when there are many. window holds
// every project's sessions: the report of a folder also counts those that ran
// there and belong to a repository, so they are asked for too and taken off.
func (p *Panel) placeTools(r *http.Request, facts, window []*fact, since, until time.Time, c filterChoice) ([]barRow, string, error) {
	keys, count := countBy(facts, placeToolKeys, func(f *fact) string { return f.Raw }, func(k string) barRow { return barRow{Name: k} })
	kind := map[string]*fact{}
	for _, f := range facts {
		kind[f.Raw] = f
	}
	type part struct {
		resp *prosav1.GetReportResponse
		sign int64
	}
	var parts []*part
	var specs []reportSpec
	ask := func(sign int64, set func(*prosav1.GetReportRequest)) {
		req := dashboardReportRequest("tools", since, until, c.Agents, nil, c.Devices, c.Profiles)
		set(req)
		one := &part{sign: sign}
		parts = append(parts, one)
		specs = append(specs, reportSpec{name: "tools", req: req, dst: &one.resp})
	}
	for _, k := range keys {
		f := kind[k.Name]
		if f.Remote != "" {
			ask(1, func(req *prosav1.GetReportRequest) { req.ProjectRemote = k.Name })
			continue
		}
		folder := func(req *prosav1.GetReportRequest) { req.ProjectPath = k.Name }
		if f.Marker != "" {
			folder = func(req *prosav1.GetReportRequest) { req.ProjectMarker = k.Name }
		}
		ask(1, folder)
		taken := map[string]bool{}
		for _, o := range window {
			if o.Raw == k.Name || taken[o.Raw] || o.Path != k.Name && o.Marker != k.Name {
				continue
			}
			taken[o.Raw] = true
			ask(-1, func(req *prosav1.GetReportRequest) {
				folder(req)
				if o.Remote != "" {
					req.ProjectRemote = o.Remote
				} else {
					req.ProjectMarker = o.Marker
				}
			})
		}
	}
	if err := p.loadReports(r.Context(), specs); err != nil {
		return nil, "", err
	}
	uses := map[string]int64{}
	for _, one := range parts {
		for _, row := range one.resp.GetRows() {
			if len(row.Values) > 1 {
				uses[row.Values[0]] += one.sign * parsePanelInt(row.Values[1])
			}
		}
	}
	labels := make([]string, 0, len(uses))
	counts := make([]int64, 0, len(uses))
	for name, n := range uses {
		if n > 0 {
			labels, counts = append(labels, name), append(counts, n)
		}
	}
	note := ""
	if count > len(keys) {
		note = "From the " + formatPanelInt(int64(len(keys))) + " busiest of its " + formatPanelInt(int64(count)) + " folders"
	}
	return barsFromPairs(labels, counts, 10, formatPanelInt), note, nil
}
