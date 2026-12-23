package panel

import (
	"math"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/i18n"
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
	Rest    string     // the parts of those in the bar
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
	Part            string // of the bar
	Works           []sessionLine
	More            string
}

type dayOptions struct {
	l           *i18n.Locale
	Measure     string
	Up          lineage
	Families    *families
	PlaceURL    func(slug string) string
	SessionURL  func(*fact) string
	CalendarURL func(date string) string
}

// buildDays lists days with work between since and until, newest first: the
// sessions started inside those bounds, and the hours of any that were already
// running. facts go back further than since, by the longest a session counts.
// earlier is the date of the next day, for the link that continues the list.
func buildDays(facts []*fact, since, until time.Time, o dayOptions) (out []dayEntry, earlier string) {
	open := spansOf(facts, until)
	for at := until; ; {
		last := lastWork(facts, open, at)
		if last.IsZero() {
			return out, ""
		}
		day := localDay(last)
		if len(out) == daysShown || last.Before(since) {
			return out, day.Format(time.DateOnly)
		}
		ff := factFilter{Since: day, Until: nextDay(day).Add(-1)}
		if since.After(day) {
			ff.Since = since
		}
		if until.Before(ff.Until) {
			ff.Until = until
		}
		if sel := ff.pick(facts); len(sel.Facts) > 0 || sel.sum().Busy() >= time.Minute {
			out = append(out, newDayEntry(day, sel, o))
		}
		at = day.Add(-1)
	}
}

// lastWork is the latest moment up to at with a session starting or running.
func lastWork(facts []*fact, open spans, at time.Time) time.Time {
	var last time.Time
	if i := sort.Search(len(facts), func(i int) bool { return !facts[i].Start.After(at) }); i < len(facts) {
		last = facts[i].Start
	}
	if i := sort.Search(len(open), func(i int) bool { return open[i].from.Before(at) }); i < len(open) {
		end := open[i].to.Add(-1)
		if end.After(at) {
			end = at
		}
		if end.After(last) {
			last = end
		}
	}
	return last
}

func newDayEntry(day time.Time, sel selection, o dayOptions) dayEntry {
	l, date := o.l, day.Format(time.DateOnly)
	e := dayEntry{Date: date, Label: i18n.Upper(l.Dates.Days[day.Weekday()]), URL: o.CalendarURL(date), Figures: dayFigures(l, sel.sum(), o.Measure)}
	near, thisYear := nearDay(l, day), day.Year() == localDay(nowFn()).Year()
	switch {
	case near != "" && thisYear:
		e.Label, e.Full = near, i18n.Upper(l.Format(day, l.Dates.FullDay))
	case near != "":
		e.Label, e.Full = near, i18n.Upper(l.Format(day, l.Dates.FullDayYear))
	case thisYear:
		e.Full = l.Format(day, l.Dates.LongDay)
	default:
		e.Full = l.Format(day, l.Dates.LongDayYear)
	}

	o.Measure = sel.measure(o.Measure)
	places, _ := sel.places(o.Measure)
	byPlace := map[string][]*fact{}
	for _, f := range sel.Facts {
		byPlace[f.Place.Slug] = append(byPlace[f.Place.Slug], f)
	}
	overnight := map[string]bool{}
	for _, f := range sel.Running {
		if sessionStartedAt(f.S).Before(day) {
			overnight[f.Place.Slug] = true
		}
	}
	part := func(ps *placeSum) float64 { return ps.amount(o.Measure) }
	if o.Measure == measureHours {
		hours := sel.shares()
		part = func(ps *placeSum) float64 { return hours[ps.Slug] }
	}
	var whole float64
	for _, ps := range places {
		whole += part(ps)
	}
	var rest []string
	for i, ps := range places {
		v, cut := ps.amount(o.Measure), part(ps)
		amount := amountWords(l, o.Measure, cut)
		if o.Measure == measureHours {
			amount = l.T("{part} of {whole} // hours", "part", amount, "whole", l.Hours(whole))
		}
		name := ps.label(l)
		title := tileTitle(l, name, "", amount, "")
		if whole > 0 && cut/whole >= 0.006 {
			e.Bars = append(e.Bars, dayBar{o.Families.land(ps.place), title, math.Round(cut/whole*1e4) / 100})
		}
		dp := dayPlace{Name: name, Land: o.Families.land(ps.place), URL: o.PlaceURL(ps.Slug), Value: formatAmount(l, o.Measure, v)}
		if whole > 0 {
			dp.Part = title
		}
		switch {
		case i < dayPlaces || len(places) == dayPlaces+1:
			works, rest := largestWorks(standing(foldSubagents(byPlace[ps.Slug], o.Up), o.Up), dayWorks, l, o.SessionURL)
			for i := range works {
				if works[i].With != "" { // on later days they are rows of their own
					works[i].With = l.T(", with its subagents in this project that day")
				}
			}
			if dp.Works = works; rest > 0 {
				dp.More = l.N(rest, "{n} more session|{n} more sessions")
				if len(works) == 0 {
					dp.More = l.N(rest, "{n} session|{n} sessions")
				}
			}
			if ps.Sessions == 0 {
				dp.More = l.T("Started earlier that day")
				if overnight[ps.Slug] {
					dp.More = l.T("Continued from the day before")
				}
			}
			e.Places = append(e.Places, dp)
		case len(e.Also) < dayMoreNamed:
			e.Also = append(e.Also, dp)
		default:
			e.AlsoN++
			rest = append(rest, name+" "+amountWords(l, o.Measure, cut))
		}
	}
	if len(rest) > 0 {
		e.Rest = l.N(len(rest), "{n} more: {projects}|{n} more: {projects}", "projects", strings.Join(rest, ", "))
	}
	return e
}

func dayFigures(l *i18n.Locale, t *tally, measure string) []dayFigure {
	out := []dayFigure{
		{l.Int(t.Sessions), l.N(t.Sessions, "session|sessions // after the number"), "", measure == measureSessions},
		{calHours(l, t.Busy().Hours()), l.T("running // after hours: 3h 20m"), l.T("Time with at least one session running. Sessions left open for 12 hours or more do not count."), measure == measureHours},
		{l.Compact(t.Tokens), l.N(l.CompactNum(t.Tokens), "token|tokens // after the number"), l.Int(t.Tokens), measure == measureTokens},
		{spendLabel(l, t.Cost), "", costSummaryLabel(l, t.Cost), measure == measureSpend},
	}
	known := []bool{t.Sessions > 0, true, t.Tokens > 0, t.Cost.USD != nil}
	i := -1
	return slices.DeleteFunc(out, func(dayFigure) bool { i++; return !known[i] })
}

func dayHeading(l *i18n.Locale, day time.Time, given bool) string {
	if !given {
		return ""
	}
	return l.T("Up to {day}", "day", l.Format(day, l.Dates.FullDayYear))
}

// dayFormFields carries the page's state through the form that picks a day.
// dayPick is the control that opens the browser's date picker.
type dayPick struct {
	Name, Value, Max string
	Hidden           []hiddenField
}

func dayFormFields(q url.Values) []hiddenField {
	var out []hiddenField
	for _, key := range []string{"view", "who", "last", "by", "agent", "project", "profile", "device"} {
		for _, v := range q[key] {
			out = append(out, hiddenField{key, v})
		}
	}
	return out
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
