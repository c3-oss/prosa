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

func localDay(t time.Time) time.Time {
	y, m, d := t.In(time.Local).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.Local)
}

func newCalPeriod(view, date string, now time.Time) calPeriod {
	p := calPeriod{View: view, Now: now.In(time.Local), Today: localDay(now)}
	p.Anchor = p.Today
	if d, err := time.ParseInLocation(time.DateOnly, date, time.Local); err == nil && d.Before(p.Today) {
		p.Anchor = d
	}
	y, m, _ := p.Anchor.Date()
	switch view {
	case calDay:
		p.Start, p.End = p.Anchor, p.Anchor.AddDate(0, 0, 1)
		p.PrevStart = p.Start.AddDate(0, 0, -1)
	case calMonth:
		p.Start = time.Date(y, m, 1, 0, 0, 0, 0, time.Local)
		p.End = p.Start.AddDate(0, 1, 0)
		p.PrevStart = p.Start.AddDate(0, -1, 0)
	case calYear:
		p.Start = time.Date(y, 1, 1, 0, 0, 0, 0, time.Local)
		p.End = p.Start.AddDate(1, 0, 0)
		p.PrevStart = p.Start.AddDate(-1, 0, 0)
	default:
		p.Start, p.End = p.Anchor.AddDate(0, 0, -6), p.Anchor.AddDate(0, 0, 1)
		p.PrevStart = p.Start.AddDate(0, 0, -7)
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
	for d := p.Start; d.Before(p.End); d = d.AddDate(0, 0, 1) {
		out = append(out, d)
	}
	return out
}

func (p calPeriod) Title() string {
	last := p.End.AddDate(0, 0, -1)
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

// Before names what the figures are compared with.
func (p calPeriod) Before() string {
	name := map[string]string{calDay: "day", calWeek: "week", calMonth: "month", calYear: "year"}[p.View]
	if p.PrevTo.Before(p.Start) {
		return "the " + name + " before, up to the same point"
	}
	return "the " + name + " before"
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
	return withQuery("/calendar", l.q, "view", view, "date", d)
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
		next = p.Anchor.AddDate(0, 0, 7)
	case calMonth:
		next = p.End.AddDate(0, 1, -1)
	case calYear:
		next = p.End.AddDate(1, 0, -1)
	}
	n.Prev = l.at(p.View, p.Start.AddDate(0, 0, -1))
	if !p.Current() {
		n.Next = l.at(p.View, next)
	}
	return n
}
