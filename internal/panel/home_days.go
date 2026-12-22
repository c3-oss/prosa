package panel

import (
	"math"
	"net/url"
	"time"
)

const (
	daysShown    = 7 // days with work per page
	dayPlaces    = 4
	dayWorks     = 3
	dayMoreNamed = 6
)

// dayEntry is one local day of work: how much, where, and on what.
type dayEntry struct {
	Date    string
	Label   string // "Yesterday", "Saturday"
	Full    string // "21 December"
	URL     string
	Figures []dayFigure
	Bars    []dayBar
	Places  []dayPlace
	Also    []dayPlace // the smaller projects, by name only
	AlsoN   int        // and how many more
}

type dayFigure struct {
	Value, Unit, Title string
	Current            bool
}

type dayBar struct {
	Land    string
	Title   string
	Percent float64
}

type dayPlace struct {
	Name, Land, URL string
	Value           string
	Works           []workLine
	More            string
}

type dayOptions struct {
	Measure     string
	Families    *families
	PlaceURL    func(slug string) string
	SessionURL  func(*fact) string
	CalendarURL func(date string) string
}

// buildDays lists days with work between since and until, newest first.
// earlier is the date of the next one, for the link that continues the list.
func buildDays(facts []*fact, since, until time.Time, o dayOptions) (out []dayEntry, earlier string) {
	hours := openHours(facts, time.DateOnly)
	for start := 0; start < len(facts); {
		date := localDate(facts[start].Start)
		end := start
		for end < len(facts) && localDate(facts[end].Start) == date {
			end++
		}
		batch := facts[start:end]
		start = end
		if batch[len(batch)-1].Start.After(until) {
			continue
		}
		if len(out) == daysShown || batch[0].Start.Before(since) {
			return out, date
		}
		out = append(out, newDayEntry(date, batch, hours[date], o))
	}
	return out, ""
}

func localDate(t time.Time) string { return t.In(time.Local).Format(time.DateOnly) }

func newDayEntry(date string, batch []*fact, hours float64, o dayOptions) dayEntry {
	places, _ := sumPlaces(batch, o.Measure)
	total := sumFacts(batch)
	at := batch[0].Start.In(time.Local)
	e := dayEntry{Date: date, Label: at.Format("Monday"), Full: at.Format("2 January"), URL: o.CalendarURL(date), Figures: dayFigures(total, hours, o.Measure)}
	if b := dayBucket(at); b == "Today" || b == "Yesterday" {
		e.Label, e.Full = b, at.Format("Monday, 2 January")
	}
	if at.Year() != nowFn().In(time.Local).Year() {
		e.Full += at.Format(" 2006")
	}

	byPlace := map[string][]*fact{}
	for _, f := range batch {
		byPlace[f.Place.Slug] = append(byPlace[f.Place.Slug], f)
	}
	var whole float64
	for _, ps := range places {
		whole += ps.amount(o.Measure)
	}
	for i, ps := range places {
		v := ps.amount(o.Measure)
		if whole > 0 && v/whole >= 0.006 {
			e.Bars = append(e.Bars, dayBar{o.Families.land(ps.place), tileTitle(ps.Name, "", formatAmount(o.Measure, v), "", o.Measure), math.Round(v/whole*1e4) / 100})
		}
		dp := dayPlace{Name: ps.Name, Land: o.Families.land(ps.place), URL: o.PlaceURL(ps.Slug), Value: formatAmount(o.Measure, v)}
		switch {
		case i < dayPlaces || len(places) == dayPlaces+1:
			dp.Works = largestWorks(byPlace[ps.Slug], dayWorks, o.SessionURL)
			if rest := len(byPlace[ps.Slug]) - len(dp.Works); rest > 0 {
				dp.More = pluralizeInt(rest, "more session", "more sessions")
			}
			e.Places = append(e.Places, dp)
		case len(e.Also) < dayMoreNamed:
			e.Also = append(e.Also, dp)
		default:
			e.AlsoN++
		}
	}
	return e
}

func dayFigures(t *tally, hours float64, measure string) []dayFigure {
	spend := "n/a"
	if t.Cost.USD != nil {
		spend = formatUSDShort(t.usd())
	}
	unit := "sessions"
	if t.Sessions == 1 {
		unit = "session"
	}
	return []dayFigure{
		{formatPanelInt(t.Sessions), unit, "", measure == measureSessions},
		{calHours(hours), "running", "Time with at least one session running. Sessions left open for 12 hours or more do not count.", measure == measureHours},
		{formatTokensCompact(t.Tokens), "tokens", formatPanelInt(t.Tokens), measure == measureTokens},
		{spend, "", costSummaryLabel(t.Cost), measure == measureSpend},
	}
}

func parseDay(s string) (time.Time, bool) {
	t, err := time.ParseInLocation(time.DateOnly, s, time.Local)
	return t, err == nil
}

func dayHeading(day time.Time, given bool) string {
	if !given {
		return ""
	}
	return "Up to " + day.Format("Monday, 2 January 2006")
}

// dayFormFields carries the page's state through the form that picks a day.
func dayFormFields(q url.Values) []hiddenField {
	var out []hiddenField
	for _, key := range []string{"last", "by", "agent", "project", "profile", "device"} {
		for _, v := range q[key] {
			out = append(out, hiddenField{key, v})
		}
	}
	return out
}

func measureParam(measure string) string {
	if measure == measureSessions {
		return ""
	}
	return measure
}

// coveringWindow is the shortest window that still lists a session.
func coveringWindow(t time.Time) string {
	switch age := nowFn().Sub(t); {
	case age < 7*24*time.Hour:
		return "7d"
	case age < 30*24*time.Hour:
		return "30d"
	case age < 365*24*time.Hour:
		return "365d"
	}
	return "all"
}

func dedupe(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := in[:0]
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
