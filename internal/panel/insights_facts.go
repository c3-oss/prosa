package panel

import (
	"fmt"
	"sort"
	"strconv"
	"time"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/pkg/session"
)

// The chart builders read report rows. The functions here give them the same
// rows from the session index, by local day and hour.

func reportRow(values ...string) *prosav1.AnalyticsRow { return &prosav1.AnalyticsRow{Values: values} }

func count(n int64) string { return strconv.FormatInt(n, 10) }

// heatmapStart is the Monday 52 weeks before the current week, local time.
func heatmapStart(now time.Time) time.Time {
	return addDays(now, -sinceMonday(now.In(time.Local))-52*7)
}

// dayRows counts sessions per local day and agent. Every day from since to
// until has a row.
func dayRows(facts []*fact, since, until time.Time) []*prosav1.AnalyticsRow {
	type key struct{ day, agent string }
	counts := map[key]int64{}
	agents := map[string][]string{}
	for _, f := range facts {
		k := key{f.Start.In(time.Local).Format(time.DateOnly), f.Agent}
		if counts[k] == 0 {
			agents[k.day] = append(agents[k.day], k.agent)
		}
		counts[k]++
	}
	var out []*prosav1.AnalyticsRow
	y, m, d := since.In(time.Local).Date()
	end := until.In(time.Local).Format(time.DateOnly)
	for i := 0; ; i++ {
		day := time.Date(y, m, d+i, 12, 0, 0, 0, time.Local).Format(time.DateOnly)
		if day > end {
			return out
		}
		if len(agents[day]) == 0 {
			out = append(out, reportRow(day, "", "0"))
			continue
		}
		sort.Strings(agents[day])
		for _, a := range agents[day] {
			out = append(out, reportRow(day, a, count(counts[key{day, a}])))
		}
	}
}

// slotRows counts sessions per local weekday and hour.
func slotRows(facts []*fact) []*prosav1.AnalyticsRow {
	var grid punchcardGrid
	for _, f := range facts {
		at := f.Start.In(time.Local)
		grid[at.Weekday()][at.Hour()]++
	}
	var out []*prosav1.AnalyticsRow
	for d := range grid {
		for h, n := range grid[d] {
			if n > 0 {
				out = append(out, reportRow(strconv.Itoa(d), fmt.Sprintf("%02d", h), count(n)))
			}
		}
	}
	return out
}

// hourRows adds a punch card up by hour.
func hourRows(grid punchcardGrid) []*prosav1.AnalyticsRow {
	out := make([]*prosav1.AnalyticsRow, 24)
	for h := range out {
		var n int64
		for d := range grid {
			n += grid[d][h]
		}
		out[h] = reportRow(fmt.Sprintf("%02d", h), count(n))
	}
	return out
}

// splitFacts splits facts by key, keeping their order, largest group first.
func splitFacts(facts []*fact, key func(*fact) string) (names []string, groups map[string][]*fact) {
	groups = map[string][]*fact{}
	for _, f := range facts {
		k := key(f)
		if k == "" {
			continue
		}
		if groups[k] == nil {
			names = append(names, k)
		}
		groups[k] = append(groups[k], f)
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := len(groups[names[i]]), len(groups[names[j]])
		if a == b {
			return names[i] < names[j]
		}
		return a > b
	})
	return names, groups
}

func factAgent(f *fact) string { return f.Agent }

// noModel is how the server's reports name sessions without a main model.
const noModel = "(none)"

func factModel(f *fact) string { return firstNonEmpty(f.Model, noModel) }

func sumUsage(facts []*fact) (u session.TokenUsage, measured int64) {
	for _, f := range facts {
		if f.S.GetUsage() == nil {
			continue
		}
		measured++
		one := tokenUsageFromProto(f.S.Usage)
		u.TotalTokens += one.TotalTokens
		u.InputTokens += one.InputTokens
		u.OutputTokens += one.OutputTokens
		u.CachedTokens += one.CachedTokens
	}
	return u, measured
}

// usageRowsByAgent has the columns of the usage report.
func usageRowsByAgent(facts []*fact) []*prosav1.AnalyticsRow {
	names, groups := splitFacts(facts, factAgent)
	out := make([]*prosav1.AnalyticsRow, 0, len(names))
	for _, name := range names {
		u, measured := sumUsage(groups[name])
		cost, usd := sumFacts(groups[name]).Cost, ""
		if cost.USD != nil {
			usd = strconv.FormatFloat(*cost.USD, 'f', 4, 64)
		}
		out = append(out, reportRow(
			name, count(int64(len(groups[name]))), count(measured), count(u.TotalTokens), count(u.InputTokens),
			count(u.OutputTokens), count(u.CachedTokens), usd, cost.Status, count(cost.PricedTokens), count(cost.UnpricedTokens),
		))
	}
	return out
}

func spendByDay(facts []*fact) map[string]float64 {
	out := map[string]float64{}
	for _, f := range facts {
		if f.Cost.USD != nil {
			out[f.Start.In(time.Local).Format(time.DateOnly)] += *f.Cost.USD
		}
	}
	return out
}

func subagentFacts(facts []*fact) []*fact {
	var out []*fact
	for _, f := range facts {
		if f.Parent != "" {
			out = append(out, f)
		}
	}
	return out
}

// delegatedShare is the part of the tokens that subagents used.
func delegatedShare(facts []*fact) float64 {
	all := sumFacts(facts).Tokens
	if all == 0 {
		return 0
	}
	return float64(sumFacts(subagentFacts(facts)).Tokens) / float64(all)
}
