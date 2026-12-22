package panel

import (
	"cmp"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/c3-oss/prosa/pkg/session"
)

// profileKey is one account of an agent, such as a second Claude Code login.
type profileKey struct{ Agent, Profile string }

func (k profileKey) compare(o profileKey) int {
	return cmp.Or(strings.Compare(k.Agent, o.Agent), strings.Compare(k.Profile, o.Profile))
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
	tokens                  int64
}

// profileDeviceRow is one device, agent and profile. Repeated is set when the
// row above is the same device.
type profileDeviceRow struct {
	Mark                    template.HTML
	Device, Agent, Profile  string
	DeviceURL, AgentURL     string
	ProfileURL              string
	Sessions, Tokens, Spend string
	Last, LastFull          string
	Repeated                bool
}

type profilesOverview struct {
	Figures []measureView
	Trend   regionTrend
	Rows    []profileRow
	Devices []profileDeviceRow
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
	Figures      []measureView
	Trend        regionTrend
	Projects     []fleetProject
	MoreProjects int
	ProjectsURL  string
	Models       []countRow
	ModelCount   int
	Devices      []countRow
	Latest       []fleetSession
	HasData      bool
}

// handleProfiles lists every agent and profile pair beside the detail of all
// of them, or of the one that ?agent= and ?profile= name.
func (p *Panel) handleProfiles(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	last, defaultLast := p.resolvePageWindow(r, windowPageProfiles)
	win, err := p.loadWindow(r, last)
	if err != nil {
		win.fail(w, err)
		return
	}
	c := pickFilters(q)
	deviceNames, lookup := p.deviceLookup(r)
	ff := factFilter{
		Agents: c.Agents, Projects: c.Projects, Devices: c.Devices, Profiles: c.Profiles,
		Since: win.Since, Until: win.Until, DeviceNames: lookup,
	}
	var one *profileKey
	if len(c.Agents) == 1 && len(c.Profiles) == 1 {
		one = &profileKey{c.Agents[0], c.Profiles[0]}
	}
	listed := ff
	if one != nil {
		listed.Agents, listed.Profiles = nil, nil
	}
	everyone := listed.apply(win.Facts)
	groups := groupFacts(everyone, profileOf, profileKey.compare)
	facts := everyone
	if one != nil {
		facts = ff.apply(everyone)
	}
	prev := win.before(ff)

	carry := stripQuery(q, "agent", "profile", "session", "page")
	carry.Set("last", last)
	profileURL := func(k profileKey) string {
		return withQuery("/profiles", carry, "agent", k.Agent, "profile", k.Profile)
	}
	lastUse := map[profileKey]time.Time{}
	for _, f := range p.index.loaded() {
		if k := profileOf(f); f.End.After(lastUse[k]) {
			lastUse[k] = f.End
		}
	}
	list, quiet := profileList(groups, lastUse, one, profileURL)
	if one == nil && (len(c.Agents) > 0 || len(c.Profiles) > 0) {
		quiet = nil
	}

	all := fleetLink{Name: "All profiles", Value: formatPanelInt(int64(len(everyone))), URL: withQuery("/profiles", carry), Current: one == nil}
	window := factFilter{Since: win.Since, Until: win.Until}.apply(win.Facts)
	menus := p.menus(r, c, busiestProjects(window), deviceNames, distinct(window, func(f *fact) string { return f.Profile }))
	data := map[string]any{
		"Title": "Profiles", "Nav": "profiles", "CSRF": p.csrfFromRequest(r),
		"All": all, "List": list, "Quiet": quiet, "Window": windowTitle(last),
	}
	if one == nil {
		active := buildDashboardActiveFilters(q, "/profiles", last, defaultLast, c.Agents, c.Projects, c.Devices, c.Profiles)
		data["Filters"] = newPageFilters(r, "/profiles", last, active, defaultLast, menus...)
		data["Overview"] = newProfilesOverview(facts, prev, win, lookup, last, profileURL)
	} else {
		// The list picks the agent and profile, so the menus leave them out.
		active := buildDashboardActiveFilters(q, "/profiles", last, defaultLast, nil, c.Projects, c.Devices, nil)
		filters := newPageFilters(r, "/profiles", last, active, defaultLast, menus[1], menus[3])
		if filters.Clear != "" {
			filters.Clear = withQuery("/profiles", url.Values{"last": {last}, "agent": {one.Agent}, "profile": {one.Profile}})
		}
		data["Filters"] = filters
		data["Title"] = one.label()
		data["One"] = p.newProfileDetail(r, *one, facts, prev, sumFacts(everyone), groups, win, lookup, carry, lastUse[*one])
	}
	p.render(w, r, "profiles", data)
}

