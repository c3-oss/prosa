package panel

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/c3-oss/prosa/internal/i18n"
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
	l := langOf(r)
	r, devices := p.withDevices(r)
	q := stripQuery(r.URL.Query(), "session", "page", "year", "region", "last", "day")
	per := newCalPeriod(calendarView(q.Get("view"), saved), q.Get("date"), nowFn())
	q.Set("view", per.View)
	if !per.Anchor.Before(per.Today) {
		q.Del("date")
	}

	from := addDays(per.PrevStart, -calLookBack)
	held, err := p.memory(r.Context()).index.Read(r.Context(), from)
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
		l:      l,
		period: per, work: newCalWork(foldSubagents(pool, held.up), held.up, per.Now), fam: fam, links: links,
		carry: stripQuery(links.q, "project", "by"),
	}
	segs := d.work.segments(per.Start, per.End)

	data := map[string]any{
		"Title": l.T("Home"), "Nav": "home", "CSRF": p.csrfFromRequest(r),
		"Headline": homeHeadline(viewerFrom(r.Context()).voice(l), per.Phrase(l), measureHours, places, wf.Now.sum()),
		"View":     per.View, "Views": homeViews(l, q, homeCalendar, q.Get("date")),
		"Filters":  p.calendarFilters(r, per, links, wf.choice, devices, factFilter{Since: per.Start, Until: until}.pick(all).every()),
		"Calendar": true, "Heading": per.Title(l), "Steps": links.nav(l, per),
		"Pick":  dayPick{"date", q.Get("date"), localDate(nowFn()), dayFormFields(q)},
		"Empty": len(wf.Now.Facts) == 0 && len(segs) == 0 && len(d.work.openIn(per.Start, per.End)) == 0,
	}
	before := per.Start.Add(-1)
	past := wf.between(held.started(), time.Time{}, before)
	elsewhere := l.Rich(calBefore[per.View], "url", links.at(per.View, before)+"#days")
	if last := lastWork(past, spansOf(past, per.Now), before); !last.IsZero() {
		elsewhere = l.Rich(calLastWork[per.View], "url", links.at(per.View, localDay(last))+"#days")
	} else if len(past) == 0 && data["Empty"] == true {
		data["Connect"] = p.connect(r)
	}
	data["Elsewhere"] = elsewhere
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

var calShows = map[string]string{
	calDay: i18n.Msg("Show one day"), calWeek: i18n.Msg("Show one week"), calMonth: i18n.Msg("Show one month"), calYear: i18n.Msg("Show one year"),
}

// calBefore and calLastWork lead away from a period without work.
var (
	calBefore = map[string]string{
		calDay:   i18n.Msg("[Go to the day before]({url})."),
		calWeek:  i18n.Msg("[Go to the week before]({url})."),
		calMonth: i18n.Msg("[Go to the month before]({url})."),
		calYear:  i18n.Msg("[Go to the year before]({url})."),
	}
	calLastWork = map[string]string{
		calDay:   i18n.Msg("[Go to the last day with work]({url})."),
		calWeek:  i18n.Msg("[Go to the last week with work]({url})."),
		calMonth: i18n.Msg("[Go to the last month with work]({url})."),
		calYear:  i18n.Msg("[Go to the last year with work]({url})."),
	}
)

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
	l := langOf(r)
	own := cloneValues(links.q)
	own.Set("view", per.View)
	if per.Anchor.Before(per.Today) {
		own.Set("date", per.Anchor.Format(time.DateOnly))
	}
	active := buildDashboardActiveFilters(l, own, "/", "", "", c.Agents, c.Projects, c.Devices, c.Profiles)
	menus := p.menus(r, c, window, devices)
	pf := newPageFilters(r, "/", "", active, "", menus...)
	hidden := []hiddenField{{"view", per.View}}
	for _, h := range pf.Hidden {
		if h.Name != "last" && h.Name != "view" {
			hidden = append(hidden, h)
		}
	}
	pf.Hidden, pf.Window, pf.Windows = hidden, per.Title(l), nil
	for _, v := range calViews {
		pf.Windows = append(pf.Windows, choice{
			Value: v.Value, Label: l.T(v.Label), Title: l.T(calShows[v.Value]), URL: links.at(v.Value, addDays(per.End, -1)), Current: v.Value == per.View, Keep: calendarViewKey,
		})
	}
	if len(active) > 0 {
		pf.Clear = withQuery("/", stripQuery(own, filterParams...))
	}
	return pf
}
