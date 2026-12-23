package panel

import (
	"net/url"
	"time"
)

const (
	calDay   = "day"
	calWeek  = "week"
	calMonth = "month"
	calYear  = "year"

	calendarViewKey = "calendar.view"
)

// The two ways Home lays out the work. The choice is saved.
const (
	homeLog      = "log"
	homeCalendar = "calendar"

	homeViewKey = "home.view"
)

// The parts of the log that fold.
const (
	homeTotalsKey = "home.totals"
	homeYearKey   = "home.year"

	partOpen   = "open"
	partFolded = "folded"
)

// keptChoices are the preferences that the controls of a page save.
var keptChoices = map[string]func(string) bool{
	homeViewKey:     func(v string) bool { return v == homeLog || v == homeCalendar },
	calendarViewKey: validCalView,
	homeTotalsKey:   validPart,
	homeYearKey:     validPart,
}

func validPart(v string) bool { return v == partOpen || v == partFolded }

var calViews = []windowOption{{calDay, "Day"}, {calWeek, "Week"}, {calMonth, "Month"}, {calYear, "Year"}}

func validCalView(v string) bool {
	return v == calDay || v == calWeek || v == calMonth || v == calYear
}

// calPeriod is the span on screen, in local days. End is exclusive. A week is
// the seven days that end on the chosen date, so the current one is full of
// work instead of days to come.
type calPeriod struct {
	View              string
	Start, End        time.Time
	Now, Today        time.Time
	Anchor            time.Time
	PrevStart, PrevTo time.Time // the span compared with, cut at the same point
}

func newCalPeriod(view, date string, now time.Time) calPeriod {
	p := calPeriod{View: view, Now: now.In(time.Local), Today: localDay(now)}
	p.Anchor = p.Today
	if d, ok := parseDay(date); ok && d.Before(p.Today) {
		p.Anchor = d
	}
	y, m, _ := p.Anchor.Date()
	switch view {
	case calDay:
		p.Start, p.End = p.Anchor, addDays(p.Anchor, 1)
		p.PrevStart = addDays(p.Start, -1)
	case calMonth:
		p.Start, p.End, p.PrevStart = dayOf(y, m, 1), dayOf(y, m+1, 1), dayOf(y, m-1, 1)
	case calYear:
		p.Start, p.End, p.PrevStart = dayOf(y, 1, 1), dayOf(y+1, 1, 1), dayOf(y-1, 1, 1)
	default:
		p.Start, p.End = stepDays(p.Anchor, -6), nextDay(p.Anchor)
		p.PrevStart = stepDays(p.Start, -7)
	}
	p.PrevTo = p.Start
	if p.Current() {
		if cut := p.PrevStart.Add(p.Now.Sub(p.Start)); cut.Before(p.PrevTo) {
			p.PrevTo = cut
		}
	}
	return p
}

// Current reports whether the period includes today.
func (p calPeriod) Current() bool { return p.End.After(p.Today) }

func (p calPeriod) Days() []time.Time {
	var out []time.Time
	for d := p.Start; d.Before(p.End); d = nextDay(d) {
		out = append(out, d)
	}
	return out
}

func (p calPeriod) Title() string {
	last := addDays(p.End, -1)
	switch p.View {
	case calDay:
		return p.Start.Format("Monday, 2 January 2006")
	case calMonth:
		return p.Start.Format("January 2006")
	case calYear:
		return p.Start.Format("2006")
	}
	switch {
	case p.Start.Year() != last.Year():
		return p.Start.Format("2 Jan 2006") + " to " + last.Format("2 Jan 2006")
	case p.Start.Month() != last.Month():
		return p.Start.Format("2 Jan") + " to " + last.Format("2 Jan 2006")
	}
	return p.Start.Format("2") + " to " + last.Format("2 January 2006")
}

// Phrase opens a sentence about the period.
func (p calPeriod) Phrase() string {
	last := addDays(p.End, -1)
	switch {
	case p.View == calDay && p.Current():
		return "Today"
	case p.View == calDay && p.End.Equal(p.Today):
		return "Yesterday"
	case p.View == calDay:
		return "On " + dayBucket(p.Start)
	case p.View == calMonth && p.Current():
		return "This month"
	case p.View == calMonth && p.Start.Year() == p.Today.Year():
		return "In " + p.Start.Format("January")
	case p.View == calMonth:
		return "In " + p.Start.Format("January 2006")
	case p.View == calYear && p.Current():
		return "This year"
	case p.View == calYear:
		return "In " + p.Start.Format("2006")
	case p.Current():
		return "In the last 7 days"
	}
	return "From " + p.Start.Format("2 Jan") + " to " + last.Format("2 Jan")
}

// calLinks builds the calendar's own URLs. The filters of q carry over.
type calLinks struct {
	q     url.Values
	today time.Time
}

func (l calLinks) at(view string, date time.Time) string {
	d := ""
	if date.Before(l.today) {
		d = date.Format(time.DateOnly)
	}
	return withQuery("/", l.q, "view", view, "date", d)
}

type calNav struct {
	Prev, Next, Today    string
	PrevLabel, NextLabel string
	IsToday              bool
}

func (l calLinks) nav(p calPeriod) calNav {
	n := calNav{Today: l.at(p.View, l.today), IsToday: p.Current(), PrevLabel: "Previous " + p.View, NextLabel: "Next " + p.View}
	next := p.End
	switch p.View {
	case calWeek:
		next = stepDays(p.Anchor, 7)
	case calMonth:
		next = addDays(dayOf(p.End.Year(), p.End.Month()+1, 1), -1)
	case calYear:
		next = addDays(dayOf(p.End.Year()+1, 1, 1), -1)
	}
	n.Prev = l.at(p.View, addDays(p.Start, -1))
	if !p.Current() {
		n.Next = l.at(p.View, next)
	}
	return n
}
