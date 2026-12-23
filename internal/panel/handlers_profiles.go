package panel

import (
	"cmp"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/pkg/session"
)

// profileKey is one account of an agent, such as a second Claude Code login.
type profileKey struct{ Agent, Profile string }

// profilesByName orders the profiles of each agent the way readers look them up.
func profilesByName(l *i18n.Locale) func(a, b profileKey) int {
	return func(a, b profileKey) int {
		return cmp.Or(strings.Compare(a.Agent, b.Agent), l.Compare(a.Profile, b.Profile))
	}
}

func (k profileKey) label() string { return displayAgent(k.Agent) + " / " + k.Profile }

func profileOf(f *fact) profileKey { return profileKey{f.Agent, f.Profile} }

// profileRow is one profile of the tokens and spend ranking.
type profileRow struct {
	Mark                    template.HTML
	Name, Agent, Class, URL string
	Sessions, Tokens        string
	Spend, SpendFull        string
	Percent                 float64
	TokensN                 int64  // to sort by
	SpendN                  string // to sort by
}

// profileDeviceRow is one device, agent and profile. Repeated is set when the
// row above is the same device.
type profileDeviceRow struct {
	Mark                   template.HTML
	Device, Agent, Profile string
	DeviceURL, AgentURL    string
	ProfileURL             string
	Sessions, Tokens       string
	Spend, SpendFull       string
	Last, LastFull         string
	Repeated               bool
}

type profilesOverview struct {
	HasData     bool
	Started     bool
	Figures     []figure
	Trend       regionTrend
	Rows        []profileRow
	Devices     []profileDeviceRow
	ManyDevices bool
	Hours       []barRow // by profile, when no session started
}

type profileDetail struct {
	Mark         template.HTML
	Name, Agent  string
	On           string
	Standing     string
	Last         string
	LastFull     string
	SessionsURL  string
	AllTimeURL   string
	Figures      []figure
	Trend        regionTrend
	Projects     []projectRow
	MoreProjects int
	ProjectsURL  string
	Models       []barRow
	ModelCount   int
	Devices      []barRow
	Latest       []sessionLine
	HasData      bool
	Started      bool
}

