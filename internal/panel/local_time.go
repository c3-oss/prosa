package panel

import "time"

// Days and hours of the local clock. Neither has a fixed length, and where the
// clock changes at midnight a day starts at another time. Every moment belongs
// to one day, which lasts until the next one starts.

func localDay(t time.Time) time.Time {
	t = t.In(time.Local)
	y, m, d := t.Date()
	if start, _ := t.ZoneBounds(); start.IsZero() || t.Sub(start) > 24*time.Hour {
		return dayOf(y, m, d)
	}
	if next := dayOf(y, m, d+1); !next.After(t) { // the clock went back over midnight
		return next
	}
	return dayOf(y, m, d)
}

func localDate(t time.Time) string { return localDay(t).Format(time.DateOnly) }

// dayOf is the first moment of a date. Out of range values carry over.
func dayOf(y int, m time.Month, d int) time.Time {
	t := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	start, end := t.ZoneBounds()
	ty, tm, td := t.Date()
	if time.Date(ty, tm, td, 0, 0, 0, 0, time.UTC).Before(time.Date(y, m, d, 0, 0, 0, 0, time.UTC)) {
		return end // midnight was skipped
	}
	if start.IsZero() {
		return t
	}
	_, now := t.Zone()
	_, before := start.Add(-1).Zone()
	if first := t.Add(time.Duration(now-before) * time.Second); now < before && first.Before(start) {
		return first // midnight came twice
	}
	return t
}

func addDays(t time.Time, n int) time.Time {
	from := localDay(t)
	y, m, d := from.Date()
	to := dayOf(y, m, d+n)
	if n < 0 && !to.Before(from) { // that date was skipped
		return localDay(from.Add(-1))
	}
	return to
}

// stepDays moves by days that exist.
func stepDays(day time.Time, n int) time.Time {
	for ; n > 0; n-- {
		day = nextDay(day)
	}
	for ; n < 0; n++ {
		day = localDay(day.Add(-1))
	}
	return day
}

func parseDay(s string) (time.Time, bool) {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return time.Time{}, false
	}
	return dayOf(t.Date()), true
}

// nextDay is when t's date ends.
func nextDay(t time.Time) time.Time { return addDays(t, 1) }

// nextHour is when t's hour ends: at the next full hour of the clock, or when
// the clock is changed.
func nextHour(t time.Time) time.Time {
	t = t.In(time.Local)
	next := t.Add(time.Hour - time.Duration(t.Minute())*time.Minute - time.Duration(t.Second())*time.Second - time.Duration(t.Nanosecond()))
	if _, end := t.ZoneBounds(); !end.IsZero() && end.Before(next) {
		return end
	}
	return next
}

// repeated reports a time that the clock shows twice because it goes back.
func repeated(t time.Time) bool {
	t = t.In(time.Local)
	_, now := t.Zone()
	start, end := t.ZoneBounds()
	if !start.IsZero() {
		_, before := start.Add(-1).Zone()
		if t.Before(start.Add(time.Duration(before-now) * time.Second)) {
			return true
		}
	}
	if end.IsZero() {
		return false
	}
	_, after := end.In(time.Local).Zone()
	return !t.Before(end.Add(-time.Duration(now-after) * time.Second))
}
