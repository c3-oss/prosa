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

// handleCalendar sends links to the calendar to its place on Home.
func (p *Panel) handleCalendar(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if !validCalView(q.Get("view")) {
		q.Set("view", homeCalendar)
	}
	http.Redirect(w, r, withQuery("/", q), http.StatusFound)
}

// homeCalendar draws the work of a day, week, month or year at the time it
// happened. The period takes the place of the window.
func (p *Panel) homeCalendar(w http.ResponseWriter, r *http.Request) {
	r, devices := p.withDevices(r)
	q := stripQuery(r.URL.Query(), "session", "page", "year", "region", "last", "day")
	per := newCalPeriod(p.calendarView(r), q.Get("date"), nowFn())
	q.Set("view", per.View)
	if !per.Anchor.Before(per.Today) {
		q.Del("date")
	}

	calFrom, yearFrom := addDays(per.PrevStart, -calLookBack), yearStart(nowFn())
	loadFrom, strip := calFrom, per.View != calYear
	ready := strip && (p.index.covers(yearFrom.Add(-openCutoff)) || r.URL.Query().Get("year") != "")
	if from := yearFrom.Add(-openCutoff); ready && from.Before(loadFrom) {
		loadFrom = from
	}
	held, err := p.index.Read(r.Context(), loadFrom)
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		slog.Error("calendar session index failed", "err", err)
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	all, until := held.since(loadFrom), per.End.Add(-1)
	if per.Now.Before(until) {
		until = per.Now
	}
	wf := p.pageOf(q, factWindow{
		Since: per.Start, Until: until, From: per.PrevStart, To: per.PrevTo.Add(-1), Compare: true, Facts: all, held: held,
	}, windowSince(per.Start, per.Now))
	measure := wf.Now.measure(validMeasure(q.Get("by")))
	places, regions := wf.Now.places(measure)
	pool := wf.between(all, loadFrom, per.Now)
	fam := p.familiesFor(r, regionsOf(pool, regions))

	links := calLinks{q: stripQuery(q, "view", "date"), today: per.Today}
	d := &calDrawing{
		period: per, work: newCalWork(foldSubagents(wf.between(all, calFrom, per.Now), held.up), held.up, per.Now), fam: fam, links: links,
		carry: stripQuery(links.q, "project", "by"),
	}
	segs := d.work.segments(per.Start, per.End)

	data := p.homeData(r, wf, q, per.Phrase(), measure, places, fam)
	data["View"], data["Views"] = per.View, homeViews(q, homeCalendar, q.Get("date"))
	data["Filters"] = p.calendarFilters(r, per, links, wf.choice, devices, factsBetween(all, per.Start, per.End))
	data["Calendar"], data["Heading"], data["Steps"] = true, per.Title(), links.nav(per)
	data["DayField"], data["Hidden"] = "date", dayFormFields(q)
	data["Empty"] = len(wf.Now.Facts) == 0 && len(segs) == 0 && len(d.work.openIn(per.Start, per.End)) == 0
	data["NoStrip"] = !strip
	if ready {
		marked := ""
		if per.View == calDay {
			marked = per.Start.Format(time.DateOnly)
		}
		data["Year"] = buildYearStrip(pool, yearFrom, span{per.Start, per.End.Add(-1)}, per.Now, measure, marked, func(date string) string {
			day, _ := parseDay(date)
			return links.at(per.View, day) + "#days"
		})
	}
	switch per.View {
	case calMonth:
		data["Month"] = d.month(per.Start, segs, 3)
	case calYear:
		months := make([]calMonthView, 0, 12)
		for m := per.Start; m.Before(per.End); m = dayOf(m.Year(), m.Month()+1, 1) {
			months = append(months, d.month(m, segs, 1))
		}
		data["Months"] = months
	default:
		data["Grid"] = d.grid()
	}
	p.render(w, r, "home", data)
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

func (p *Panel) calendarFilters(r *http.Request, per calPeriod, links calLinks, c filterChoice, devices deviceNames, window []*fact) pageFilters {
	own := cloneValues(links.q)
	own.Set("view", per.View)
	if per.Anchor.Before(per.Today) {
		own.Set("date", per.Anchor.Format(time.DateOnly))
	}
	active := buildDashboardActiveFilters(own, "/", "", "", c.Agents, c.Projects, c.Devices, c.Profiles)
	menus := p.menus(r, c, busiestProjects(window), devices, distinct(window, func(f *fact) string { return f.Profile }))
	pf := newPageFilters(r, "/", "", active, "", menus...)
	hidden := []hiddenField{{"view", per.View}}
	for _, h := range pf.Hidden {
		if h.Name != "last" && h.Name != "view" {
			hidden = append(hidden, h)
		}
	}
	pf.Hidden, pf.Window, pf.Windows = hidden, per.Title(), nil
	for _, v := range calViews {
		pf.Windows = append(pf.Windows, choice{
			Value: v.Value, Label: v.Label, Title: "Show one " + strings.ToLower(v.Label), URL: links.at(v.Value, addDays(per.End, -1)), Current: v.Value == per.View,
		})
	}
	if len(active) > 0 {
		pf.Clear = withQuery("/", stripQuery(own, filterParams...))
	}
	return pf
}

// factsBetween returns the facts, newest first, that started in [from, to).
func factsBetween(facts []*fact, from, to time.Time) []*fact {
	lo := sort.Search(len(facts), func(i int) bool { return facts[i].Start.Before(to) })
	hi := sort.Search(len(facts), func(i int) bool { return facts[i].Start.Before(from) })
	return facts[lo:max(lo, hi)]
}