// handleProfiles lists every agent and profile pair beside the detail of all
// of them, or of the one that ?agent= and ?profile= name.
func (p *Panel) handleProfiles(w http.ResponseWriter, r *http.Request) {
	l := langOf(r)
	r, devices := p.withDevices(r)
	q := r.URL.Query()
	last, defaultLast := p.resolvePageWindow(r, windowPageProfiles)
	win, err := p.loadWindow(r, last, nil)
	if err != nil {
		p.windowFailed(w, r, win, err)
		return
	}
	c := pickFilters(q)
	ff := factFilter{
		Agents: c.Agents, Projects: c.Projects, Devices: c.Devices, Profiles: c.Profiles, Since: win.Since, Until: win.Until,
	}
	var one *profileKey
	if len(c.Agents) == 1 && len(c.Profiles) == 1 {
		one = &profileKey{c.Agents[0], c.Profiles[0]}
	}
	listed := ff
	if one != nil {
		listed.Agents, listed.Profiles = nil, nil
	}
	everyone, mine := win.now(listed), win.now(ff)
	groups := groupSelection(everyone, profileOf, profilesByName(l))
	prev := win.before(ff)

	carry := stripQuery(q, "agent", "profile", "session", "page")
	carry.Set("last", last)
	profileURL := func(k profileKey) string {
		return withQuery("/profiles", carry, "agent", k.Agent, "profile", k.Profile)
	}
	lastUse := map[profileKey]time.Time{}
	for _, f := range win.held.started() {
		if k := profileOf(f); f.End.After(lastUse[k]) {
			lastUse[k] = f.End
		}
	}
	list, quiet := profileList(l, groups, lastUse, one, profileURL)
	if one == nil && (len(c.Agents) > 0 || len(c.Profiles) > 0) {
		quiet = nil
	}

	all := sideItem{Name: l.T("All profiles"), Value: startedOrRan(l, everyone.sum()), URL: withQuery("/profiles", carry), Current: one == nil}
	window := win.now(factFilter{}).every()
	menus := p.menus(r, c, window, devices)
	data := map[string]any{
		"Title": l.T("Profiles"), "Nav": "profiles", "CSRF": p.csrfFromRequest(r),
		"All": all, "List": list, "Quiet": quiet, "Window": windowTitle(l, last),
	}
	if one == nil {
		active := buildDashboardActiveFilters(l, q, "/profiles", last, defaultLast, c.Agents, c.Projects, c.Devices, c.Profiles)
		menus = slices.DeleteFunc(menus, func(m filterMenu) bool { return m.Param == "profile" && !m.Active })
		data["Filters"] = newPageFilters(r, "/profiles", last, active, defaultLast, menus...)
		data["Overview"] = newProfilesOverview(l, mine, prev, win, devices, profileURL, withLast(q, last))
	} else {
		// The list picks the agent and profile, so the menus leave them out.
		active := buildDashboardActiveFilters(l, q, "/profiles", last, defaultLast, nil, c.Projects, c.Devices, nil)
		filters := newPageFilters(r, "/profiles", last, active, defaultLast, menus[1], menus[3])
		if filters.Clear != "" {
			filters.Clear = withQuery("/profiles", url.Values{"last": {last}, "agent": {one.Agent}, "profile": {one.Profile}})
		}
		data["Filters"] = filters
		data["Title"] = one.label()
		data["One"] = p.newProfileDetail(r, *one, mine, prev, everyone.sum(), groups, win, devices, carry, lastUse[*one])
	}
	p.render(w, r, "profiles", data)
}

// profileList splits the profiles into those active in the window and those
// last used before it.
func profileList(l *i18n.Locale, groups []factGroup[profileKey], lastUse map[profileKey]time.Time, one *profileKey, link func(profileKey) string) (list, quiet []sideItem) {
	entry := func(k profileKey, value string) sideItem {
		return sideItem{
			Mark: agentMark(k.Agent), Name: k.Profile, Note: displayAgent(k.Agent) + ", " + relativeTime(l, lastUse[k]),
			Value: value, URL: link(k), Current: one != nil && *one == k,
		}
	}
	listed := map[profileKey]bool{}
	for _, g := range groups {
		list = append(list, entry(g.Key, startedOrRan(l, g.Sum)))
		listed[g.Key] = true
	}
	rest := make([]profileKey, 0, len(lastUse))
	for k := range lastUse {
		if !listed[k] {
			rest = append(rest, k)
		}
	}
	slices.SortFunc(rest, func(a, b profileKey) int { return cmp.Or(lastUse[b].Compare(lastUse[a]), profilesByName(l)(a, b)) })
	for _, k := range rest {
		quiet = append(quiet, entry(k, ""))
	}
	return list, quiet
}

