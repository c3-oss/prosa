package panel

import (
	"html/template"
	"math"
	"slices"
	"strings"

	"github.com/c3-oss/prosa/internal/i18n"
)

// sentences puts one after the other.
func sentences(parts ...template.HTML) template.HTML {
	var out strings.Builder
	for i, part := range parts {
		if i > 0 {
			out.WriteByte(' ')
		}
		out.WriteString(string(part))
	}
	return template.HTML(out.String()) //nolint:gosec // each part is HTML already
}

// shareWords turns a share of the sessions into everyday words.
func shareWords(l *i18n.Locale, share float64) string {
	switch {
	case share >= 1:
		return l.T("All of your sessions // before: start between 2 PM and 6 PM")
	case share >= .85:
		return l.T("Nearly all of your sessions // before: start between 2 PM and 6 PM")
	case share >= .7:
		return l.T("Most of your sessions // before: start between 2 PM and 6 PM")
	case share > .52:
		return l.T("More than half of your sessions // before: start between 2 PM and 6 PM")
	case share >= .48:
		return l.T("About half of your sessions // before: start between 2 PM and 6 PM")
	case share >= .42:
		return l.T("Nearly half of your sessions // before: start between 2 PM and 6 PM")
	case share >= .31 && share < .36:
		return l.T("About a third of your sessions // before: start between 2 PM and 6 PM")
	case share >= .23 && share < .28:
		return l.T("About a quarter of your sessions // before: start between 2 PM and 6 PM")
	}
	return l.T("{share} of your sessions // before: start between 2 PM and 6 PM", "share", l.Share(share, 1))
}

func tokenWords(l *i18n.Locale, n int64) string {
	return l.N(l.InWords(n), "{n} token|{n} tokens")
}

// windowBefore names the window a comparison is made with.
func windowBefore(l *i18n.Locale, last string) string {
	n, hours := windowLength(last)
	switch {
	case last == "365d":
		return l.T("in the year before")
	case hours:
		return l.N(n, "in the hour before|in the {n} hours before")
	}
	return l.N(n, "in the day before|in the {n} days before")
}

// onDay has the weekdays from Sunday, as a sentence names them.
var onDay = [7]string{
	i18n.Msg("on Sunday"), i18n.Msg("on Monday"), i18n.Msg("on Tuesday"), i18n.Msg("on Wednesday"),
	i18n.Msg("on Thursday"), i18n.Msg("on Friday"), i18n.Msg("on Saturday"),
}

// dayPeak finds the largest day and the median of the active ones.
func dayPeak(byDay map[string]float64) (day string, top, median float64, active int) {
	vals := make([]float64, 0, len(byDay))
	for d, v := range byDay {
		if v <= 0 {
			continue
		}
		vals = append(vals, v)
		if v > top || (v == top && d < day) {
			day, top = d, v
		}
	}
	if len(vals) == 0 {
		return "", 0, 0, 0
	}
	slices.Sort(vals)
	mid := len(vals) / 2
	median = vals[mid]
	if len(vals)%2 == 0 {
		median = (vals[mid-1] + vals[mid]) / 2
	}
	return day, top, median, len(vals)
}

const (
	busyHoursSpan       = 4
	minBusyHoursSession = 30 // sessions needed before four hours say anything
	minPeakDays         = 5  // active days needed before one can stand out
	peakDayRatio        = 2.0
	maxPeakDayRatio     = 20.0 // past this the typical day says little
	clearChange         = .05  // five points of share
)

// busyHours finds the four hours in a row with the most sessions.
func busyHours(grid punchcardGrid) (start int, share float64, total int64) {
	var hours [24]int64
	for d := range grid {
		for h, n := range grid[d] {
			hours[h] += n
			total += n
		}
	}
	if total == 0 {
		return 0, 0, 0
	}
	var best int64 = -1
	for h := range 24 {
		var sum int64
		for i := range busyHoursSpan {
			sum += hours[(h+i)%24]
		}
		if sum > best {
			start, best = h, sum
		}
	}
	return start, float64(best) / float64(total), total
}

