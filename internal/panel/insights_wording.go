package panel

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// textPart is a run of a sentence; Strong runs carry the finding.
type textPart struct {
	Text   string
	Strong bool
}

// sentence splits "plain *strong* plain" into parts. Data goes through args,
// so an asterisk in a name never changes the emphasis.
func sentence(format string, args ...any) []textPart {
	var out []textPart
	i := 0
	for n, chunk := range strings.Split(format, "*") {
		verbs := strings.Count(strings.ReplaceAll(chunk, "%%", ""), "%")
		if chunk != "" {
			out = append(out, textPart{Text: fmt.Sprintf(chunk, args[i:i+verbs]...), Strong: n%2 == 1})
		}
		i += verbs
	}
	return out
}

// shareWords turns a share into everyday words, for the start of a sentence.
func shareWords(share float64) string {
	switch {
	case share >= .995:
		return "All"
	case share >= .85:
		return "Nearly all"
	case share >= .7:
		return "Most"
	case share > .52:
		return "More than half"
	case share >= .48:
		return "About half"
	case share >= .42:
		return "Nearly half"
	case share >= .31 && share < .36:
		return "About a third"
	case share >= .23 && share < .28:
		return "About a quarter"
	}
	return formatShare(share, 1)
}

// timesWords writes a ratio as "2.5 times" or "12 times".
func timesWords(ratio float64) string {
	if ratio < 9.95 {
		return strings.TrimSuffix(fmt.Sprintf("%.1f", ratio), ".0") + " times"
	}
	return fmt.Sprintf("%.0f times", ratio)
}

// tokenWords spells large token counts out for sentences: "65.8 billion".
func tokenWords(n int64) string {
	for _, u := range []struct {
		div  float64
		name string
	}{{1e9, "billion"}, {1e6, "million"}} {
		if float64(n) >= u.div {
			return formatCompactDecimal(math.Round(float64(n)/u.div*10)/10) + " " + u.name
		}
	}
	return formatPanelInt(n)
}

// windowBefore names the window a comparison is made with.
func windowBefore(last string) string {
	switch last {
	case "12h":
		return "the 12 hours before"
	case "365d":
		return "the year before"
	}
	return "the " + strings.TrimSuffix(last, "d") + " days before"
}

// longDay formats a YYYY-MM-DD day as "24 November".
func longDay(day string) string {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return day
	}
	if t.Year() != nowFn().Year() {
		return t.Format("2 January 2006")
	}
	return t.Format("2 January")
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

func timeSentence(grid punchcardGrid) []textPart {
	start, share, total := busyHours(grid)
	day := buildScheduleKPIs(grid).BusiestDay
	switch {
	case total == 0:
		return sentence("No sessions in this window.")
	case total < minBusyHoursSession:
		only := 0
		for d := range grid {
			if slices.Max(grid[d][:]) > 0 {
				only++
			}
		}
		if only == 1 {
			return sentence("*%s* in this window, on *%s*.", pluralize(total, "session", "sessions"), day)
		}
		return sentence("*%s* in this window, most on *%s*.", pluralize(total, "session", "sessions"), day)
	}
	return sentence("*%s* of your sessions start between *%02dh and %02dh*. *%s* is the busiest weekday.",
		shareWords(share), start, (start+busyHoursSpan)%24, day)
}

func spendSentence(total *tally, byDay map[string]float64) []textPart {
	if total.Tokens == 0 {
		return sentence("No tokens were measured in this window.")
	}
	if total.usd() == 0 {
		return sentence("*%s tokens*, with no known price.", tokenWords(total.Tokens))
	}
	out := sentence("About *%s* for *%s tokens*.", formatUSDShort(total.usd()), tokenWords(total.Tokens))
	day, top, median, active := dayPeak(byDay)
	if active < minPeakDays || top < median*peakDayRatio {
		return out
	}
	if top > median*maxPeakDayRatio {
		return append(out, sentence(" *%s* cost the most, %s.", longDay(day), formatUSDShort(top))...)
	}
	return append(out, sentence(" *%s* cost the most, %s, %s a typical day.",
		longDay(day), formatUSDShort(top), timesWords(top/median))...)
}