// profileList splits the profiles into those active in the window and those
// last used before it.
func profileList(groups []factGroup[profileKey], lastUse map[profileKey]time.Time, one *profileKey, link func(profileKey) string) (list, quiet []fleetLink) {
	entry := func(k profileKey, value string) fleetLink {
		return fleetLink{
			Mark: fleetMark(k.Agent), Name: k.Profile, Note: displayAgent(k.Agent) + ", " + relativeTime(lastUse[k]),
			Value: value, URL: link(k), Current: one != nil && *one == k,
		}
	}
	listed := map[profileKey]bool{}
	for _, g := range groups {
		list = append(list, entry(g.Key, formatPanelInt(g.Sum.Sessions)))
		listed[g.Key] = true
	}
	rest := make([]profileKey, 0, len(lastUse))
	for k := range lastUse {
		if !listed[k] {
			rest = append(rest, k)
		}
	}
	slices.SortFunc(rest, func(a, b profileKey) int { return cmp.Or(lastUse[b].Compare(lastUse[a]), a.compare(b)) })
	for _, k := range rest {
		quiet = append(quiet, entry(k, ""))
	}
	return list, quiet
}

func newProfilesOverview(facts, prev []*fact, win factWindow, deviceNames map[string]string, last string, link func(profileKey) string) *profilesOverview {
	groups := groupFacts(facts, profileOf, profileKey.compare)
	before := groupFacts(prev, profileOf, profileKey.compare)
	total, was := sumFacts(facts), sumFacts(prev)
	outside := func(facts []*fact) (n int64) {
		for _, f := range facts {
			if f.Profile != session.DefaultProfile {
				n++
			}
		}
		return n
	}
	delta := func(now, before float64) *kpiDelta {
		if !win.Compare {
			return nil
		}
		return buildKPIDelta(now, before, deltaNeutral)
	}
	spend, spendNote := spendFigure(total)
	v := &profilesOverview{Figures: []measureView{
		{Label: "Active profiles", Value: formatPanelInt(int64(len(groups))), Delta: delta(float64(len(groups)), float64(len(before)))},
		{
			Label: "Sessions outside default", Value: formatShare(float64(outside(facts)), float64(total.Sessions)),
			Note: formatPanelInt(outside(facts)) + " of " + formatPanelInt(total.Sessions),
		},
		{Label: "Tokens", Value: formatTokensCompact(total.Tokens), Title: formatPanelInt(total.Tokens), Delta: delta(float64(total.Tokens), float64(was.Tokens))},
		{Label: "Spend", Value: spend, Title: costSummaryLabel(total.Cost), Note: spendNote, Delta: delta(total.usd(), was.usd())},
	}}

	series := make([]fleetSeries, 0, len(groups))
	var most int64
	for i, g := range groups {
		s := fleetSeries{Name: g.Key.label(), Class: seriesClass(i), URL: link(g.Key), Facts: g.Facts}
		if len(groups) > fleetSeriesLimit+1 && i >= fleetSeriesLimit {
			s.Class = fleetNeutralSeries
		}
		series = append(series, s)
		most = max(most, g.Sum.Tokens)
		spend, _ := spendFigure(g.Sum)
		v.Rows = append(v.Rows, profileRow{
			Mark: fleetMark(g.Key.Agent), Name: g.Key.Profile, Agent: displayAgent(g.Key.Agent), Class: s.Class, URL: s.URL,
			Sessions: formatPanelInt(g.Sum.Sessions), Tokens: formatTokensCompact(g.Sum.Tokens),
			Spend: spend, SpendFull: costSummaryLabel(g.Sum.Cost), tokens: g.Sum.Tokens,
		})
	}
	v.Trend = fleetTrend(facts, win.Since, win.Until, series)
	for i := range v.Rows {
		v.Rows[i].Percent = percentOf(v.Rows[i].tokens, most)
	}
	slices.SortStableFunc(v.Rows, func(a, b profileRow) int { return cmp.Compare(b.tokens, a.tokens) })
	v.Devices = profileDevices(facts, deviceNames, last)
	return v
}

