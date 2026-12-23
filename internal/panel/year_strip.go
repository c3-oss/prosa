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
	y, m, d := now.In(time.Local).Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	return today.AddDate(0, 0, -sinceMonday(today)-7*(yearWeeks-1))
}

func buildYearStrip(facts []*fact, from, windowSince time.Time, measure, marked string, dayURL func(date string) string) *yearStrip {
	amounts := map[string]float64{}
	if measure == measureHours {
		amounts = openHours(facts, time.DateOnly)
	} else {
		for _, f := range facts {
			amounts[localDate(f.Start)] += (&tally{Sessions: 1, Tokens: f.Tokens, Cost: f.Cost}).amount(measure)
		}
	}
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
		day := from.AddDate(0, 0, i)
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
	if windowSince.After(from) {
		s.WinFrom = int(windowSince.Sub(from).Hours()/24)/7 + 2
	}
	return s
}
