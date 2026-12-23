package panel

import (
	"net/url"
	"strings"
	"time"

	"github.com/c3-oss/prosa/internal/i18n"
)

func sumFacts(facts []*fact) *tally { return selection{Facts: facts}.sum() }

func windowPhrase(l *i18n.Locale, last string) string {
	switch last {
	case "365d":
		return l.T("In the last year")
	case "all":
		return l.T("Since the first session")
	}
	n, hours := windowLength(last)
	if hours {
		return l.N(n, "In the last hour|In the last {n} hours")
	}
	return l.N(n, "In the last day|In the last {n} days")
}

// windowLength counts a window in the unit it was asked in: hours, or days.
func windowLength(last string) (n int, hours bool) {
	length, _ := parseWindow(last)
	if strings.HasSuffix(last, "h") {
		return int(length / time.Hour), true
	}
	return int(length / (24 * time.Hour)), false
}

// homeHeadline answers "what did I work on" in one sentence, by the
// chosen measure.
func homeHeadline(l *i18n.Locale, when, measure string, places []*placeSum, total *tally) string {
	if len(places) == 0 {
		return l.T("No work recorded in this window")
	}
	real := projectsOnly(places)
	if len(real) == 0 {
		return l.T("{when} you worked outside of any project // when: Yesterday, or: In the last 7 days", "when", when)
	}
	names := make([]string, 0, 3)
	for _, ps := range real[:min(3, len(real))] {
		names = append(names, ps.Name)
	}
	switch {
	case len(real) == 1:
	case measure != measureHours && real[0].amount(measure) > 0.4*total.amount(measure):
		msg := map[string]string{
			measureSessions: i18n.Msg("{when}, {share} of your sessions were in {first}, then {rest}"),
			measureTokens:   i18n.Msg("{when}, {share} of your tokens were in {first}, then {rest}"),
			measureSpend:    i18n.Msg("{when}, {share} of your spend was in {first}, then {rest}"),
		}[measure]
		return l.T(msg, "when", when, "share", l.Share(real[0].amount(measure), total.amount(measure)), "first", names[0], "rest", l.List(names[1:]))
	case len(real) > 2:
		return l.T("{when} you worked mostly on {projects} // when: Yesterday, or: In the last 7 days", "when", when, "projects", l.List(names))
	}
	return l.T("{when} you worked on {projects} // when: Yesterday, or: In the last 7 days", "when", when, "projects", l.List(names))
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
func buildMeasures(l *i18n.Locale, path string, q url.Values, wf *pageFacts, here, prev selection, total *tally, current string) []figure {
	now, before := here.sum(), prev.sum()
	delta := func(m string) *kpiDelta {
		if !wf.Compare {
			return nil
		}
		return measureDelta(l, m, now.amount(m), before.amount(m))
	}
	link := func(m string) string {
		if m == measureSessions {
			m = ""
		}
		return withQuery(path, q, "by", m)
	}
	hours := l.T("with a session running")
	if wf.Compare {
		hours = l.T("of {hours}, with a session running", "hours", l.Hours(wf.Until.Sub(wf.Since).Hours()))
	}
	spendValue, spend := spendFigure(l, now)
	of := func(m, note string) string {
		if now.Sessions == total.Sessions {
			return note
		}
		return l.T("{share} of all, {note}", "share", l.Share(now.amount(m), total.amount(m)), "note", note)
	}
	return []figure{
		{
			Label: l.T("Sessions"), Value: l.Int(now.Sessions), URL: link(measureSessions), Current: current == measureSessions,
			Note: of(measureSessions, sessionsNote(l, here.Facts)), Delta: delta(measureSessions),
		},
		{
			Label: l.T("Hours"), Value: l.Hours(now.Busy().Hours()), Title: l.T("Sessions left open for 12 hours or more do not count"), URL: link(measureHours), Current: current == measureHours,
			Note: hours, Delta: delta(measureHours),
		},
		{
			Label: l.T("Tokens"), Value: l.Compact(now.Tokens), Title: l.Int(now.Tokens), URL: link(measureTokens), Current: current == measureTokens,
			Note: of(measureTokens, l.T("input, output and cache")), Delta: delta(measureTokens),
		},
		{
			Label: l.T("Spend"), Value: spendValue, Title: costSummaryLabel(l, now.Cost), URL: link(measureSpend), Current: current == measureSpend,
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

func sessionsNote(l *i18n.Locale, facts []*fact) string {
	sub := subagentCount(facts)
	if len(facts) == 0 {
		return l.T("none in this window // sessions")
	}
	if sub == 0 {
		return l.T("all started by you // sessions")
	}
	subagents := l.N(sub, "{n} subagent|{n} subagents")
	if sub == len(facts) {
		return subagents
	}
	return l.N(len(facts)-sub, "{n} started by you, {subagents}|{n} started by you, {subagents} // sessions", "subagents", subagents)
}