func timeSentence(l *i18n.Locale, grid punchcardGrid) template.HTML {
	start, share, total := busyHours(grid)
	busiest := busiestDay(grid)
	switch {
	case total == 0:
		return l.Rich("No sessions in this window.")
	case total < minBusyHoursSession:
		only := 0
		for d := range grid {
			if slices.Max(grid[d][:]) > 0 {
				only++
			}
		}
		if only == 1 {
			return l.RichN(total, "*{n} session* in this window, *{day}*.|*{n} sessions* in this window, *{day}*. // day: on Monday", "day", l.T(onDay[busiest]))
		}
		return l.RichN(total, "*{n} session* in this window, most *{day}*.|*{n} sessions* in this window, most *{day}*. // day: on Monday", "day", l.T(onDay[busiest]))
	}
	return sentences(
		l.Rich("*{sessions}* start between *{from} and {to}*. // sessions: Most of your sessions", "sessions", shareWords(l, share),
			"from", l.HourOf(start), "to", l.HourOf(start+busyHoursSpan)),
		l.Rich("The busiest weekday is *{day}*.", "day", l.Dates.Days[busiest]),
	)
}

func spendSentence(l *i18n.Locale, total *tally, byDay map[string]float64) template.HTML {
	if total.Tokens == 0 {
		return l.Rich("No tokens were measured in this window.")
	}
	tokens := tokenWords(l, total.Tokens)
	if total.usd() == 0 {
		return l.Rich("*{tokens}*, with no known price.", "tokens", tokens)
	}
	out := l.Rich("About *{spend}* for *{tokens}*.", "spend", l.USDShort(total.usd()), "tokens", tokens)
	day, top, median, active := dayPeak(byDay)
	if active < minPeakDays || top < median*peakDayRatio {
		return out
	}
	if top > median*maxPeakDayRatio {
		return sentences(out, l.Rich("*{day}* cost the most, {spend}.", "day", longDay(l, day), "spend", l.USDShort(top)))
	}
	digits := 0
	if top/median < 9.95 {
		digits = 1
	}
	return sentences(out, l.Rich("*{day}* cost the most, {spend}, {times} times a typical day.",
		"day", longDay(l, day), "spend", l.USDShort(top), "times", l.Decimal(top/median, digits)))
}

// modelUse is what one model did in a window.
type modelUse struct {
	Name     string
	Sessions int64
	Spend    float64
}

// modelSentence names the model that ran most and, when spend is known, the
// one that cost most. Models come busiest first.
func modelSentence(l *i18n.Locale, models []modelUse) template.HTML {
	var sessions int64
	var spend float64
	costliest := modelUse{}
	for _, m := range models {
		sessions += m.Sessions
		spend += m.Spend
		if m.Spend > costliest.Spend {
			costliest = m
		}
	}
	if sessions == 0 {
		return l.Rich("No model ran in this window.")
	}
	first := models[0]
	share := l.Share(float64(first.Sessions), float64(sessions))
	switch {
	case len(models) == 1:
		return l.Rich("*{name}* ran every session.", "name", first.Name)
	case spend == 0:
		second := models[1]
		next := l.Share(float64(second.Sessions), float64(sessions))
		if next == share {
			return l.Rich("*{first}* and *{second}* each ran *{share}* of your sessions.", "first", first.Name, "second", second.Name, "share", share)
		}
		return l.Rich("*{first}* ran *{share}* of your sessions, ahead of *{second}* with {next}.", "first", first.Name, "share", share, "second", second.Name, "next", next)
	case costliest.Name == first.Name:
		return l.Rich("*{name}* ran *{share}* of your sessions and took *{spend}* of the spend.", "name", first.Name, "share", share,
			"spend", l.Share(first.Spend, spend))
	}
	return sentences(
		l.Rich("*{name}* ran *{share}* of your sessions.", "name", first.Name, "share", share),
		l.Rich("*{name}* cost the most, {share} of the spend.", "name", costliest.Name, "share", l.Share(costliest.Spend, spend)),
	)
}

