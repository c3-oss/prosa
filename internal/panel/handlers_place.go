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
	"github.com/c3-oss/prosa/internal/panel/render"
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
	Rows     []placeSession
	More     int
	MoreURL  string
}

type placeSession struct {
	Clock, Title, Full, URL string
	Plain                   bool
	Agent, Duration         string
	Tokens, Cost            string
	Subagents               int64
}

type placeSite struct {
	Label, URL string
	Value      string
	Percent    float64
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
	now := nowFn().UTC()
	last, defaultLast := p.resolvePageWindow(r, windowPagePlace)
	since, until, err := parseDashboardWindow(last, now)
	if err != nil {
		http.Error(w, "bad last= "+err.Error(), http.StatusBadRequest)
		return
	}
	loadFrom, compare := since, last != "all"
	if compare {
		loadFrom = since.Add(-until.Sub(since))
	}
	all, err := p.index.Facts(r.Context(), loadFrom)
	if err != nil {
		slog.Error("place session index failed", "slug", slug, "err", err)
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	choice := pickFilters(q)
	choice.Projects = nil
	deviceNames, lookup := p.deviceLookup(r)
	ff := factFilter{
		Agents: choice.Agents, Devices: choice.Devices, Profiles: choice.Profiles,
		Since: since, Until: until, DeviceNames: lookup,
	}
	window := ff.apply(all)
	var facts, prev []*fact
	for _, f := range window {
		if f.Place.Holds(slug) {
			facts = append(facts, f)
		}
	}
	if compare {
		pf := ff
		pf.Since, pf.Until = loadFrom, since
		for _, f := range pf.apply(all) {
			if f.Place.Holds(slug) {
				prev = append(prev, f)
			}
		}
	}

	here, lastSeen, known := p.index.find(slug)
	if !known {
		here = guessPlace(slug)
	}
	if here.Slug != slug {
		here.Name = slug[strings.LastIndex(slug, "/")+1:]
		here.RepoURL, here.Provider = "", ""
	}

	places, regions := sumPlaces(window, measureSessions)
	names := make([]string, 0, len(regions))
	for _, rs := range regions {
		names = append(names, rs.Name)
	}
	fam := p.familiesFor(r, append(names, here.Region))
	total := sumFacts(window)
	sum := sumFacts(facts)

	carry := stripQuery(q, "region", "scale", "by", "project", "session", "page", "place")
	carry.Set("last", last)
	opts := mapOptions{
		Measure: measureSessions, Families: fam, Total: float64(total.Sessions), Here: here,
		PlaceURL:  func(s string) string { return withQuery(placeURL(s), carry) },
		RegionURL: func(name string) string { return withQuery("/projects", carry, "region", name) },
	}
	rank := 0
	var neighbours []indexRow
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
		if tools, toolsNote, err = p.placeTools(r, facts, since, until, choice); err != nil {
			slog.Warn("place tools report failed", "slug", slug, "err", err)
			toolsNote = "The tool report did not load. Reload the page to try again."
		}
	}
	sessionsQuery := cloneValues(carry)
	sessionsQuery.Set("place", slug)
	agents, _ := countBy(facts, 8, func(f *fact) string { return f.Agent }, func(k string) countRow {
		return countRow{Name: displayAgent(k), URL: withQuery("/sessions", sessionsQuery, "agent", k)}
	})
	models, modelCount := countBy(facts, 8, func(f *fact) string { return f.Model }, func(k string) countRow {
		return countRow{Name: displayModel(k), Title: k}
	})
	devices, _ := countBy(facts, 6, func(f *fact) string { return firstNonEmpty(lookup[f.DeviceID], f.DeviceID) }, func(k string) countRow {
		return countRow{Name: k, URL: withQuery("/sessions", sessionsQuery, "device", k)}
	})
	profiles, _ := countBy(facts, 6, func(f *fact) string { return f.Profile }, func(k string) countRow {
		return countRow{Name: k, URL: withQuery("/sessions", sessionsQuery, "profile", k)}
	})

	active := buildDashboardActiveFilters(stripQuery(q, "project"), here.URL(), last, defaultLast, choice.Agents, nil, choice.Devices, choice.Profiles)
	menus := p.menus(r, choice, nil, deviceNames, distinct(all, func(f *fact) string { return f.Profile }))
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
		"Figures":     placeFigures(sum, sumFacts(prev), total, compare),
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
	if strings.HasPrefix(slug, "~") {
		return folderPlace(slug)
	}
	region, name, ok := strings.Cut(slug, "/")
	if !ok {
		name = slug
	}
	return place{Region: region, Name: name, Slug: slug, Site: slug}
}

