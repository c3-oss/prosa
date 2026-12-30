package render

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/c3-oss/prosa/pkg/session"
)

// fact is one short piece of a line of numbers.
type fact struct {
	text  string
	style lipgloss.Style
}

// spread writes left at the start of the line and facts at its end. When they do not all
// fit, the last facts go.
func spread(left string, facts []fact, width int) string {
	room := width - lipgloss.Width(left) - 2
	for len(facts) > 0 {
		texts := make([]string, len(facts))
		for i, f := range facts {
			texts[i] = f.text
		}
		if used := lipgloss.Width(strings.Join(texts, " · ")); used <= room {
			for i, f := range facts {
				st := f.style
				if st.GetForeground() == (lipgloss.NoColor{}) {
					st = StyleMuted
				}
				texts[i] = st.Render(f.text)
			}
			return left + strings.Repeat(" ", room+2-used) + strings.Join(texts, StyleMuted.Render(" · "))
		}
		facts = facts[:len(facts)-1]
	}
	return left
}

// hint is a muted line about what to do next. Commands stand between backticks, which
// give way to the accent color where there is one.
func hint(s string) string {
	if lipgloss.ColorProfile() == termenv.Ascii {
		return s
	}
	parts := strings.Split(s, "`")
	for i, part := range parts {
		switch {
		case part == "":
		case i%2 == 1:
			parts[i] = StyleAccent.Render(part)
		default:
			parts[i] = StyleMuted.Render(part)
		}
	}
	return strings.Join(parts, "")
}

// fitHint drops the last parts of a hint until it fits on one line. The first command stays.
func fitHint(s string, width int) string {
	for lipgloss.Width(hint(s)) > width {
		cut := strings.LastIndex(s, " · ")
		if cut < 0 || !strings.Contains(s[:cut], "`") {
			break
		}
		s = s[:cut]
	}
	return hint(s)
}

// Hint is hint for text that a command writes on its own.
func Hint(s string) string { return hint(s) }

func plural(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return formatInt(int64(n)) + " " + noun
}

// compactInt writes n in at most five columns: 980, 5.4K, 412K, 1.2M.
func compactInt(n int64) string {
	units := []string{"", "K", "M", "B", "T"}
	v, unit := float64(n), 0
	for v >= 999.5 && unit < len(units)-1 {
		v /= 1000
		unit++
	}
	digits := 0
	if unit > 0 && v < 99.95 {
		digits = 1
	}
	return strings.TrimSuffix(strconv.FormatFloat(v, 'f', digits, 64), ".0") + units[unit]
}

// shortDuration is humanDuration for views that people read: 40s, 24m, 1h 36m.
func shortDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", max(int(d.Seconds()), 0))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("%dh %02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

func sessionTokens(s session.Session) int64 {
	if s.Usage == nil {
		return 0
	}
	return s.Usage.TotalTokens
}

// sessionTitle is what the session was about, on one line.
func sessionTitle(s session.Session) string {
	if s.FirstPrompt == nil {
		return NoPromptPlaceholder
	}
	text, ok := CleanFirstPrompt(normalizeDisplayText(*s.FirstPrompt))
	if !ok || text == "" {
		return NoPromptPlaceholder
	}
	return text
}

type span struct{ from, to time.Time }

// openCutoff separates work from sessions left open, as in the panel: one that lasts this
// long was waiting for most of it, so it adds no time.
const openCutoff = 12 * time.Hour

// runningTime counts overlapping sessions once, both per local day and in total.
func runningTime(items []TimelineItem) (map[time.Time]time.Duration, time.Duration) {
	spans := make([]span, 0, len(items))
	for _, item := range items {
		s := item.Session
		if d := s.LastActivityAt.Sub(s.StartedAt); d > 0 && d < openCutoff {
			spans = append(spans, span{s.StartedAt, s.LastActivityAt})
		}
	}
	slices.SortFunc(spans, func(a, b span) int { return a.from.Compare(b.from) })
	byDay := make(map[time.Time]time.Duration)
	var total time.Duration
	var end time.Time
	for _, s := range spans {
		if !s.to.After(end) {
			continue
		}
		if s.from.Before(end) {
			s.from = end
		}
		total += s.to.Sub(s.from)
		end = s.to

		// A session shorter than openCutoff can cross at most one midnight.
		day := localDay(s.from)
		if next := day.AddDate(0, 0, 1); s.to.After(next) {
			byDay[next] += s.to.Sub(next)
			s.to = next
		}
		byDay[day] += s.to.Sub(s.from)
	}
	return byDay, total
}

func localDay(t time.Time) time.Time {
	t = t.Local()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
}

// dayTitle names a day twice: how far away it is, and its date.
func dayTitle(day, now time.Time) (string, string) {
	date := "January 2"
	if day.Year() != now.Year() {
		date += ", 2006"
	}
	name := DayHeader(day, now)
	switch name {
	case day.Weekday().String():
		return name, day.Format(date)
	case day.Format("Jan 02"):
		return day.Format(date), day.Weekday().String()
	}
	return name, day.Format("Monday, " + date)
}
