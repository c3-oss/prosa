package panel

import (
	"fmt"
	"net/url"
	"strings"
)

func sumFacts(facts []*fact) *tally { return selection{Facts: facts}.sum() }

func windowPhrase(last string) string {
	switch last {
	case "12h":
		return "In the last 12 hours"
	case "7d":
		return "In the last 7 days"
	case "365d":
		return "In the last year"
	case "all":
		return "Since the first session"
	}
	return "In the last " + strings.TrimSuffix(last, "d") + " days"
}

// homeHeadline answers "what did I work on" in one sentence, by the
// chosen measure.
func homeHeadline(lead, measure string, places []*placeSum, total *tally) string {
	noun, verb := measure, "were"
	if measure == measureSpend {
		verb = "was"
	}
	if len(places) == 0 {
		return "No work recorded in this window"
	}
	real := projectsOnly(places)
	if len(real) == 0 {
		return lead + " you worked outside of any project"
	}
	first := real[0].Name
	switch {
	case len(real) == 1:
		return lead + " you worked on " + first
	case measure != measureHours && real[0].amount(measure) > 0.4*total.amount(measure):
		out := fmt.Sprintf("%s, %s of your %s %s in %s, then %s", lead,
			formatShare(real[0].amount(measure), total.amount(measure)), noun, verb, first, real[1].Name)
		if len(real) > 2 {
			out += " and " + real[2].Name
		}
		return out
	case len(real) == 2:
		return lead + " you worked on " + first + " and " + real[1].Name
	}
	return fmt.Sprintf("%s you worked mostly on %s, %s and %s", lead, first, real[1].Name, real[2].Name)
}

// projectsOnly leaves out the sessions that belong to no project.
func projectsOnly(places []*placeSum) []*placeSum {
	out := make([]*placeSum, 0, len(places))
	for _, ps := range places {
		if ps.Region != regionUnscoped {
			out = append(out, ps)
		}
	}
	return out
}

// buildMeasures sums the facts on the map. Figures of a zoomed region also
// say what part of the total they are.
func buildMeasures(path string, q url.Values, wf *pageFacts, here, prev selection, total *tally, current string) []figure {
	now, before := here.sum(), prev.sum()
	delta := func(m string) *kpiDelta {
		if !wf.Compare {
			return nil
		}
		return measureDelta(m, now.amount(m), before.amount(m))
	}
	link := func(m string) string {
		if m == measureSessions {
			m = ""
		}
		return withQuery(path, q, "by", m)
	}
	hours := "with a session running"
	if wf.Compare {
		hours = fmt.Sprintf("of %s, with a session running", formatHours(wf.Until.Sub(wf.Since).Hours()))
	}
	spendValue, spend := spendFigure(now)
	of := func(m, note string) string {
		if now.Sessions == total.Sessions {
			return note
		}
		return formatShare(now.amount(m), total.amount(m)) + " of all, " + note
	}
	return []figure{
		{
			Label: "Sessions", Value: formatPanelInt(now.Sessions), URL: link(measureSessions), Current: current == measureSessions,
			Note: of(measureSessions, sessionsNote(here.Facts)), Delta: delta(measureSessions),
		},
		{
			Label: "Hours", Value: formatHours(now.Busy().Hours()), Title: "Sessions left open for 12 hours or more do not count", URL: link(measureHours), Current: current == measureHours,
			Note: hours, Delta: delta(measureHours),
		},
		{
			Label: "Tokens", Value: formatTokensCompact(now.Tokens), Title: formatPanelInt(now.Tokens), URL: link(measureTokens), Current: current == measureTokens,
			Note: of(measureTokens, "input, output and cache"), Delta: delta(measureTokens),
		},
		{
			Label: "Spend", Value: spendValue, Title: costSummaryLabel(now.Cost), URL: link(measureSpend), Current: current == measureSpend,
			Note: of(measureSpend, spend), Delta: delta(measureSpend),
		},
	}
}

func subagentCount(facts []*fact) int {
	n := 0
	for _, f := range facts {
		if f.Parent != "" {
			n++
		}
	}
	return n
}

func sessionsNote(facts []*fact) string {
	sub := subagentCount(facts)
	if sub == 0 {
		return "all started by you"
	}
	if sub == len(facts) {
		return pluralizeInt(sub, "subagent", "subagents")
	}
	return formatPanelInt(int64(len(facts)-sub)) + " started by you, " + pluralizeInt(sub, "subagent", "subagents")
}