func parentFolder(here place, slug string, o mapOptions) *placeSite {
	if here.Slug == slug {
		return nil
	}
	up := slug[:strings.LastIndex(slug, "/")]
	return &placeSite{Label: up, URL: o.PlaceURL(up)}
}

func placeFigures(sum, prev, total *tally, compare bool) []measureView {
	delta := func(m string) *kpiDelta {
		if !compare {
			return nil
		}
		return buildKPIDelta(sum.amount(m), prev.amount(m), deltaNeutral)
	}
	spend, spendNote := "n/a", "no priced tokens"
	if sum.Cost.USD != nil {
		spend = formatUSDShort(sum.usd())
		spendNote = formatShare(sum.usd(), total.usd()) + " of all spend"
		if sum.Cost.UnpricedTokens > 0 {
			spendNote += ", partly priced"
		}
	}
	return []measureView{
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
			d.Rows = append(d.Rows, newPlaceSession(f, sessionsQuery))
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

func newPlaceSession(f *fact, q url.Values) placeSession {
	title, plain := promptTitle(f.Prompt)
	return placeSession{
		Clock: f.Start.In(time.Local).Format("15:04"), Title: title, Plain: plain, Full: f.Prompt,
		URL: withQuery("/sessions", q, "session", f.ID), Agent: displayAgent(f.Agent),
		Duration: render.HumanDuration(f.End.Sub(f.Start)), Tokens: formatTokensCompact(f.Tokens),
		Cost: costSummaryLabel(f.Cost), Subagents: f.Children,
	}
}

// placeSites lists the exact folders behind a project, when there are more
// than one.
func placeSites(facts []*fact, slug string, o mapOptions) []placeSite {
	counts := map[string]int64{}
	for _, f := range facts {
		site := f.Place.Site
		if f.Remote == "" && len(site) > len(slug) {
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
	out := make([]placeSite, 0, len(keys))
	for _, k := range keys {
		s := placeSite{
			Label: strings.TrimPrefix(k, slug+"/"), URL: o.PlaceURL(k), Value: formatPanelInt(counts[k]),
			Percent: float64(counts[k]) / float64(counts[keys[0]]) * 100,
		}
		if k == slug {
			s.Label, s.URL = "directly here", ""
		}
		out = append(out, s)
	}
	return out
}

// placeTools adds up the tools report over the project's exact remotes and
// folders. Only the busiest are asked for when there are many.
func (p *Panel) placeTools(r *http.Request, facts []*fact, since, until time.Time, c filterChoice) ([]barRow, string, error) {
	keys, count := countBy(facts, placeToolKeys, func(f *fact) string { return f.Raw }, func(k string) countRow { return countRow{Name: k} })
	kind := map[string]*fact{}
	for _, f := range facts {
		kind[f.Raw] = f
	}
	out := make([]*prosav1.GetReportResponse, len(keys))
	specs := make([]reportSpec, 0, len(keys))
	for i, k := range keys {
		req := dashboardReportRequest("tools", since, until, c.Agents, nil, c.Devices, c.Profiles)
		switch f := kind[k.Name]; {
		case f.Remote != "":
			req.ProjectRemote = k.Name
		case f.Marker != "":
			req.ProjectMarker = k.Name
		default:
			req.ProjectPath = k.Name
		}
		specs = append(specs, reportSpec{"tools", req, &out[i]})
	}
	if err := p.loadReports(r.Context(), specs); err != nil {
		return nil, "", err
	}
	uses := map[string]int64{}
	for _, resp := range out {
		for _, row := range resp.GetRows() {
			if len(row.Values) > 1 {
				uses[row.Values[0]] += parsePanelInt(row.Values[1])
			}
		}
	}
	labels := make([]string, 0, len(uses))
	counts := make([]int64, 0, len(uses))
	for name, n := range uses {
		labels, counts = append(labels, name), append(counts, n)
	}
	note := ""
	if count > len(keys) {
		note = "From the " + formatPanelInt(int64(len(keys))) + " busiest of its " + formatPanelInt(int64(count)) + " folders"
	}
	return barsFromPairs(labels, counts, 10, formatPanelInt), note, nil
}
