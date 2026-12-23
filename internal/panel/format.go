package panel

import (
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/i18n"
)

func parsePanelInt(s string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return n
}

// displayModel turns a raw model id into a compact, human label for display.
// Presentation only — callers keep the raw id for links, filters, and map
// keys. Examples:
//
//	claude-opus-4-8            → "Opus 4.8"
//	claude-sonnet-4-6          → "Sonnet 4.6"
//	claude-haiku-4-5-20251001  → "Haiku 4.5"   (trailing date stamp dropped)
//	claude-fable-5-1           → "Fable 5.1"
//	claude-3-5-sonnet          → "Sonnet 3.5"  (older ordering)
//	gpt-5.5                    → "GPT-5.5"
//	gpt-5.3-codex              → "GPT-5.3 Codex"
//	gpt-daybreak-blue-latest   → "GPT-Daybreak Blue" (trailing "latest" dropped)
//	gemini-2.5-pro             → "Gemini 2.5 Pro"
//	"" / "(none)"              → "Unknown model"
func displayModel(l *i18n.Locale, raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || s == noModel {
		return l.T("Unknown model")
	}
	low := strings.ToLower(s)

	switch {
	case strings.HasPrefix(low, "claude-"):
		parts := strings.Split(s[len("claude-"):], "-")
		if n := len(parts); n > 1 && isDateStamp(parts[n-1]) {
			parts = parts[:n-1]
		}
		tier := ""
		ver := make([]string, 0, len(parts))
		for _, p := range parts {
			switch strings.ToLower(p) {
			case "opus", "sonnet", "haiku", "fable", "mythos":
				tier = titleWord(p)
			default:
				ver = append(ver, p)
			}
		}
		if tier == "" {
			return titleWords(s[len("claude-"):])
		}
		if len(ver) == 0 {
			return tier
		}
		return tier + " " + strings.Join(ver, ".")

	case strings.HasPrefix(low, "gpt-"):
		tail := strings.TrimSuffix(s[len("gpt-"):], "-latest")
		segs := strings.SplitN(tail, "-", 2)
		out := "GPT-" + titleWord(segs[0])
		if len(segs) == 2 && segs[1] != "" {
			out += " " + titleWords(segs[1])
		}
		return out

	case strings.HasPrefix(low, "gemini-"):
		return "Gemini " + titleWords(s[len("gemini-"):])
	}

	return titleWords(s)
}

// displayAgent renders a raw agent id as a human label for display
// ("claude-code" → "Claude Code", "codex" → "Codex"). Presentation only —
// callers keep the raw id for links, filters, and badges.
func displayAgent(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return s
	}
	if s == "opencode" {
		return "OpenCode"
	}
	return titleWords(s)
}

// isDateStamp reports whether s is an 8-digit YYYYMMDD-style suffix.
func isDateStamp(s string) bool {
	if len(s) != 8 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// titleWord upper-cases the first rune of a single word and lower-cases the
// rest ("opus" → "Opus"); version-like tokens with a leading digit pass
// through unchanged.
func titleWord(s string) string {
	if s == "" {
		return s
	}
	if s[0] >= '0' && s[0] <= '9' {
		return s
	}
	return strings.ToUpper(s[:1]) + strings.ToLower(s[1:])
}

// titleWords splits on dashes/spaces and title-cases each word, upper-casing
// the few acronyms we render ("gpt" → "GPT"). Used for vendor suffixes and
// the unknown-vendor fallback.
func titleWords(s string) string {
	fields := strings.FieldsFunc(s, func(r rune) bool { return r == '-' || r == ' ' })
	for i, f := range fields {
		switch strings.ToLower(f) {
		case "gpt":
			fields[i] = "GPT"
		default:
			fields[i] = titleWord(f)
		}
	}
	return strings.Join(fields, " ")
}

func sortedKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// commas joins the parts that say something.
func commas(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), ", ")
}

// calHours is Hours for something that has blocks, so it is never zero.
func calHours(l *i18n.Locale, h float64) string {
	if h <= 0 {
		return l.Length(0)
	}
	return l.Hours(h)
}

// calShort is calHours in few letters: "8.3h", and minutes under an hour.
func calShort(l *i18n.Locale, h float64) string {
	if h < 1 {
		return calHours(l, h)
	}
	return l.HoursOf(l.Decimal(h, 1))
}

// wall writes a time as the clock shows it, with the zone when it shows it
// twice.
func wall(l *i18n.Locale, t time.Time, pattern string) string {
	t = t.In(time.Local)
	if repeated(t) {
		return l.Format(t, pattern) + " " + t.Format("MST")
	}
	return l.Format(t, pattern)
}

func clock(l *i18n.Locale, t time.Time) string { return wall(l, t, l.Dates.Clock) }

func clockSeconds(l *i18n.Locale, t time.Time) string { return wall(l, t, l.Dates.ClockSeconds) }

// stamp is a date and time in full.
func stamp(l *i18n.Locale, t time.Time) string {
	return l.Stamp(l.Format(t.In(time.Local), l.Dates.DayYear), clock(l, t))
}

func stampSeconds(l *i18n.Locale, t time.Time) string {
	return l.Stamp(l.Format(t.In(time.Local), l.Dates.DayYear), clockSeconds(l, t))
}

// nearDay names today and yesterday, and no other day.
func nearDay(l *i18n.Locale, day time.Time) string {
	switch today := localDay(nowFn()); {
	case day.Equal(today):
		return l.T("Today")
	case day.Equal(addDays(today, -1)):
		return l.T("Yesterday")
	}
	return ""
}

// dayBucket names a local day: "Today", "Yesterday", or a dated weekday, with
// the year when it is not the current one.
func dayBucket(l *i18n.Locale, t time.Time) string {
	day := localDay(t)
	if near := nearDay(l, day); near != "" {
		return near
	}
	if day.Year() == localDay(nowFn()).Year() {
		return i18n.Upper(l.Format(day, l.Dates.Weekday))
	}
	return i18n.Upper(l.Format(day, l.Dates.WeekdayYear))
}

// dayTime dates a session in a list that is not split by day.
func dayTime(l *i18n.Locale, t time.Time) string {
	day := localDay(t)
	if near := nearDay(l, day); near != "" {
		return near + " " + clock(l, t)
	}
	if day.Year() == localDay(nowFn()).Year() {
		return l.Stamp(l.Format(day, l.Dates.Day), clock(l, t))
	}
	return l.Format(day, l.Dates.DayYear)
}

// longDay writes a YYYY-MM-DD day for a sentence.
func longDay(l *i18n.Locale, day string) string {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return day
	}
	if t.Year() != nowFn().Year() {
		return l.Format(t, l.Dates.LongDayYear)
	}
	return l.Format(t, l.Dates.LongDay)
}

// relativeTime says how long ago t was.
func relativeTime(l *i18n.Locale, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return l.Ago(nowFn().Sub(t))
}
