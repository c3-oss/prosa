package panel

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"time"
)

const (
	homePlaces = 9
	homeCounts = 6
)

// handleHome answers "what did I work on": the window in figures, the year as
// a strip of days, and each day with its projects and prompts.
func (p *Panel) handleHome(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	wf := p.loadPage(w, r, windowPageHome, "/")
	if wf == nil {
		return
	}
	q := stripQuery(r.URL.Query(), "session", "page", "year", "region")
	measure := wf.Now.measure(validMeasure(q.Get("by")))
	carry := wf.Query

	places, regions := wf.Now.places(measure)
	names := make([]string, 0, len(regions))
	for _, rs := range regions {
		names = append(names, rs.Name)
	}
	total := wf.Now.sum()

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
	ready := p.index.covers(loadFrom) || dayGiven || r.URL.Query().Get("year") != ""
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
		for _, f := range pool {
			names = append(names, f.Place.Region)
		}
	}
	fam := p.familiesFor(r, dedupe(names))

	dayURL := func(date string) string { return withQuery("/", q, "day", date) + "#days" }
	o := dayOptions{
		Measure: measure, Families: fam,
		PlaceURL: func(slug string) string { return withQuery(placeURL(slug), carry) },
		SessionURL: func(f *fact) string {
			return "/sessions?" + url.Values{"last": {coveringWindow(f.Start)}, "place": {f.Place.Slug}, "session": {f.ID}}.Encode()
		},
		CalendarURL: func(date string) string {
			return withQuery("/calendar", stripQuery(carry, "last"), "view", "day", "date", date)
		},
	}
	until, since := wf.Until, wf.Since
	if dayGiven {
		since = time.Time{}
		if end := nextDay(day).Add(-time.Nanosecond); end.Before(until) {
			until = end
		}
	}
	days, earlier := buildDays(foldSubagents(pool), since, until, o)

	var year *yearStrip
	if ready {
		mark := ""
		if dayGiven {
			mark = day.Format(time.DateOnly)
		}
		year = buildYearStrip(pool, yearFrom, wf.Since, wf.Until, measure, mark, dayURL)
	}

	shown := places[:min(homePlaces, len(places))]
	mo := mapOptions{Measure: measure, Families: fam, Total: total.amount(measure), PlaceURL: o.PlaceURL}
	agents, _ := countBy(wf.Now.Facts, homeCounts, func(f *fact) string { return f.Agent }, func(k string) barRow {
		return barRow{Name: displayAgent(k), URL: withQuery("/sessions", carry, "agent", k)}
	})
	models, modelCount := countBy(wf.Now.Facts, homeCounts, factModel, func(k string) barRow {
		return barRow{Name: displayModel(k), Title: k}
	})

	data := map[string]any{
		"Title":     "Home",
		"Nav":       "home",
		"CSRF":      p.csrfFromRequest(r),
		"Filters":   wf.Filters,
		"Headline":  homeHeadline(wf.Last, measure, places, total),
		"Measures":  buildMeasures("/", q, wf, wf.Now, wf.Prev, total, measure),
		"Measure":   measure,
		"Year":      year,
		"YearURL":   withQuery("/", q, "year", "1"),
		"Days":      days,
		"From":      dayHeading(day, dayGiven),
		"LatestURL": withQuery("/", q, "day", ""),
		"Projects":  buildIndex(shown, mo), "ProjectCount": len(projectsOnly(places)),
		"ProjectsURL": withQuery("/projects", carry, "by", measureParam(measure)),
		"Agents":      agents,
		"Models":      models, "ModelCount": modelCount,
		"ModelsURL": withQuery("/insights/models", carry),
		"Hidden":    dayFormFields(q),
		"Empty":     len(days) == 0,
	}
	if earlier != "" {
		data["EarlierURL"] = withQuery("/", q, "day", earlier)
	}
	p.render(w, r, "home", data)
	if p.reports != nil && len(wf.Now.Facts) > 0 {
		go p.warmInsights(context.WithoutCancel(r.Context()), wf.choice, wf.Last)
	}
}