// toolSentence names the busiest agents and the most used tool, of the sessions
// that can be read. Agents come busiest first.
func toolSentence(l *i18n.Locale, facts []*fact, tools []barRow) template.HTML {
	agents, groups := splitFacts(facts, factAgent)
	if len(agents) == 0 {
		return l.Rich("No agent ran in this window.")
	}
	share := func(i int) string { return l.Share(float64(len(groups[agents[i]])), float64(len(facts))) }
	name := func(i int) string { return displayAgent(agents[i]) }
	out := l.Rich("*{name}* ran every session.", "name", name(0))
	switch {
	case len(agents) > 1 && share(0) == share(1):
		out = l.Rich("*{first}* and *{second}* each ran *{share}* of your sessions.", "first", name(0), "second", name(1), "share", share(0))
	case len(agents) > 1:
		out = l.Rich("*{first}* ran *{share}* of your sessions and *{second}* {next}.", "first", name(0), "share", share(0), "second", name(1), "next", share(1))
	}
	switch {
	case unread(facts) == len(facts):
		return sentences(out, l.Rich("Which tools they used is not part of the usage that you see."))
	case len(tools) == 0:
		return out
	}
	most := i18n.Msg("*{name}* was the most used tool, with {n} call.|*{name}* was the most used tool, with {n} calls.")
	if unread(facts) > 0 {
		most = i18n.Msg("In the sessions you can read, *{name}* was the most used tool, with {n} call.|In the sessions you can read, *{name}* was the most used tool, with {n} calls.")
	}
	return sentences(out, l.RichN(tools[0].Count, most, "name", tools[0].Name))
}

// delegationSentence compares the share of tokens that subagents used with
// the window before; before is negative when there is none.
func delegationSentence(l *i18n.Locale, children int64, share, before float64, last string) template.HTML {
	if children == 0 {
		return l.Rich("No session used subagents in this window.")
	}
	if share == 0 {
		return l.RichN(children, "Subagents ran *{n} session*.|Subagents ran *{n} sessions*.")
	}
	args := []any{"share", l.Share(share, 1), "before", l.Share(before, 1), "when", windowBefore(l, last)}
	switch {
	case before < 0 || math.Abs(share-before) < clearChange:
		return l.RichN(children, "Subagents used *{share} of your tokens* in {n} session.|Subagents used *{share} of your tokens* in {n} sessions.", args...)
	case share > before:
		return l.RichN(children, "Subagents used *{share} of your tokens* in {n} session, up from {before} {when}.|Subagents used *{share} of your tokens* in {n} sessions, up from {before} {when}. // when: in the 30 days before", args...)
	}
	return l.RichN(children, "Subagents used *{share} of your tokens* in {n} session, down from {before} {when}.|Subagents used *{share} of your tokens* in {n} sessions, down from {before} {when}. // when: in the 30 days before", args...)
}

// issueSentence is about the sessions that were checked, which are those that can
// be read. hidden are the others of facts.
func issueSentence(l *i18n.Locale, v issuesView, sessions int64, facts []*fact) template.HTML {
	hidden := unread(facts)
	switch {
	case hidden > 0 && hidden == len(facts):
		return l.Rich("You see only usage here, and that does not say if an agent mentioned an error.")
	case v.Flagged == 0 && hidden > 0:
		return l.Rich("No session that you can read mentions an error in this window.")
	case v.Flagged == 0:
		return l.Rich("No session mentions an error in this window.")
	}
	share := i18n.Msg("*{share} of your sessions* mention an error, {n} in all.")
	if hidden > 0 {
		share = i18n.Msg("*{share} of the sessions you can read* mention an error, {n} in all.")
	}
	out := l.Rich(share, "share", l.Share(float64(v.Flagged), float64(sessions)), "n", v.Flagged)
	if v.TopModelRaw == "" {
		return out
	}
	return sentences(out, l.Rich("*{model}* has the most, {n}.", "model", v.TopModel, "n", v.PerModelBars[0].Value))
}
