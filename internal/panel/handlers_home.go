package panel

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	homePlaces = 9
	homeCounts = 6
)

// handleHome answers "what did I work on": the window in figures, the year as
// a strip of days, and the work itself, as a log or on a calendar.
func (p *Panel) handleHome(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	view, saved := p.homeView(r)
	if view == homeCalendar {
		p.homeCalendar(w, r)
		return
	}
	if saved == homeCalendar && !r.URL.Query().Has("view") {
		// The links of this page stay on the log.
		r = r.Clone(r.Context())
		r.URL.RawQuery = strings.TrimPrefix(withQuery("", r.URL.Query(), "view", homeLog), "?")
	}
	p.homeLog(w, r)
}

// homeView resolves ?view=, then what else the address asks for, then the saved
// choice, which it returns too when it had to look.
func (p *Panel) homeView(r *http.Request) (view, saved string) {
	q := r.URL.Query()
	s, ok := p.cookie.FromRequest(r)
	if !ok {
		return homeLog, ""
	}
	switch view := q.Get("view"); {
	case view == homeLog || view == homeCalendar:
		p.setPreference(r.Context(), s.Email, homeViewKey, view)
		return view, ""
	case validCalView(view):
		if q.Get("date") == "" {
			p.setPreference(r.Context(), s.Email, homeViewKey, homeCalendar)
		}
		return homeCalendar, ""
	}
	prefs, err := p.preferencesFor(r.Context(), s.Email)
	if err != nil {
		slog.Warn("preferences.get failed", "email", s.Email, "err", err)
	}
	saved = prefs[homeViewKey]
	if saved == homeCalendar && !q.Has("last") && !q.Has("day") {
		return homeCalendar, saved
	}
	return homeLog, saved
}

// homeViews switches between the two and keeps the filters and the day.
func homeViews(q url.Values, current, date string) []choice {
	q = stripQuery(q, "last", "day", "date", "view")
	return []choice{
		{Value: homeLog, Label: "Log", Title: "Each day with its projects and prompts", URL: withQuery("/", q, "view", homeLog, "day", date), Current: current == homeLog},
		{Value: homeCalendar, Label: "Calendar", Title: "The work at the time it happened", URL: withQuery("/", q, "view", homeCalendar, "date", date), Current: current == homeCalendar},
	}
}

// homeData is what both views share: the headline, the figures and the lists
// beside the work. q is the page's own address.
func (p *Panel) homeData(r *http.Request, wf *pageFacts, q url.Values, lead, measure string, places []*placeSum, fam *families) map[string]any {
	total, carry := wf.Now.sum(), wf.Query
	shown := places[:min(homePlaces, len(places))]
	agents, _ := countBy(wf.Now.Facts, homeCounts, func(f *fact) string { return f.Agent }, func(k string) barRow {
		return barRow{Name: displayAgent(k), URL: withQuery("/sessions", carry, "agent", k)}
	})
	models, modelCount := countBy(wf.Now.Facts, homeCounts, factModel, func(k string) barRow {
		return barRow{Name: displayModel(k), Title: k}
	})
	projects := buildIndex(shown, mapOptions{
		Measure: measure, Families: fam, Total: total.amount(measure),
		PlaceURL: func(slug string) string { return withQuery(placeURL(slug), carry) },
	})
	for i, ps := range shown {
		projects[i].Slug = ps.Slug
	}
	return map[string]any{
		"Title":    "Home",
		"Nav":      "home",
		"CSRF":     p.csrfFromRequest(r),
		"Headline": homeHeadline(lead, measure, places, total),
		"Measures": buildMeasures("/", q, wf, wf.Now, wf.Prev, total, measure),
		"Measure":  measure,
		"YearURL":  withQuery("/", q, "year", "1"),
		"Projects": projects, "ProjectCount": len(projectsOnly(places)),
		"ProjectsURL": withQuery("/projects", carry, "by", measureParam(measure)),
		"Agents":      agents,
		"Models":      models, "ModelCount": modelCount,
		"ModelsURL": withQuery("/insights/models", carry),
	}
}