func newProfilesOverview(l *i18n.Locale, now, prev selection, win factWindow, devices deviceNames, link func(profileKey) string, query url.Values) *profilesOverview {
	facts := now.Facts
	groups := groupFacts(facts, profileOf, profilesByName(l))
	active := func(s selection) int { return len(groupSelection(s, profileOf, profilesByName(l))) }
	total, was := now.sum(), prev.sum()
	outside := func(facts []*fact) (n int64) {
		for _, f := range facts {
			if f.Profile != session.DefaultProfile {
				n++
			}
		}
		return n
	}
	delta := func(measure string, now, before float64) *kpiDelta {
		if !win.Compare {
			return nil
		}
		return measureDelta(l, measure, now, before)
	}
	spend, spendNote := spendFigure(l, total)
	v := &profilesOverview{HasData: !now.empty(), Started: len(facts) > 0, Figures: []figure{
		{Label: l.T("Active profiles"), Value: l.Int(int64(active(now))), Delta: delta("", float64(active(now)), float64(active(prev)))},
		{
			Label: l.T("Sessions outside default // default is the name of a profile"), Value: l.Share(float64(outside(facts)), float64(total.Sessions)),
			Note: l.T("{part} of {whole}", "part", outside(facts), "whole", total.Sessions),
		},
		{Label: l.T("Tokens"), Value: l.Compact(total.Tokens), Title: l.Int(total.Tokens), Delta: delta(measureTokens, float64(total.Tokens), float64(was.Tokens))},
		{Label: l.T("Spend"), Value: spend, Title: costSummaryLabel(l, total.Cost), Note: spendNote, Delta: delta(measureSpend, total.usd(), was.usd())},
	}}

	if !v.Started {
		v.Figures = []figure{v.Figures[0], {
			Label: l.T("Hours"), Value: l.Hours(total.Busy().Hours()), Note: l.T("with a session running"), Delta: delta(measureHours, total.Busy().Hours(), was.Busy().Hours()),
		}}
		running := groupSelection(now, profileOf, profilesByName(l))
		slices.SortStableFunc(running, func(a, b factGroup[profileKey]) int { return cmp.Compare(b.Sum.Busy(), a.Sum.Busy()) })
		for _, g := range running {
			v.Hours = append(v.Hours, barRow{
				Name: g.Key.label(), Value: l.Hours(g.Sum.Busy().Hours()), URL: link(g.Key), Percent: percentOf(int64(g.Sum.Busy()), int64(running[0].Sum.Busy())),
			})
		}
	}
	series := make([]fleetSeries, 0, len(groups))
	var most int64
	for i, g := range groups {
		s := fleetSeries{Name: g.Key.label(), Class: seriesClass(i), URL: link(g.Key), Facts: g.Facts}
		if len(groups) > fleetSeriesLimit+1 && i >= fleetSeriesLimit {
			s.Class = fleetNeutralSeries
		}
		series = append(series, s)
		most = max(most, g.Sum.Tokens)
		v.Rows = append(v.Rows, profileRow{
			Mark: agentMark(g.Key.Agent), Name: g.Key.Profile, Agent: displayAgent(g.Key.Agent), Class: s.Class, URL: s.URL,
			Sessions: l.Int(g.Sum.Sessions), Tokens: l.Compact(g.Sum.Tokens),
			Spend: spendLabel(l, g.Sum.Cost), SpendFull: costSummaryLabel(l, g.Sum.Cost),
			TokensN: g.Sum.Tokens, SpendN: exactCost(g.Sum.Cost),
		})
	}
	v.Trend = fleetTrend(l, facts, win.Since, win.Until, series)
	for i := range v.Rows {
		v.Rows[i].Percent = percentOf(v.Rows[i].TokensN, most)
	}
	slices.SortStableFunc(v.Rows, func(a, b profileRow) int { return cmp.Compare(b.TokensN, a.TokensN) })
	v.Devices = profileDevices(l, facts, devices, query)
	v.ManyDevices = len(distinct(facts, func(f *fact) string { return f.DeviceID })) > 1
	return v
}

func withLast(q url.Values, last string) url.Values {
	out := stripQuery(q, "session", "page")
	out.Set("last", last)
	return out
}

