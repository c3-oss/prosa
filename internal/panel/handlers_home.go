package panel

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/i18n"
)

// handleHome answers "what did I work on", as a log of days or on a calendar.
func (p *Panel) handleHome(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		p.missing(w, r)
		return
	}
	prefs := map[string]string{}
	if s, ok := p.cookie.FromRequest(r); ok {
		var err error
		if prefs, err = p.preferencesFor(r.Context(), s.Email); err != nil {
			slog.Warn("preferences.get failed", "email", s.Email, "err", err)
		} else if v := viewerFrom(r.Context()); r.URL.RawQuery == "" && v.Person.Id != "" && !v.Connected && prefs[computerLaterKey] == "" && p.connect(r) != nil {
			http.Redirect(w, r, computerPath, http.StatusFound)
			return
		}
	}
	if homeView(r.URL.Query(), prefs[homeViewKey]) == homeCalendar {
		p.homeCalendar(w, r, prefs[calendarViewKey])
		return
	}
	if prefs[homeViewKey] == homeCalendar && !r.URL.Query().Has("view") {
		// The links of this page stay on the log.
		r = r.Clone(r.Context())
		r.URL.RawQuery = strings.TrimPrefix(withQuery("", r.URL.Query(), "view", homeLog), "?")
	}
	p.homeLog(w, r, prefs)
}

// homeView is what the address asks for, else the saved choice.
func homeView(q url.Values, saved string) string {
	view := q.Get("view")
	switch {
	case view == homeLog:
		return homeLog
	case view == homeCalendar, validCalView(view), saved == homeCalendar && !q.Has("last") && !q.Has("day"):
		return homeCalendar
	}
	return homeLog
}

// homeViews switches between the two and keeps the filters and the day.
func homeViews(l *i18n.Locale, q url.Values, current, date string) []choice {
	q = stripQuery(q, "last", "day", "date", "view")
	return []choice{
		{Value: homeLog, Label: l.T("Log // the list of days"), Title: l.T("Each day with its projects and prompts"), URL: withQuery("/", q, "view", homeLog, "day", date), Current: current == homeLog, Keep: homeViewKey},
		{Value: homeCalendar, Label: l.T("Calendar"), Title: l.T("The work at the time it happened"), URL: withQuery("/", q, "view", homeCalendar, "date", date), Current: current == homeCalendar, Keep: homeViewKey},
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

// scaleTitles go before the amounts from which a day gets a fuller color.
var scaleTitles = map[string]string{
	measureSessions: i18n.Msg("Sessions from // before a scale: 1, 3, 10"),
	measureHours:    i18n.Msg("Hours from // before a scale: 1, 3, 10"),
	measureTokens:   i18n.Msg("Tokens from // before a scale: 1, 3, 10"),
	measureSpend:    i18n.Msg("Spend from // before a scale: 1, 3, 10"),
}

// homeLog lists the days of the window, each with its projects and prompts.
func (p *Panel) homeLog(w http.ResponseWriter, r *http.Request, prefs map[string]string) {
	l, asked := langOf(r), r.URL.Query()
	day, dayGiven := parseDay(asked.Get("day"))
	yearFrom := yearStart(l, nowFn())
	folded := prefs[homeYearKey] == partFolded
	var loadFrom time.Time // unset without the year
	// The year needs far more sessions than the window. While the index is
	// cold, the page answers without it and asks when it shows.
	wf := p.loadPage(w, r, windowPageHome, "/", func(since time.Time) time.Time {
		from := yearFrom
		if dayGiven && addDays(day, -90).Before(from) {
			from = addDays(day, -365)
		}
		if since.Before(from) {
			from = since
		}
		from = from.Add(-openCutoff)
		if !p.memory(r.Context()).index.covers(from) && !dayGiven && asked.Get("year") == "" {
			return since
		}
		loadFrom = from
		return from
	})
	if wf == nil {
		return
	}
	q := stripQuery(wf.Params, "session", "page", "year", "region", "date")
	measure := wf.Now.measure(validMeasure(q.Get("by")))
	places, regions := wf.Now.places(measure)
	ready, from := !loadFrom.IsZero(), wf.From.Add(-openCutoff)
	if ready {
		from = loadFrom
	}
	pool := wf.between(wf.held.since(from), from, wf.Until)
	fam := p.familiesFor(r, regionsOf(pool, regions))

	dayURL := func(date string) string { return withQuery("/", q, "day", date) + "#days" }
	o := dayOptions{
		l:       l,
		Measure: measure, Up: wf.held.up, Families: fam,
		PlaceURL: func(slug string) string { return withQuery(placeURL(slug), wf.Query) },
		SessionURL: func(f *fact) string {
			return withQuery("/sessions", url.Values{"last": {coveringWindow(f.Start)}, "place": {f.Place.Slug}, "session": {f.ID}}, "who", q.Get("who"))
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
	if wf.Filters.Clear != "" {
		wf.Filters.Clear = withQuery("/", stripQuery(q, filterParams...))
	}
	if dayGiven {
		wf.Filters.Hidden = append(wf.Filters.Hidden, hiddenField{"day", chosen})
	}
	total, voice := wf.Now.sum(), viewerFrom(r.Context()).voice(l)
	data := map[string]any{
		"Title": l.T("Home"), "Nav": "home", "CSRF": p.csrfFromRequest(r),
		"Headline": homeHeadline(voice, windowPhrase(l, wf.Last), measure, places, total),
		"View":     homeLog, "Views": homeViews(l, q, homeLog, chosen), "Filters": wf.Filters,
		"Measures": buildMeasures(voice, "/", q, wf, wf.Now, wf.Prev, total, measure), "Measure": measure, "Scale": l.T(scaleTitles[measure]),
		"TotalsFolded": prefs[homeTotalsKey] == partFolded, "YearFolded": folded,
		"Own":     viewerFrom(r.Context()).Who == "",
		"YearURL": withQuery("/", q, "year", "1"),
	}
	if ready && (!folded || wf.Params.Get("year") != "") {
		data["Year"] = buildYearStrip(l, pool, yearFrom, span{wf.Since, wf.Until}, wf.Until, measure, chosen, dayURL)
	}
	data["Pick"] = dayPick{"day", chosen, localDate(nowFn()), dayFormFields(q)}
	data["Days"], data["Empty"] = days, len(days) == 0
	data["From"], data["LatestURL"] = dayHeading(l, day, dayGiven), withQuery("/", q, "day", "")
	if earlier != "" {
		data["EarlierURL"] = withQuery("/", q, "day", earlier)
	} else if len(days) == 0 {
		data["Connect"] = p.connect(r)
	}
	p.render(w, r, "home", data)
	if p.memory(r.Context()).reports != nil && len(wf.Now.Facts) > 0 {
		go p.warmInsights(context.WithoutCancel(r.Context()), wf.choice, wf.Last)
	}
}
