package panel

import (
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"
)

// calLookBack is how many days before the period sessions are loaded from, so
// one left open for weeks still shows.
const calLookBack = 31

// calFigure is one figure of the period above the calendar.
type calFigure struct {
	Label, Value, Title, Note string
	Delta                     *kpiDelta
}

// handleCalendar renders the work of a day, week, month or year at the time it
// happened, from the session index.
func (p *Panel) handleCalendar(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	per := newCalPeriod(p.calendarView(r), q.Get("date"), nowFn())
	loadFrom := per.PrevStart.AddDate(0, 0, -calLookBack).UTC()
	all, err := p.index.Facts(r.Context(), loadFrom)
	if err != nil {
		slog.Error("calendar session index failed", "err", err)
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	choice := pickFilters(q)
	deviceNames, lookup := p.deviceLookup(r)
	facts := factFilter{
		Agents: choice.Agents, Projects: choice.Projects, Devices: choice.Devices, Profiles: choice.Profiles,
		Since: loadFrom, DeviceNames: lookup,
	}.apply(all)
	window := factsBetween(all, per.Start, per.End)
	own := factsBetween(facts, per.Start, per.End)

	_, regions := sumPlaces(own, measureSessions)
	names := make([]string, 0, len(regions))
	for _, rs := range regions {
		names = append(names, rs.Name)
	}
	links := calLinks{q: stripQuery(q, "session", "page", "last"), today: per.Today}
	d := &calDrawing{
		period: per, work: newCalWork(facts), fam: p.familiesFor(r, names), links: links,
		carry: stripQuery(links.q, "view", "date", "project"),
	}
	segs := d.work.segments(per.Start, per.End)

	data := map[string]any{
		"Title":   "Calendar",
		"Nav":     "calendar",
		"CSRF":    p.csrfFromRequest(r),
		"Heading": per.Title(),
		"View":    per.View,
		"Steps":   links.nav(per),
		"Filters": p.calendarFilters(r, per, links, choice, deviceNames, window),
		"Figures": d.figures(own, factsBetween(facts, per.PrevStart, per.PrevTo)),
		"Before":  per.Before(),
		"Shares":  d.shares(segs),
		"Empty":   len(own) == 0 && len(segs) == 0 && len(d.work.openIn(per.Start, per.End)) == 0,
	}
	switch per.View {
	case calMonth:
		data["Month"] = d.month(per.Start, segs, 3)
	case calYear:
		months := make([]calMonthView, 0, 12)
		for m := per.Start; m.Before(per.End); m = m.AddDate(0, 1, 0) {
			months = append(months, d.month(m, segs, 1))
		}
		data["Months"] = months
	default:
		data["Grid"] = d.grid()
	}
	p.render(w, r, "calendar", data)
}

// calendarView resolves ?view=, then the saved view. A link to a given date
// leaves the saved view alone.
func (p *Panel) calendarView(r *http.Request) string {
	view := r.URL.Query().Get("view")
	s, ok := p.cookie.FromRequest(r)
	if !ok {
		return calWeek
	}
	if validCalView(view) {
		if r.URL.Query().Get("date") == "" {
			p.setPreference(r.Context(), s.Email, calendarViewKey, view)
		}
		return view
	}
	prefs, err := p.preferencesFor(r.Context(), s.Email)
	if err != nil {
		slog.Warn("preferences.get failed", "email", s.Email, "err", err)
	}
	if v := prefs[calendarViewKey]; validCalView(v) {
		return v
	}
	return calWeek
}

func (p *Panel) calendarFilters(r *http.Request, per calPeriod, links calLinks, c filterChoice, devices []string, window []*fact) pageFilters {
	active := buildDashboardActiveFilters(links.q, "/calendar", "", "", c.Agents, c.Projects, c.Devices, c.Profiles)
	menus := p.menus(r, c, busiestProjects(window), devices, distinct(window, func(f *fact) string { return f.Profile }))
	pf := newPageFilters(r, "/calendar", "", active, "", menus...)
	hidden := pf.Hidden[:0]
	for _, h := range pf.Hidden {
		if h.Name != "last" && h.Name != "view" {
			hidden = append(hidden, h)
		}
	}
	pf.Hidden = append(hidden, hiddenField{"view", per.View})
	pf.Windows = nil
	for _, v := range calViews {
		date := per.End.AddDate(0, 0, -1)
		pf.Windows = append(pf.Windows, windowLink{
			Value: v.Value, Label: v.Label, Title: "Show one " + strings.ToLower(v.Label), URL: links.at(v.Value, date), Current: v.Value == per.View,
		})
	}
	if len(active) > 0 {
		pf.Clear = withQuery("/calendar", stripQuery(links.q, "agent", "project", "profile", "device", "device_name", "device_id"))
	}
	return pf
}

// factsBetween returns the facts, newest first, that started in [from, to).
func factsBetween(facts []*fact, from, to time.Time) []*fact {
	lo := sort.Search(len(facts), func(i int) bool { return facts[i].Start.Before(to) })
	hi := sort.Search(len(facts), func(i int) bool { return facts[i].Start.Before(from) })
	return facts[lo:max(lo, hi)]
}

func (d *calDrawing) figures(own, prev []*fact) []calFigure {
	p := d.period
	now, before := sumFacts(own), sumFacts(prev)
	items, prevItems := d.work.startedIn(p.Start, p.End), d.work.startedIn(p.PrevStart, p.PrevTo)
	hours, prevHours := d.work.hoursIn(p.Start, p.End), d.work.hoursIn(p.PrevStart, p.PrevTo)
	note := "with a session running"
	if len(d.work.openIn(p.Start, p.End)) > 0 {
		note = "not counting sessions open for 12 hours or more"
	}
	hoursLabel := calHours(hours)
	if hours == 0 {
		hoursLabel = "0h"
	}
	started := "no subagents"
	if n := subagentCount(own); n > 0 {
		started = "with " + pluralizeInt(n, "subagent", "subagents")
	}
	spend, spendNote := "n/a", "no price is known for these models"
	if now.Cost.USD != nil {
		spend, spendNote = formatUSDShort(now.usd()), "estimated"
		if u := now.Cost.UnpricedTokens; u > 0 {
			spendNote += ", " + formatShare(float64(u), float64(u+now.Cost.PricedTokens)) + " of tokens have no price"
		}
	} else if now.Tokens == 0 {
		spendNote = "no tokens recorded"
	}
	// A percentage says nothing against a span with next to no work.
	compare := len(prevItems)*10 >= len(items)
	delta := func(now, before float64, tone deltaTone) *kpiDelta {
		if !compare {
			return nil
		}
		return buildKPIDelta(now, before, tone)
	}
	return []calFigure{
		{Label: "Sessions you started", Value: formatPanelInt(int64(len(items))), Note: started, Delta: delta(float64(len(items)), float64(len(prevItems)), deltaUpGood)},
		{Label: "Hours", Value: hoursLabel, Note: note, Delta: delta(hours, prevHours, deltaNeutral)},
		{Label: "Tokens", Value: formatTokensCompact(now.Tokens), Title: formatPanelInt(now.Tokens), Note: "subagents included", Delta: delta(float64(now.Tokens), float64(before.Tokens), deltaUpGood)},
		{Label: "Spend", Value: spend, Title: costSummaryLabel(now.Cost), Note: spendNote, Delta: delta(now.usd(), before.usd(), deltaNeutral)},
	}
}
