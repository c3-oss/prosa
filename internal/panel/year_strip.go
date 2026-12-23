package panel

import (
	"math"
	"time"
)

const yearWeeks = 53

// yearStrip is the last year as one column per week, Monday first. Every day
// links to its place in the day list.
type yearStrip struct {
	Months  []yearMonth
	Days    []yearDay
	Weeks   int
	WinFrom int // grid column where the page's window starts; 0 when it covers all
	WinTo   int // and the grid line where it ends; -1 is the last
	Streak  int
	Peak    yearDay
	Marked  string
	Today   string
}

// Rows and columns are grid lines: the first of each holds the labels.
type yearMonth struct {
	Label  string
	Column int
}

type yearDay struct {
	Date, Title, URL string
	Value            string
	Level            int
	Row, Column      int
	Marked           bool
	First            bool // the Tab key lands here
}

// yearStart is the Monday the strip begins on.
func yearStart(now time.Time) time.Time {
	return addDays(now, -sinceMonday(localDay(now))-7*(yearWeeks-1))
}

func buildYearStrip(facts []*fact, from time.Time, window span, until time.Time, measure, marked string, dayURL func(date string) string) *yearStrip {
	amounts := timeline{key: time.DateOnly, until: until}.split(map[string][]*fact{"": facts}, measure)[""]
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

	s := &yearStrip{Weeks: yearWeeks, Marked: marked, Today: today}
	for i := range yearWeeks * 7 {
		day := addDays(from, i)
		if sinceMonday(day) != i%7 { // that date was skipped
			continue
		}
		date := day.Format(time.DateOnly)
		if date > today {
			break
		}
		if day.Day() == 1 || i == 0 && day.Day() < 20 {
			column := i/7 + 1
			if i%7 != 0 && day.Day() == 1 {
				column++
			}
			if column < yearWeeks {
				s.Months = append(s.Months, yearMonth{day.Format("Jan"), column + 1})
			}
		}
		v := amounts[date]
		value := "nothing"
		if v > 0 {
			value = withUnit(formatAmount(measure, v), measure)
		}
		yd := yearDay{
			Date: date, Value: value, Title: day.Format("Mon, 2 Jan 2006") + ": " + value, URL: dayURL(date),
			Level: scale.level(int64(math.Ceil(v * step))), Row: i%7 + 2, Column: i/7 + 2, Marked: date == marked,
		}
		if v > 0 && v == peak {
			s.Peak = yd
		}
		s.Days = append(s.Days, yd)
	}
	if n := len(s.Days); n > 0 {
		s.Days[n-1].First = true
	}
	for i := len(s.Days) - 1; i >= 0; i-- {
		if amounts[s.Days[i].Date] == 0 {
			if s.Days[i].Date == today {
				continue // today may still get its first session
			}
			break
		}
		s.Streak++
	}
	column := func(t time.Time) int { return int(t.Sub(from).Hours()/24)/7 + 2 }
	if window.from.After(from) {
		s.WinFrom, s.WinTo = column(window.from), -1
		if window.to.Before(until) {
			s.WinTo = column(window.to) + 1
		}
	}
	return s
}