func profileDevices(facts []*fact, names map[string]string, last string) []profileDeviceRow {
	device := func(f *fact) string { return firstNonEmpty(names[f.DeviceID], f.DeviceID) }
	link := func(key, value string) string {
		return "/sessions?" + url.Values{key: {value}, "last": {last}}.Encode()
	}
	var out []profileDeviceRow
	for _, d := range groupFacts(facts, device, strings.Compare) {
		for i, g := range groupFacts(d.Facts, profileOf, profileKey.compare) {
			out = append(out, profileDeviceRow{
				Mark: fleetMark(g.Key.Agent), Device: d.Key, Agent: displayAgent(g.Key.Agent), Profile: g.Key.Profile,
				DeviceURL: link("device", d.Key), AgentURL: link("agent", g.Key.Agent), ProfileURL: link("profile", g.Key.Profile),
				Sessions: formatPanelInt(g.Sum.Sessions), Tokens: formatTokensCompact(g.Sum.Tokens), Spend: costSummaryLabel(g.Sum.Cost),
				Last: relativeTime(g.Sum.Last), LastFull: g.Sum.Last.In(time.Local).Format("2006-01-02 15:04"), Repeated: i > 0,
			})
		}
	}
	return out
}

func (p *Panel) newProfileDetail(r *http.Request, k profileKey, facts, prev []*fact, total *tally, groups []factGroup[profileKey], win factWindow, deviceNames map[string]string, carry url.Values, lastUse time.Time) *profileDetail {
	query := cloneValues(carry)
	query.Set("agent", k.Agent)
	query.Set("profile", k.Profile)
	places, regions := sumPlaces(facts, measureSessions)
	fam := p.familiesFor(r, regionNames(regions))
	sum := sumFacts(facts)
	d := &profileDetail{
		Mark: fleetMark(k.Agent), Name: k.Profile, Agent: displayAgent(k.Agent), HasData: len(facts) > 0,
		Last: relativeTime(lastUse), SessionsURL: withQuery("/sessions", query), AllTimeURL: withQuery("/profiles", query, "last", "all"),
		Figures:     fleetFigures(sum, sumFacts(prev), total, win.Compare),
		Projects:    fleetProjects(places, fam, fleetProjectLimit, query),
		ProjectsURL: withQuery("/projects", query), MoreProjects: max(0, len(places)-fleetProjectLimit),
		Latest: latestSessions(facts, fam, fleetSessionLimit, query),
	}
	if !lastUse.IsZero() {
		d.LastFull = lastUse.In(time.Local).Format("2006-01-02 15:04")
	}
	for i, g := range groups {
		if g.Key == k && len(groups) > 1 {
			d.Standing = "Busiest of " + pluralizeInt(len(groups), "profile", "profiles")
			if i > 0 {
				d.Standing = ordinal(i+1) + " busiest of " + pluralizeInt(len(groups), "profile", "profiles")
			}
		}
	}
	d.Trend = placeSeries(facts, places, win, fam, query)
	d.Models, d.ModelCount = countBy(facts, 8, func(f *fact) string { return f.Model }, func(m string) countRow {
		return countRow{Name: displayModel(m), Title: m}
	})
	d.Devices, _ = countBy(facts, 6, func(f *fact) string { return firstNonEmpty(deviceNames[f.DeviceID], f.DeviceID) }, func(name string) countRow {
		return countRow{Name: name, URL: withQuery("/sessions", query, "device", name)}
	})
	names := make([]string, 0, len(d.Devices))
	for _, row := range d.Devices {
		names = append(names, row.Name)
	}
	d.On = joinWords(names)
	return d
}

// placeSeries stacks sessions over time by project, in the map's colors.
func placeSeries(facts []*fact, places []*placeSum, win factWindow, fam *families, query url.Values) regionTrend {
	by := map[string][]*fact{}
	for _, f := range facts {
		by[f.Place.Slug] = append(by[f.Place.Slug], f)
	}
	series := make([]fleetSeries, 0, len(places))
	for _, ps := range places {
		series = append(series, fleetSeries{
			Name: ps.Name, Class: fam.land(ps.place), Facts: by[ps.Slug],
			URL: withQuery("/sessions", query, "place", ps.Slug),
		})
	}
	return fleetTrend(facts, win.Since, win.Until, series)
}

func joinWords(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}
