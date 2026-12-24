package panel

import (
	"fmt"
	"html/template"
	"net/url"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

// The made-up work behind the examples. It goes through the code of the screens,
// so a list or a map here is built as it is there.

var (
	sampleProjects = []string{
		"github.com/fernworks/storefront", "github.com/fernworks/orders-api", "github.com/fernworks/infra",
		"github.com/tidepool/fernlog", "gitlab.com/letterpress/type-tools", "/home/marlow/Documents/recipes",
	}
	sampleAgents  = []string{"claude-code", "codex", "claude-code", "gemini", "cursor", "claude-code", "opencode"}
	sampleModels  = []string{"claude-opus-4-1", "gpt-5", "claude-sonnet-4-5", "gemini-2.5-pro", "gpt-5", "claude-opus-4-1", "gpt-5"}
	samplePrompts = []string{
		"Make the product page usable with a keyboard", "Webhooks to partners fail when their server is slow",
		"Write tests for the coupon rules", "Move the nightly backup to the new bucket",
		"Search results jump when filters load", "Sort the receipts by category",
		"Kerning looks wrong at small sizes", "Upgrade the payment form to the new API",
	}
)

type sampleWork struct {
	l     *i18n.Locale
	now   time.Time
	facts []*fact // newest first
	fam   *families
}

// newSampleWork has two or three sessions a day, going back that many days.
func newSampleWork(l *i18n.Locale, days int) sampleWork {
	now := nowFn()
	w := sampleWork{l: l, now: now, fam: newFamilies()}
	places := map[string]*place{}
	for i := range days * 5 / 2 {
		start := now.Add(-time.Duration(i)*9*time.Hour - time.Duration(i*37%180+20)*time.Minute)
		pick := (i*i + i/3) % 11 % len(sampleProjects)
		end := start.Add(time.Duration(i*53%140+6) * time.Minute)
		if end.After(now) {
			end = now
		}
		cost := float64(i*71%400)/100 + 0.2
		var kinds []string
		if i%9 == 2 {
			kinds = []string{"goal"}
		}
		f := newFact(&prosav1.Session{
			Id: fmt.Sprintf("5e55%04x-0000-4000-8000-000000000000", i), Agent: sampleAgents[i%len(sampleAgents)], Model: sampleModels[i%len(sampleModels)],
			FirstPrompt: samplePrompts[(i*5+pick)%len(samplePrompts)], ProjectRemote: sampleProjects[pick], Kinds: kinds,
			StartedAt: timestamppb.New(start), LastActivityAt: timestamppb.New(end),
			Usage: &prosav1.TokenUsage{TotalTokens: int64(i*7919%900+40) * 1000}, Cost: &prosav1.CostSummary{Usd: &cost, Status: "estimated"},
		}, places)
		if i%4 == 1 {
			f.Subs = subagentSum{Count: int64(i%7 + 1), Tokens: 240_000}
		}
		w.facts = append(w.facts, f)
	}
	_, regions := sumPlaces(w.facts, measureSessions)
	w.fam.add(regionNames(regions))
	w.fam.rankTones(regions)
	return w
}

func (w sampleWork) options() mapOptions {
	here := func(string) string { return "#" }
	return mapOptions{l: w.l, Measure: measureSessions, Families: w.fam, Total: float64(len(w.facts)), PlaceURL: here, RegionURL: here}
}

func (w sampleWork) since() time.Time { return w.now.AddDate(0, 0, -30) }

// lines are sessions of one project, or of all with their names.
func (w sampleWork) lines(n int, dated bool) []sessionLine {
	var out []sessionLine
	for _, f := range w.facts[:n] {
		line := newSessionLine(w.l, f, "#")
		if dated {
			line = line.inPlace(w.l, f.Place.label(w.l), w.fam.land(*f.Place))
		}
		if dated {
			line.Device = "studio"
		}
		out = append(out, line)
	}
	return out
}

func (w sampleWork) day() dayEntry {
	here := func(string) string { return "#" }
	days, _ := buildDays(w.facts, w.since(), w.now, dayOptions{
		l: w.l, Measure: measureSessions, Families: w.fam, PlaceURL: here, CalendarURL: here,
		SessionURL: func(*fact) string { return "#" },
	})
	return days[1]
}

func (w sampleWork) projects() []projectRow {
	places, regions := sumPlaces(w.facts, measureSessions)
	var out []projectRow
	for _, group := range projectGroups(w.facts, places, regions, "", w.options(), url.Values{}) {
		out = append(out, group.Rows...)
	}
	return out
}

func (w sampleWork) trend() regionTrend {
	_, regions := sumPlaces(w.facts, measureSessions)
	return buildRegionTrend(selection{Facts: w.facts, Until: w.now}, regions, w.since(), w.now, w.options())
}

func (w sampleWork) minimap() mapView {
	_, regions := sumPlaces(w.facts, measureSessions)
	return buildMap(regions, w.options())
}

func (w sampleWork) index() []sideItem {
	places, _ := sumPlaces(w.facts, measureSessions)
	items := buildIndex(places, w.options())
	items[0].Current = true
	return items
}

func (w sampleWork) figures(choose bool) []figure {
	sum := sumFacts(w.facts)
	out := []figure{
		{Label: w.l.T("Sessions"), Value: w.l.Int(int64(len(w.facts))), Note: w.l.T("Last 30 days"), Delta: &kpiDelta{Text: "+26%", Dir: "up", Tone: "good"}},
		{Label: w.l.T("Hours"), Value: formatAmount(w.l, measureHours, sum.Busy().Hours()), Note: w.l.T("Last 30 days"), Delta: &kpiDelta{Text: "-8%", Dir: "down", Tone: "muted"}},
		{Label: w.l.T("Tokens"), Value: formatAmount(w.l, measureTokens, sum.amount(measureTokens)), Note: w.l.T("input, output and cache")},
		{Label: w.l.T("Spend"), Value: formatAmount(w.l, measureSpend, sum.usd()), Note: w.l.T("estimated")},
	}
	if choose {
		for i := range out {
			out[i].URL, out[i].Current = "#", i == 0
		}
	}
	return out
}

// bars counts by agent or by model.
func (w sampleWork) bars() []barRow {
	rows, _ := countBy(w.l, w.facts, 8, func(f *fact) string { return f.Agent }, func(key string) barRow {
		return barRow{Name: displayAgent(key), Badge: agentMark(key) + template.HTML(" "+displayAgent(key))}
	})
	return rows
}

// --- small pieces ---------------------------------------------------------------------

// month is the usual window of an example.
func month(build func(sampleWork) any) func(*i18n.Locale) any {
	return func(l *i18n.Locale) any { return build(newSampleWork(l, 30)) }
}

// choices names what stands side by side. The first is on.
func sampleChoices(l *i18n.Locale, labels ...string) []choice {
	out := make([]choice, 0, len(labels))
	for i, label := range labels {
		out = append(out, choice{Value: fmt.Sprint(i), Label: l.T(label), URL: "#", Current: i == 0})
	}
	return out
}
