package panel

import (
	"math"
	"time"

	"github.com/c3-oss/prosa/internal/i18n"
)

const yearWeeks = 53

// yearStrip is the last year by week and weekday. Every day
// links to its place in the day list. The style sheet lays the weeks out from
// left to right, or from the latest down.
type yearStrip struct {
	Weekdays       []yearRow
	Months         []yearMonth
	Days           []yearDay
	Weeks          int
	WinFrom, WinTo int // the weeks of the page's window; 0 when it covers all
	Streak         int
	Longest        int // days in a row with sessions
	Peak           yearDay
	PeakText       string
	Scale          []reliefKey
}

// yearMonth has the first and the last week that belong to the month. Weeks
// and weekdays are grid lines, from 2: the first holds the labels.
type yearMonth struct {
	Label       string
	First, Last int
	Tight       bool // no room for the label above the weeks
}

// yearRow names a weekday beside its row. Only some have room.
type yearRow struct {
	Label string
	Row   int
}

type yearDay struct {
	Date, Title, URL string
	Value            string
	Level            int
	Weekday, Week    int
	Marked           bool
	First            bool // the Tab key lands here
}

// yearStart is the first day of the week the strip begins with.
func yearStart(l *i18n.Locale, now time.Time) time.Time {
	return addDays(now, -l.Into(localDay(now).Weekday())-7*(yearWeeks-1))
}

func buildYearStrip(l *i18n.Locale, facts []*fact, from time.Time, window span, until time.Time, measure, marked string, dayURL func(date string) string) *yearStrip {
	amounts := timeline{l: l, key: time.DateOnly, until: until}.split(map[string][]*fact{"": facts}, measure)[""]
	// The scale counts whole steps, so cents and minutes keep small days apart.
	step := map[string]float64{measureHours: 60, measureSpend: 100}[measure]
	if step == 0 {
		step = 1
	}
	today := localDate(nowFn())
	first := from.Format(time.DateOnly)
	var peak float64
	for date, v := range amounts {
		if date >= first && date <= today {
			peak = max(peak, v)
		}
	}
	scale := newRelief(int64(math.Ceil(peak * step)))

	s := &yearStrip{Weeks: yearWeeks, Scale: scale.Legend(l)}
	for _, day := range []time.Weekday{time.Monday, time.Wednesday, time.Friday} {
		s.Weekdays = append(s.Weekdays, yearRow{l.Dates.ShortDays[day], l.Into(day) + 2})
	}
	for i, from := range scale {
		s.Scale[i].From = formatAmount(l, measure, float64(from)/step)
	}
	week := map[string]int{}
	for i := range yearWeeks * 7 {
		day := addDays(from, i)
		if l.Into(day.Weekday()) != i%7 { // that date was skipped
			continue
		}
		date := day.Format(time.DateOnly)
		if date > today {
			break
		}
		week[date] = i/7 + 2
		if i == 0 || day.Day() == 1 {
			first := i/7 + 2
			if i%7 != 0 {
				first++
			}
			s.Months = append(s.Months, yearMonth{
				Label: l.Dates.ShortMonths[day.Month()-1], First: first, Last: first, Tight: first > yearWeeks-1 || i == 0 && day.Day() >= 20,
			})
		}
		if i%7 == 6 || date == today {
			s.Months[len(s.Months)-1].Last = i/7 + 2
		}
		v := amounts[date]
		value := l.T("nothing")
		if v > 0 {
			value = amountWords(l, measure, v)
		}
		yd := yearDay{
			Date: date, Value: value, Title: i18n.Upper(l.Format(day, l.Dates.WeekdayYear)) + ": " + value, URL: dayURL(date),
			Level: scale.level(int64(math.Ceil(v * step))), Weekday: i%7 + 2, Week: i/7 + 2, Marked: date == marked,
		}
		if v > 0 && v == peak {
			s.Peak, s.PeakText = yd, l.Format(day, l.Dates.WeekdayYear)+" ("+value+")"
		}
		s.Days = append(s.Days, yd)
	}
	if n := len(s.Days); n > 0 {
		s.Days[n-1].First = true
	}
	started := make(map[string]bool, len(amounts))
	for _, f := range facts {
		started[localDate(f.Start)] = true
	}
	run := 0
	for _, d := range s.Days {
		run++
		if !started[d.Date] {
			run = 0
		}
		s.Longest = max(s.Longest, run)
	}
	for i := len(s.Days) - 1; i >= 0; i-- {
		if !started[s.Days[i].Date] {
			if s.Days[i].Date == today {
				continue // today may still get its first session
			}
			break
		}
		s.Streak++
	}
	if window.from.After(from) {
		s.WinFrom, s.WinTo = week[localDate(window.from)], week[localDate(window.to)]
	}
	return s
}