// profileDevices counts by device, agent and profile. Each name of a row
// narrows the page's filters further than the one before it.
func profileDevices(l *i18n.Locale, facts []*fact, devices deviceNames, query url.Values) []profileDeviceRow {
	link := func(set ...string) string { return withQuery("/sessions", query, set...) }
	var out []profileDeviceRow
	for _, d := range groupFacts(facts, func(f *fact) string { return f.DeviceID }, devices.byName(l)) {
		for i, g := range groupFacts(d.Facts, profileOf, profilesByName(l)) {
			out = append(out, profileDeviceRow{
				Mark: agentMark(g.Key.Agent), Device: devices.of(d.Key), Agent: displayAgent(g.Key.Agent), Profile: g.Key.Profile,
				DeviceURL: link("device", d.Key), AgentURL: link("device", d.Key, "agent", g.Key.Agent),
				ProfileURL: link("device", d.Key, "agent", g.Key.Agent, "profile", g.Key.Profile),
				Sessions:   l.Int(g.Sum.Sessions), Tokens: l.Compact(g.Sum.Tokens), Spend: spendLabel(l, g.Sum.Cost), SpendFull: costSummaryLabel(l, g.Sum.Cost),
				Last: relativeTime(l, g.Sum.Last), LastFull: stamp(l, g.Sum.Last), Repeated: i > 0,
			})
		}
	}
	return out
}

func (p *Panel) newProfileDetail(r *http.Request, k profileKey, now, prev selection, total *tally, groups []factGroup[profileKey], win factWindow, devices deviceNames, carry url.Values, lastUse time.Time) *profileDetail {
	l, query := langOf(r), cloneValues(carry)
	query.Set("agent", k.Agent)
	query.Set("profile", k.Profile)
	facts := now.Facts
	places, regions := now.places(measureSessions)
	fam := p.familiesFor(r, regionNames(regions))
	d := &profileDetail{
		Mark: agentMark(k.Agent), Name: k.Profile, Agent: displayAgent(k.Agent), HasData: !now.empty(), Started: len(facts) > 0,
		Last: relativeTime(l, lastUse), SessionsURL: withQuery("/sessions", query), AllTimeURL: withQuery("/profiles", query, "last", "all"),
		Figures:     fleetFigures(l, now.sum(), prev.sum(), total, win.Compare),
		Projects:    fleetProjects(l, places, fam, fleetProjectLimit, query),
		ProjectsURL: withQuery("/projects", query), MoreProjects: max(0, len(places)-fleetProjectLimit),
		Latest: latestSessions(l, facts, fam, fleetSessionLimit, query),
	}
	if !lastUse.IsZero() {
		d.LastFull = stamp(l, lastUse)
	}
	for i, g := range groups {
		if g.Key == k && len(groups) > 1 {
			d.Standing = l.T("Your busiest profile of {n}", "n", len(groups))
			if i > 0 {
				d.Standing = l.T("{rank} busiest of {n} profiles // rank: 3rd", "rank", l.Ordinal(i+1), "n", len(groups))
			}
		}
	}
	d.Trend = placeSeries(l, facts, places, win, fam, query)
	d.Models, d.ModelCount = countBy(l, facts, 8, factModel, func(m string) barRow {
		return barRow{Name: displayModel(l, m), Title: m}
	})
	d.Devices, _ = countBy(l, facts, 6, func(f *fact) string { return f.DeviceID }, func(id string) barRow {
		return barRow{Name: devices.of(id), URL: withQuery("/sessions", query, "device", id)}
	})
	names := make([]string, 0, len(d.Devices))
	for _, row := range d.Devices {
		names = append(names, row.Name)
	}
	d.On = l.List(names)
	return d
}

// placeSeries stacks sessions over time by project, in the map's colors.
func placeSeries(l *i18n.Locale, facts []*fact, places []*placeSum, win factWindow, fam *families, query url.Values) regionTrend {
	by := map[string][]*fact{}
	for _, f := range facts {
		by[f.Place.Slug] = append(by[f.Place.Slug], f)
	}
	series := make([]fleetSeries, 0, len(places))
	for _, ps := range places {
		series = append(series, fleetSeries{
			Name: ps.label(l), Class: fam.land(ps.place), Facts: by[ps.Slug],
			URL: withQuery("/sessions", query, "place", ps.Slug),
		})
	}
	return fleetTrend(l, facts, win.Since, win.Until, series)
}
