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
func (p *Panel) homeCalendar(w http.ResponseWriter, r *http.Request, saved string) {
	r, devices := p.withDevices(r)
	q := stripQuery(r.URL.Query(), "session", "page", "year", "region", "last", "day")
	per := newCalPeriod(calendarView(q.Get("view"), saved), q.Get("date"), nowFn())
	q.Set("view", per.View)
	if !per.Anchor.Before(per.Today) {
		q.Del("date")
	}

	from := addDays(per.PrevStart, -calLookBack)
	held, err := p.index.Read(r.Context(), from)
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		slog.Error("calendar session index failed", "err", err)
		p.unavailable(w, r, err)
		return
	}
	all, until := held.since(from), per.End.Add(-1)
	if per.Now.Before(until) {
		until = per.Now
	}
	wf := p.pageOf(q, factWindow{
		Since: per.Start, Until: until, From: per.PrevStart, To: per.PrevTo.Add(-1), Compare: true, Facts: all, held: held,
	}, windowSince(per.Start, per.Now))
	places, regions := wf.Now.places(measureHours)
	pool := wf.between(all, from, per.Now)
	fam := p.familiesFor(r, regionsOf(pool, regions))

	links := calLinks{q: stripQuery(q, "view", "date"), today: per.Today}
	d := &calDrawing{
		period: per, work: newCalWork(foldSubagents(pool, held.up), held.up, per.Now), fam: fam, links: links,
		carry: stripQuery(links.q, "project", "by"),
	}
	segs := d.work.segments(per.Start, per.End)

	data := map[string]any{
		"Title": "Home", "Nav": "home", "CSRF": p.csrfFromRequest(r),
		"Headline": homeHeadline(per.Phrase(), measureHours, places, wf.Now.sum()),
		"View":     per.View, "Views": homeViews(q, homeCalendar, q.Get("date")),
		"Filters":  p.calendarFilters(r, per, links, wf.choice, devices, factsBetween(all, per.Start, per.End)),
		"Calendar": true, "Heading": per.Title(), "Steps": links.nav(per),
		"Pick":  dayPick{"date", q.Get("date"), localDate(nowFn()), dayFormFields(q)},
		"Empty": len(wf.Now.Facts) == 0 && len(segs) == 0 && len(d.work.openIn(per.Start, per.End)) == 0,
	}
	if past := wf.between(held.started(), time.Time{}, per.Start.Add(-1)); len(past) > 0 {
		data["EarlierURL"] = links.at(per.View, dayOf(past[0].Start.Date()))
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

// calendarView is the span an address asks for, else the saved one.
func calendarView(view, saved string) string {
	for _, v := range []string{view, saved} {
		if validCalView(v) {
			return v
		}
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
	menus := p.menus(r, c, window, devices)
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
			Value: v.Value, Label: v.Label, Title: "Show one " + strings.ToLower(v.Label), URL: links.at(v.Value, addDays(per.End, -1)), Current: v.Value == per.View, Keep: calendarViewKey,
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