func regionsOf(facts []*fact, regions []*regionSum) []string {
	names := make([]string, 0, len(regions))
	for _, rs := range regions {
		names = append(names, rs.Name)
	}
	for _, f := range facts {
		names = append(names, f.Place.Region)
	}
	return dedupe(names)
}

// homeLog lists the days of the window, each with its projects and prompts.
func (p *Panel) homeLog(w http.ResponseWriter, r *http.Request) {
	wf := p.loadPage(w, r, windowPageHome, "/")
	if wf == nil {
		return
	}
	q := stripQuery(wf.Params, "session", "page", "year", "region", "date")
	measure := wf.Now.measure(validMeasure(q.Get("by")))
	places, regions := wf.Now.places(measure)

	// The year needs far more sessions than the window. A cold index answers
	// without it and the page asks again.
	yearFrom := yearStart(nowFn())
	day, dayGiven := parseDay(q.Get("day"))
	loadFrom := yearFrom
	if dayGiven && addDays(day, -90).Before(loadFrom) {
		loadFrom = addDays(day, -365)
	}
	if wf.Since.Before(loadFrom) {
		loadFrom = wf.Since
	}
	loadFrom = loadFrom.Add(-openCutoff)
	pool := wf.between(wf.Facts, wf.From.Add(-openCutoff), wf.Until)
	ready := p.index.covers(loadFrom) || dayGiven || wf.Params.Get("year") != ""
	if ready {
		all, err := p.index.Facts(r.Context(), loadFrom)
		if r.Context().Err() != nil {
			return // the page was closed while the year loaded
		}
		if err != nil {
			slog.Error("home year failed", "err", err)
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		pool = wf.between(all, loadFrom, wf.Until)
	}
	fam := p.familiesFor(r, regionsOf(pool, regions))

	dayURL := func(date string) string { return withQuery("/", q, "day", date) + "#days" }
	o := dayOptions{
		Measure: measure, Up: wf.up, Families: fam,
		PlaceURL: func(slug string) string { return withQuery(placeURL(slug), wf.Query) },
		SessionURL: func(f *fact) string {
			return "/sessions?" + url.Values{"last": {coveringWindow(f.Start)}, "place": {f.Place.Slug}, "session": {f.ID}}.Encode()
		},
		CalendarURL: func(date string) string {
			return withQuery("/", stripQuery(q, "last", "day"), "view", calDay, "date", date) + "#days"
		},
	}
	until, since := wf.Until, wf.Since
	if dayGiven {
		since = time.Time{}
		if end := nextDay(day).Add(-time.Nanosecond); end.Before(until) {
			until = end
		}
	}
	days, earlier := buildDays(pool, since, until, o)

	chosen := ""
	if dayGiven {
		chosen = day.Format(time.DateOnly)
	}
	data := p.homeData(r, wf, q, windowPhrase(wf.Last), measure, places, fam)
	data["View"], data["Views"] = homeLog, homeViews(q, homeLog, chosen)
	if wf.Filters.Clear != "" {
		wf.Filters.Clear = withQuery("/", stripQuery(q, filterParams...))
	}
	data["Filters"] = wf.Filters
	if ready {
		data["Year"] = buildYearStrip(pool, yearFrom, span{wf.Since, wf.Until}, wf.Until, measure, chosen, dayURL)
	}
	data["DayField"], data["Hidden"] = "day", dayFormFields(q)
	data["Days"], data["Empty"] = days, len(days) == 0
	data["From"], data["LatestURL"] = dayHeading(day, dayGiven), withQuery("/", q, "day", "")
	if earlier != "" {
		data["EarlierURL"] = withQuery("/", q, "day", earlier)
	}
	p.render(w, r, "home", data)
	if p.reports != nil && len(wf.Now.Facts) > 0 {
		go p.warmInsights(context.WithoutCancel(r.Context()), wf.choice, wf.Last)
	}
}
