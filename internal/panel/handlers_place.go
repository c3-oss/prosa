package panel

import (
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/charts"
)

const (
	placeDays        = 10
	placeDaySessions = 8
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
	l := langOf(r)
	r, machines := p.withDevices(r)
	q := r.URL.Query()
	last, defaultLast := p.resolvePageWindow(r, windowPagePlace)
	since, until, err := parseDashboardWindow(last, nowFn().UTC())
	if err != nil {
		p.badWindow(w, r)
		return
	}
	loadFrom, compare := since, last != "all"
	if compare {
		loadFrom = since.Add(-until.Sub(since))
	}
	held, err := p.memory(r.Context()).index.Read(r.Context(), loadFrom.Add(-openCutoff))
	if err != nil {
		slog.Error("place session index failed", "slug", slug, "err", err)
		p.unavailable(w, r, err)
		return
	}
	all := held.since(loadFrom.Add(-openCutoff))
	sel := pickFilters(q)
	sel.Projects = nil
	ff := factFilter{Agents: sel.Agents, Devices: sel.Devices, Profiles: sel.Profiles, Since: since, Until: until}
	inside := func(f *fact) bool { return f.Place.Holds(slug) }
	window := ff.pick(all)
	now, prev := window.where(inside).folded(held.up), selection{}
	facts := now.Facts
	if compare {
		pf := ff
		pf.Since, pf.Until = loadFrom, since.Add(-1)
		prev = pf.pick(all).where(inside)
	}

	here, lastSeen, known := held.find(slug)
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

	total := window.sum()
	measure := now.measure(measureSessions)
	if total.Sessions == 0 {
		measure = measureHours
	}
	places, regions := window.places(measure)
	names := make([]string, 0, len(regions))
	for _, rs := range regions {
		names = append(names, rs.Name)
	}
	if known {
		names = append(names, here.Region)
	}
	fam := p.familiesFor(r, names)
	sum := now.sum()

	carry := stripQuery(q, "region", "scale", "by", "project", "session", "page", "place")
	carry.Set("last", last)
	opts := mapOptions{
		l:       l,
		Measure: measure, Families: fam, Total: total.amount(measure), Here: here,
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
		if tools, err = p.placeTools(r, facts, since, until, sel); err != nil {
			slog.Warn("place tools report failed", "slug", slug, "err", err)
			toolsNote = l.T("The tool report did not load. Reload the page to try again.")
		}
	}
	if toolsNote == "" {
		toolsNote = notShown(l, facts, noToolCalls)
		if len(tools) > 0 {
			toolsNote = ""
			if unread(facts) > 0 {
				toolsNote = l.T("Of the sessions you can read.")
			}
		}
	}
	sessionsQuery := cloneValues(carry)
	sessionsQuery.Set("place", slug)
	agents, _ := countBy(l, facts, 8, func(f *fact) string { return f.Agent }, func(k string) barRow {
		return barRow{Name: displayAgent(k), URL: withQuery("/sessions", sessionsQuery, "agent", k)}
	})
	models, modelCount := countBy(l, facts, 8, factModel, func(k string) barRow {
		return barRow{Name: displayModel(l, k), Title: k}
	})
	devices, _ := countBy(l, facts, 6, func(f *fact) string { return f.DeviceID }, func(id string) barRow {
		return barRow{Name: machines.of(id), URL: withQuery("/sessions", sessionsQuery, "device", id)}
	})
	profiles, _ := countBy(l, facts, 6, func(f *fact) string { return f.Profile }, func(k string) barRow {
		return barRow{Name: k, URL: withQuery("/sessions", sessionsQuery, "profile", k)}
	})

	alone := allWith(l, agents, models, profiles, devices)
	if unread(facts) > 0 { // their profile and device are not known
		alone = allWith(l, agents, models, nil, nil)
	}
	active := buildDashboardActiveFilters(l, stripQuery(q, "project"), placeURL(slug), last, defaultLast, sel.Agents, nil, sel.Devices, sel.Profiles)
	menus := p.menus(r, sel, factFilter{Since: since, Until: until}.pick(all).where(inside).every(), machines)
	menus = append(menus[:1], menus[2:]...)

	p.render(w, r, "place", map[string]any{
		"Title":       here.label(l),
		"Nav":         "projects",
		"CSRF":        p.csrfFromRequest(r),
		"Filters":     newPageFilters(r, placeURL(slug), last, active, defaultLast, menus...),
		"Here":        here,
		"Name":        here.label(l),
		"Region":      regionName(l, here.Region),
		"Slug":        slug,
		"Parent":      parentFolder(here, slug, opts),
		"Land":        fam.land(here),
		"RegionLand":  fam.region(here.Region),
		"RegionURL":   opts.RegionURL(here.Region),
		"RepoIcon":    providerIcon(here.Provider),
		"Figures":     placeFigures(l, sum, prev.sum(), total, compare),
		"Standing":    placeStanding(viewerFrom(r.Context()).voice(l), rank, len(ranked), here.Slug == slug),
		"LastSeen":    lastSeen,
		"LastSeenRel": relativeTime(l, lastSeen),
		"Known":       known,
		"AllTimeURL":  withQuery(placeURL(slug), carry, "last", "all"),
		"Trend":       placeTrend(l, facts, since, until, fam.land(here)),
		"Days":        buildPlaceDays(l, facts, held.up, sessionsQuery),
		"DayLimit":    placeDays,
		"SessionsURL": withQuery("/sessions", sessionsQuery),
		"Alone":       alone,
		"Agents":      agents,
		"Models":      models, "ModelCount": modelCount,
		"Tools": tools, "ToolsNote": toolsNote,
		"Devices": devices, "Profiles": profiles,
		"Sites":      placeSites(l, facts, slug, opts),
		"Neighbours": neighbours,
		"Map":        buildMap(regions, opts),
		"Window":     windowTitle(l, last),
		"HasData":    !now.empty(),
	})
}

