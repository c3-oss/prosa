package panel

import (
	"net/url"
	"strconv"
	"time"

	"github.com/c3-oss/prosa/internal/i18n"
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

var calViews = []windowOption{
	{calDay, i18n.Msg("Day")}, {calWeek, i18n.Msg("Week")}, {calMonth, i18n.Msg("Month")}, {calYear, i18n.Msg("Year")},
}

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

func (p calPeriod) Title(l *i18n.Locale) string {
	switch p.View {
	case calDay:
		return i18n.Upper(l.Format(p.Start, l.Dates.FullDayYear))
	case calMonth:
		return i18n.Upper(l.Format(p.Start, l.Dates.Month))
	case calYear:
		return strconv.Itoa(p.Start.Year())
	}
	return l.Between(p.Start, addDays(p.End, -1))
}

// Phrase opens a sentence about the period.
func (p calPeriod) Phrase(l *i18n.Locale) string {
	last, thisYear := addDays(p.End, -1), p.Start.Year() == p.Today.Year()
	switch {
	case p.View == calDay && p.Current():
		return l.T("Today")
	case p.View == calDay && p.End.Equal(p.Today):
		return l.T("Yesterday")
	case p.View == calDay && thisYear:
		return l.T("On {day}", "day", l.Format(p.Start, l.Dates.LongDay))
	case p.View == calDay:
		return l.T("On {day}", "day", l.Format(p.Start, l.Dates.LongDayYear))
	case p.View == calMonth && p.Current():
		return l.T("This month")
	case p.View == calMonth && thisYear:
		return l.T("In {month}", "month", l.Dates.Months[p.Start.Month()-1])
	case p.View == calMonth:
		return l.T("In {month}", "month", l.Format(p.Start, l.Dates.Month))
	case p.View == calYear && p.Current():
		return l.T("This year")
	case p.View == calYear:
		return l.T("In {year}", "year", strconv.Itoa(p.Start.Year()))
	case p.Current():
		return windowPhrase(l, "7d")
	}
	return l.T("From {from} to {to} // two dates", "from", l.Format(p.Start, l.Dates.Day), "to", l.Format(last, l.Dates.Day))
}

// calLinks builds the calendar's own URLs. The filters of q carry over.
type calLinks struct {
	q     url.Values
	today time.Time
}

var calSteps = map[string][2]string{
	calDay:   {i18n.Msg("Previous day"), i18n.Msg("Next day")},
	calWeek:  {i18n.Msg("Previous week"), i18n.Msg("Next week")},
	calMonth: {i18n.Msg("Previous month"), i18n.Msg("Next month")},
	calYear:  {i18n.Msg("Previous year"), i18n.Msg("Next year")},
}

func (c calLinks) at(view string, date time.Time) string {
	d := ""
	if date.Before(c.today) {
		d = date.Format(time.DateOnly)
	}
	return withQuery("/", c.q, "view", view, "date", d)
}

type calNav struct {
	Prev, Next, Today    string
	PrevLabel, NextLabel string
	IsToday              bool
}

func (c calLinks) nav(l *i18n.Locale, p calPeriod) calNav {
	n := calNav{Today: c.at(p.View, c.today), IsToday: p.Current(), PrevLabel: l.T(calSteps[p.View][0]), NextLabel: l.T(calSteps[p.View][1])}
	next := p.End
	switch p.View {
	case calWeek:
		next = stepDays(p.Anchor, 7)
	case calMonth:
		next = addDays(dayOf(p.End.Year(), p.End.Month()+1, 1), -1)
	case calYear:
		next = addDays(dayOf(p.End.Year()+1, 1, 1), -1)
	}
	n.Prev = c.at(p.View, addDays(p.Start, -1))
	if !p.Current() {
		n.Next = c.at(p.View, next)
	}
	return n
}