// modelUse is what one model did in a window.
type modelUse struct {
	Name     string
	Sessions int64
	Spend    float64
}

// modelSentence names the model that ran most and, when spend is known, the
// one that cost most. Models come busiest first.
func modelSentence(models []modelUse) []textPart {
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
		return sentence("No model ran in this window.")
	}
	first := models[0]
	share := formatShare(float64(first.Sessions), float64(sessions))
	switch {
	case len(models) == 1:
		return sentence("*%s* ran every session.", first.Name)
	case spend == 0:
		next := formatShare(float64(models[1].Sessions), float64(sessions))
		if next == share {
			return sentence("*%s* and *%s* each ran *%s* of your sessions.", first.Name, models[1].Name, share)
		}
		return sentence("*%s* ran *%s* of your sessions, ahead of *%s* with %s.", first.Name, share, models[1].Name, next)
	case costliest.Name == first.Name:
		return sentence("*%s* ran *%s* of your sessions and took *%s* of the spend.", first.Name, share,
			formatShare(first.Spend, spend))
	}
	return sentence("*%s* ran *%s* of your sessions. *%s* cost the most, %s of the spend.", first.Name, share,
		costliest.Name, formatShare(costliest.Spend, spend))
}

// toolSentence names the busiest agents and the most used tool, of the sessions
// that can be read. Agents come busiest first.
func toolSentence(facts []*fact, tools []barRow) []textPart {
	agents, groups := splitFacts(facts, factAgent)
	if len(agents) == 0 {
		return sentence("No agent ran in this window.")
	}
	share := func(i int) string { return formatShare(float64(len(groups[agents[i]])), float64(len(facts))) }
	name := func(i int) string { return displayAgent(agents[i]) }
	out := sentence("*%s* ran every session.", name(0))
	switch {
	case len(agents) > 1 && share(0) == share(1):
		out = sentence("*%s* and *%s* each ran *%s* of your sessions.", name(0), name(1), share(0))
	case len(agents) > 1:
		out = sentence("*%s* ran *%s* of your sessions and *%s* %s.", name(0), share(0), name(1), share(1))
	}
	switch {
	case unread(facts) == len(facts):
		return append(out, sentence(" Which tools they used is not part of the figures.")...)
	case len(tools) == 0:
		return out
	}
	return append(out, sentence(" *%s* was the most used tool, with %s calls%s.", tools[0].Name, tools[0].Value, ofRead(facts))...)
}

// delegationSentence compares the share of tokens that subagents used with
// the window before; before is negative when there is none.
func delegationSentence(children int64, share, before float64, last string) []textPart {
	if children == 0 {
		return sentence("No session used subagents in this window.")
	}
	ran := pluralize(children, "session", "sessions")
	if share == 0 {
		return sentence("Subagents ran *%s*.", ran)
	}
	out := sentence("Subagents used *%s of your tokens* in %s", formatShare(share, 1), ran)
	switch {
	case before < 0 || math.Abs(share-before) < clearChange:
		return append(out, textPart{Text: "."})
	case share > before:
		return append(out, sentence(", up from %s in %s.", formatShare(before, 1), windowBefore(last))...)
	}
	return append(out, sentence(", down from %s in %s.", formatShare(before, 1), windowBefore(last))...)
}

// issueSentence is about the sessions that were checked, which are those that can
// be read. hidden are the others of facts.
func issueSentence(v issuesView, sessions int64, facts []*fact) []textPart {
	hidden := unread(facts)
	whose := "your sessions"
	if hidden > 0 {
		whose = "the sessions you can read"
	}
	switch {
	case hidden == len(facts):
		return sentence("You see only figures here, and those do not say if an agent mentioned an error.")
	case v.Flagged == 0 && hidden > 0:
		return sentence("No session that you can read mentions an error in this window.")
	case v.Flagged == 0:
		return sentence("No session mentions an error in this window.")
	}
	out := sentence("*%s of "+whose+"* mention an error, %s in all.",
		formatShare(float64(v.Flagged), float64(sessions)), formatPanelInt(v.Flagged))
	if v.TopModelRaw == "" {
		return out
	}
	return append(out, sentence(" *%s* has the most, %s.", v.TopModel, v.PerModelBars[0].Value)...)
}
