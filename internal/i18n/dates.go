package i18n

import (
	"strconv"
	"strings"
	"time"
)

// Dates has the names of days and months and the patterns of CLDR, where
// EEE is "Thu", EEEE "Thursday", d the day, MMM "Dec", MMMM "December" and y
// the year. h and a are the twelve-hour clock, H the other one. Text stands
// between single quotes.
type Dates struct {
	Months, ShortMonths       [12]string
	Days, ShortDays, Initials [7]string // from Sunday
	Clock, ClockSeconds, Hour string
	Day, DayYear              string // Dec 3
	Weekday, WeekdayYear      string // Thu, Dec 3
	LongDay, LongDayYear      string // December 3
	FullDay, FullDayYear      string // Thursday, December 3
	Month                     string // December 2026
	Stamp                     string // {date}, {time}
	Range, SameMonth          string // of {from} to {to}; SameMonth has a pattern for each end
}

// Format writes t in a pattern of Dates, in t's own zone.
func (l *Locale) Format(t time.Time, pattern string) string {
	d, out := l.Dates, strings.Builder{}
	for i := 0; i < len(pattern); {
		c := pattern[i]
		if c == '\'' {
			end := strings.IndexByte(pattern[i+1:], '\'')
			out.WriteString(pattern[i+1 : i+1+end])
			i += end + 2
			continue
		}
		n := 1
		for i+n < len(pattern) && pattern[i+n] == c {
			n++
		}
		switch c {
		case 'E':
			out.WriteString(pick(n, d.ShortDays[t.Weekday()], d.Days[t.Weekday()]))
		case 'M':
			out.WriteString(pick(n, d.ShortMonths[t.Month()-1], d.Months[t.Month()-1]))
		case 'd':
			out.WriteString(strconv.Itoa(t.Day()))
		case 'y':
			out.WriteString(strconv.Itoa(t.Year()))
		case 'H':
			out.WriteString(pad(t.Hour(), n))
		case 'h':
			out.WriteString(pad((t.Hour()+11)%12+1, n))
		case 'm':
			out.WriteString(pad(t.Minute(), n))
		case 's':
			out.WriteString(pad(t.Second(), n))
		case 'a':
			out.WriteString(map[bool]string{true: "AM", false: "PM"}[t.Hour() < 12])
		default:
			out.WriteString(pattern[i : i+n])
		}
		i += n
	}
	return out.String()
}

func pick(n int, short, long string) string {
	if n > 3 {
		return long
	}
	return short
}

func pad(v, width int) string {
	s := strconv.Itoa(v)
	if len(s) < width {
		return "0" + s
	}
	return s
}

// Stamp joins a date and a time.
func (l *Locale) Stamp(date, clock string) string {
	return strings.NewReplacer("{date}", date, "{time}", clock).Replace(l.Dates.Stamp)
}

// HourOf writes an hour of the day: "3 PM", "15h".
func (l *Locale) HourOf(h int) string {
	return l.Format(time.Date(2006, 1, 2, h%24, 0, 0, 0, time.UTC), l.Dates.Hour)
}

// ClockOf writes a full hour as the clock shows it: "3:00 PM", "15:00".
func (l *Locale) ClockOf(h int) string {
	return l.Format(time.Date(2006, 1, 2, h%24, 0, 0, 0, time.UTC), l.Dates.Clock)
}

// Between writes two dates of the same period, and says nothing twice.
func (l *Locale) Between(from, to time.Time) string {
	d := l.Dates
	first, last, join := d.DayYear, d.DayYear, d.Range
	switch {
	case from.Year() != to.Year():
	case from.Month() != to.Month():
		first = d.Day
	default:
		first, last, _ = strings.Cut(d.SameMonth, "|")
	}
	return strings.NewReplacer("{from}", l.Format(from, first), "{to}", l.Format(to, last)).Replace(join)
}

// Week lists the weekdays in the order of the calendar.
func (l *Locale) Week() [7]time.Weekday {
	var out [7]time.Weekday
	for i := range out {
		out[i] = (l.FirstDay + time.Weekday(i)) % 7
	}
	return out
}

// Into counts the days since the week began.
func (l *Locale) Into(day time.Weekday) int { return (int(day-l.FirstDay) + 7) % 7 }

// Weekend is Saturday and Sunday in every language here.
func Weekend(day time.Weekday) bool { return day == time.Saturday || day == time.Sunday }

// Upper starts a title with a capital. Portuguese and Spanish write the names
// of days and months without one.
func Upper(s string) string {
	for i, r := range s {
		return s[:i] + strings.ToUpper(string(r)) + s[i+len(string(r)):]
	}
	return s
}
