package i18n

import (
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Numbers says how a language writes numbers. The patterns have # where the
// number goes.
type Numbers struct {
	Decimal, Group string
	GroupFrom      int // digits of the shortest number with a separator
	Percent, USD   string
	Compact        []Unit // the largest first
	Words          []Unit // for sentences: "65.8 billion"
}

// Unit shortens the numbers from From on. Name has the singular and the plural.
type Unit struct {
	From, Div float64
	Name      string
}

// Lengths has the patterns for how long something took, and how long ago it
// was. Those of Ago have the singular and the plural.
type Lengths struct {
	Day, Hour, Minute, Second string
	Now                       string
	Ago                       [6]string // minutes, hours, days, weeks, months, years
}

const minus = "-"

// Int writes a whole number with its separators.
func (l *Locale) Int(n int64) string { return l.digits(float64(n), 0) }

// Whole is Int for any integer type, as templates have them.
func (l *Locale) Whole(n any) string { return l.Int(reflect.ValueOf(n).Int()) }

// Decimal writes a number with up to digits decimals.
func (l *Locale) Decimal(v float64, digits int) string {
	s := l.digits(v, digits)
	if digits > 0 {
		s = strings.TrimSuffix(strings.TrimRight(s, "0"), l.Numbers.Decimal)
	}
	return s
}

func (l *Locale) digits(v float64, digits int) string {
	s := strconv.FormatFloat(math.Abs(v), 'f', digits, 64)
	whole, part, _ := strings.Cut(s, ".")
	if len(whole) >= l.Numbers.GroupFrom {
		for i := len(whole) - 3; i > 0; i -= 3 {
			whole = whole[:i] + l.Numbers.Group + whole[i:]
		}
	}
	if part != "" {
		whole += l.Numbers.Decimal + part
	}
	if v < 0 && strings.Trim(s, "0.") != "" {
		return minus + whole
	}
	return whole
}

// Count is a whole number for N.
func (l *Locale) Count(n int64) Num { return Num{l.Int(n), l.Plural(float64(n), false)} }

// Compact shortens a large number: "1.2M". Under a thousand it is exact.
func (l *Locale) Compact(n int64) string { return l.CompactNum(n).Text }

// CompactNum is Compact for N. Some languages say "of" after a million.
func (l *Locale) CompactNum(n int64) Num {
	v := float64(n)
	u, scaled := l.unit(l.Numbers.Compact, v)
	if u == nil {
		return l.Count(n)
	}
	shown := rounded(scaled)
	return Num{l.Decimal(shown, 1) + u.Name, l.Plural(shown*u.Div, true)}
}

// Scaled shortens v by the unit that v itself has, with a fixed number of
// decimals. The steps of an axis tell each other apart this way.
func (l *Locale) Scaled(v float64, digits int) string {
	u, scaled := l.unit(l.Numbers.Compact, v)
	if u == nil {
		return l.digits(v, digits)
	}
	return l.digits(scaled, digits) + u.Name
}

// ScaleOf is what Scaled divides v by.
func (l *Locale) ScaleOf(v float64) float64 {
	if u, _ := l.unit(l.Numbers.Compact, v); u != nil {
		return u.Div
	}
	return 1
}

// InWords writes a large number for a sentence: "65.8 billion".
func (l *Locale) InWords(n int64) Num {
	v := float64(n)
	u, scaled := l.unit(l.Numbers.Words, v)
	if u == nil {
		return l.Count(n)
	}
	shown := rounded(scaled)
	one, many, _ := strings.Cut(u.Name, "|")
	if l.Plural(shown, true) != 0 {
		one = many
	}
	return Num{l.Decimal(shown, 1) + one, l.Plural(shown*u.Div, true)}
}

// rounded is a shortened number as it is shown. The words around it follow it.
func rounded(scaled float64) float64 {
	exact := math.Pow10(decimals(scaled))
	return math.Round(scaled*exact) / exact
}

func decimals(scaled float64) int {
	if math.Abs(scaled) >= 1000 {
		return 0
	}
	return 1
}

// unit is the one that v is written in once it is rounded: 999,990 is 1M.
func (l *Locale) unit(units []Unit, v float64) (*Unit, float64) {
	abs := math.Abs(v)
	at := slices.IndexFunc(units, func(u Unit) bool { return abs >= u.From })
	if at < 0 {
		return nil, v
	}
	if at > 0 {
		if rounded(abs/units[at].Div)*units[at].Div >= units[at-1].From {
			at--
		}
	}
	return &units[at], v / units[at].Div
}

// Percent writes a number that is a percentage already.
func (l *Locale) Percent(pct float64, digits int) string {
	return strings.Replace(l.Numbers.Percent, "#", l.Decimal(pct, digits), 1)
}

// Change writes a percentage with its sign.
func (l *Locale) Change(pct int) string {
	s := l.Percent(float64(pct), 0)
	if pct >= 0 {
		return "+" + s
	}
	return s
}

// Share writes a part of a whole and keeps small parts visible.
func (l *Locale) Share(part, whole float64) string {
	if whole <= 0 || part <= 0 {
		return l.Percent(0, 0)
	}
	pct := part / whole * 100
	switch {
	case pct < 0.1:
		return "<" + l.Percent(0.1, 1)
	case pct < 0.95:
		return l.Percent(pct, 1)
	}
	return l.Percent(pct, 0)
}

// USD writes dollars and cents.
func (l *Locale) USD(v float64) string { return l.dollars(v, l.digits(math.Abs(v), 2)) }

// USDShort drops the cents once they no longer matter.
func (l *Locale) USDShort(v float64) string {
	if math.Abs(v) < 100 {
		return l.USD(v)
	}
	return l.dollars(v, l.digits(math.Abs(v), 0))
}

// USDOf puts the currency beside a number that is already written.
func (l *Locale) USDOf(number string) string { return strings.Replace(l.Numbers.USD, "#", number, 1) }

func (l *Locale) dollars(v float64, number string) string {
	if v < 0 && strings.Trim(number, "0.,") != "" {
		return minus + l.USDOf(number)
	}
	return l.USDOf(number)
}

// Size writes a number of bytes.
func (l *Locale) Size(n int64) string {
	v, unit := float64(n), "B"
	for _, next := range []string{"KB", "MB", "GB"} {
		if v < 1024 {
			break
		}
		v, unit = v/1024, next
	}
	digits := 0
	if v < 10 && unit != "B" {
		digits = 1
	}
	return l.Decimal(v, digits) + " " + unit
}

func (l *Locale) length(pattern string, n int) string {
	one, many, two := strings.Cut(pattern, "|")
	if two && n != 1 {
		one = many
	}
	return strings.Replace(one, "#", l.Int(int64(n)), 1)
}

// Duration writes a length with its two largest units. Nothing is a dash.
func (l *Locale) Duration(d time.Duration) string {
	two := func(big, small string, a, b int) string {
		if b == 0 {
			return l.length(big, a)
		}
		return l.length(big, a) + " " + l.length(small, b)
	}
	u := l.Lengths
	switch {
	case d <= 0:
		return "—"
	case d < time.Minute:
		return l.length(u.Second, int(d.Round(time.Second).Seconds()))
	case d < 5*time.Minute:
		return two(u.Minute, u.Second, int(d/time.Minute), int(d%time.Minute/time.Second))
	case d < time.Hour:
		return l.length(u.Minute, int(d/time.Minute))
	case d < 24*time.Hour:
		return two(u.Hour, u.Minute, int(d/time.Hour), int(d%time.Hour/time.Minute))
	}
	return two(u.Day, u.Hour, int(d/(24*time.Hour)), int(d%(24*time.Hour)/time.Hour))
}

// Length is Duration to the minute, for what took at least a moment.
func (l *Locale) Length(d time.Duration) string {
	if d < time.Minute {
		return "<" + l.length(l.Lengths.Minute, 1)
	}
	return l.Duration(d.Round(time.Minute))
}

// Hours writes a sum of hours. It never turns into days.
func (l *Locale) Hours(h float64) string {
	mins := int(math.Round(h * 60))
	switch {
	case h <= 0:
		return l.length(l.Lengths.Hour, 0)
	case mins < 60:
		return l.Length(time.Duration(mins) * time.Minute)
	case mins >= 100*60:
		return l.length(l.Lengths.Hour, int(math.Round(h)))
	case mins%60 == 0:
		return l.length(l.Lengths.Hour, mins/60)
	}
	return l.length(l.Lengths.Hour, mins/60) + " " + l.length(l.Lengths.Minute, mins%60)
}

// HoursOf puts the unit beside a number that is already written.
func (l *Locale) HoursOf(number string) string {
	return strings.Replace(l.Lengths.Hour, "#", number, 1)
}

// DaysOf is HoursOf for days.
func (l *Locale) DaysOf(number string) string {
	return strings.Replace(l.Lengths.Day, "#", number, 1)
}

// Minutes, for the names of buckets.
func (l *Locale) Minutes(number string) string {
	return strings.Replace(l.Lengths.Minute, "#", number, 1)
}

// Ago says how long ago something was.
func (l *Locale) Ago(d time.Duration) string {
	const day = 24 * time.Hour
	d = d.Abs()
	if d < time.Minute {
		return l.Lengths.Now
	}
	for i, u := range []struct{ below, unit time.Duration }{
		{time.Hour, time.Minute}, {day, time.Hour}, {7 * day, day}, {30 * day, 7 * day}, {365 * day, 30 * day}, {math.MaxInt64, 365 * day},
	} {
		if d < u.below {
			return l.length(l.Lengths.Ago[i], int(d/u.unit))
		}
	}
	return ""
}

// List joins words the way a sentence does: "a, b and c".
func (l *Locale) List(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	last := words[len(words)-1]
	return strings.Join(words[:len(words)-1], ", ") + " " + l.Join(last) + " " + last
}