// find looks a slug up in everything loaded so far and says when it was
// last active.
func (s *sessionList) find(slug string) (place, time.Time, bool) {
	var out place
	var last time.Time
	for _, f := range s.started() {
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

func placeFigures(l *i18n.Locale, sum, prev, total *tally, compare bool) []figure {
	delta := func(m string) *kpiDelta {
		if !compare {
			return nil
		}
		return measureDelta(l, m, sum.amount(m), prev.amount(m))
	}
	spend, spendNote := spendFigure(l, sum)
	if sum.Cost.USD != nil {
		spendNote = l.T("{share} of all spend", "share", l.Share(sum.usd(), total.usd()))
		if sum.Cost.UnpricedTokens > 0 {
			spendNote += ", " + l.T("partly priced")
		}
	}
	return []figure{
		{Label: l.T("Sessions"), Value: l.Int(sum.Sessions), Note: l.T("{share} of all sessions", "share", l.Share(float64(sum.Sessions), float64(total.Sessions))), Delta: delta(measureSessions)},
		{Label: l.T("Hours"), Value: l.Hours(sum.Busy().Hours()), Note: l.T("with a session running here"), Delta: delta(measureHours)},
		{Label: l.T("Tokens"), Value: l.Compact(sum.Tokens), Title: l.Int(sum.Tokens), Note: l.T("{share} of all tokens", "share", l.Share(float64(sum.Tokens), float64(total.Tokens))), Delta: delta(measureTokens)},
		{Label: l.T("Spend"), Value: spend, Title: costSummaryLabel(l, sum.Cost), Note: spendNote, Delta: delta(measureSpend)},
	}
}

// allWith says in one line what every session here has in common, where a chart
// would have a single bar.
func allWith(l *i18n.Locale, agents, models, profiles, devices []barRow) string {
	var parts []string
	for _, side := range []struct {
		rows []barRow
		lead string
	}{
		{agents, i18n.Msg("in {name} // an agent")},
		{models, i18n.Msg("with {name} // a model")},
		{profiles, i18n.Msg("as {name} // a profile")},
		{devices, i18n.Msg("on {name} // a device")},
	} {
		if len(side.rows) == 1 && side.rows[0].Name != displayModel(l, noModel) {
			parts = append(parts, l.T(side.lead, "name", side.rows[0].Name))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return l.T("Every session here ran {how}. // how: in Codex, with GPT-5.5, on studio", "how", strings.Join(parts, ", "))
}

func placeStanding(l *i18n.Locale, rank, places int, whole bool) string {
	if rank == 0 || !whole {
		return ""
	}
	if rank == 1 {
		return l.T("Your busiest project of {n}", "n", places)
	}
	return l.T("{rank} busiest of {n} projects // rank: 3rd", "rank", l.Ordinal(rank), "n", places)
}

func placeTrend(l *i18n.Locale, facts []*fact, since, until time.Time, land string) regionTrend {
	tl := newTimeline(l, facts, since, until)
	out := tl.trend()
	out.Chart.Height = 120
	out.Chart.Datasets = []charts.Dataset{{Name: l.T("sessions // a series in a chart"), Values: tl.values(facts, measureSessions), Class: land}}
	return out
}

func buildPlaceDays(l *i18n.Locale, facts []*fact, up lineage, sessionsQuery url.Values) []placeDay {
	var out []placeDay
	for start := 0; start < len(facts) && len(out) < placeDays; {
		label := dayBucket(l, facts[start].Start)
		end := start
		for end < len(facts) && dayBucket(l, facts[end].Start) == label {
			end++
		}
		d := placeDay{Label: label, Sessions: dayCount(l, facts[start:end]), MoreURL: withQuery("/sessions", sessionsQuery)}
		batch := facts[start:end]
		start = end
		tops := make([]*fact, 0, len(batch))
		for _, f := range batch {
			if f.Parent == "" {
				tops = append(tops, f)
			}
		}
		if len(tops) == 0 {
			tops = standing(batch, up)
		}
		for i, f := range tops {
			if i == placeDaySessions {
				d.More = len(tops) - i
				break
			}
			d.Rows = append(d.Rows, newSessionLine(l, f, withQuery("/sessions", sessionsQuery, "session", f.ID)))
		}
		out = append(out, d)
	}
	return out
}

func dayCount(l *i18n.Locale, facts []*fact) string {
	if n := len(facts); subagentCount(facts) == 0 {
		return l.N(n, "{n} session|{n} sessions")
	}
	return sessionsNote(l, facts)
}

// placeSites lists the exact folders behind a project, when there are more
// than one.
func placeSites(l *i18n.Locale, facts []*fact, slug string, o mapOptions) []barRow {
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
			Name: strings.TrimPrefix(k, slug+"/"), URL: o.PlaceURL(k), Value: l.Int(counts[k]),
			Percent: float64(counts[k]) / float64(counts[keys[0]]) * 100,
		}
		if k == slug {
			s.Name, s.URL = l.T("directly here"), ""
		}
		out = append(out, s)
	}
	return out
}

// placeTools is the tools report over the exact remotes and folders of facts.
func (p *Panel) placeTools(r *http.Request, facts []*fact, since, until time.Time, c filterChoice) ([]barRow, error) {
	req := dashboardReportRequest("tools", since, until, c.Agents, nil, c.Devices, c.Profiles)
	seen := map[string]bool{}
	for _, f := range facts {
		if !seen[f.Raw] { // empty for a session without a project
			seen[f.Raw] = true
			req.Projects = append(req.Projects, f.Raw)
		}
	}
	slices.Sort(req.Projects)
	resp, err := p.report(r.Context(), req)
	if err != nil {
		return nil, err
	}
	return buildBarRows(langOf(r), resp.GetRows(), 10), nil
}
