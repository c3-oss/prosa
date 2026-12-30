package panel

import (
	"cmp"
	"slices"
	"sort"

	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/pricing"
)

// lineage is the parent of every subagent. Sessions that lead to each other
// have none.
type lineage map[string]string

func lineageOf(facts []*fact) lineage {
	up := lineage{}
	for _, f := range facts {
		if parent := f.namedParent(); parent != "" {
			up[f.ID] = parent
		}
	}
	walk := make(map[string]int, len(up))
	for i, f := range facts {
		id := f.ID
		for up[id] != "" && walk[id] == 0 {
			walk[id], id = i+1, up[id]
		}
		if walk[id] != i+1 {
			continue
		}
		for up[id] != "" { // around the loop
			next := up[id]
			delete(up, id)
			id = next
		}
	}
	return up
}

// within gives the place of the nearest session above each of facts that is
// among them too, or -1.
func (up lineage) within(facts []*fact) []int {
	at := make(map[string]int, len(facts))
	for i, f := range facts {
		at[f.ID] = i
	}
	out := make([]int, len(facts))
	var passed []string
	for i, f := range facts {
		out[i], passed = -1, passed[:0]
		for id := up[f.ID]; id != ""; id = up[id] {
			if j, ok := at[id]; ok {
				out[i] = j
				break
			}
			passed = append(passed, id)
		}
		for _, id := range passed {
			at[id] = out[i]
		}
	}
	return out
}

// foldSubagents adds each of facts to the nearest session above it, from the
// last subagent up. Pages share facts, so the changed ones are copies.
func foldSubagents(facts []*fact, up lineage) []*fact {
	out, above := slices.Clone(facts), up.within(facts)
	open := make([]int, len(facts)) // subagents still to add
	for _, j := range above {
		if j >= 0 {
			open[j]++
		}
	}
	var ready []int
	for i, n := range open {
		if n == 0 {
			ready = append(ready, i)
		}
	}
	for len(ready) > 0 {
		i := ready[len(ready)-1]
		ready = ready[:len(ready)-1]
		j := above[i]
		if j < 0 {
			continue
		}
		if out[j] == facts[j] {
			one := *facts[j]
			out[j] = &one
		}
		out[j].Subs.add(out[i])
		if open[j]--; open[j] == 0 {
			ready = append(ready, j)
		}
	}
	return out
}

func (s *subagentSum) add(f *fact) {
	tokens, cost := f.whole()
	if s.Count > 0 {
		cost = pricing.CombineCosts(s.Cost, cost)
	}
	s.Count, s.Tokens, s.Cost = s.Count+1+f.Subs.Count, s.Tokens+tokens, cost
}

// standing leaves out the sessions that another one of the list stands for.
func standing(facts []*fact, up lineage) []*fact {
	var out []*fact
	for i, j := range up.within(facts) {
		if j < 0 {
			out = append(out, facts[i])
		}
	}
	return out
}

// ranks numbers sessions from the top down, so that those below one come right
// after it. Lists cut from the same sessions share them.
type ranks map[string]struct{ own, last int }

func (up lineage) rank(facts []*fact) ranks {
	above, below := up.within(facts), make([][]int, len(facts))
	var next, order []int
	for i, j := range above {
		if j < 0 {
			next = append(next, i)
		} else {
			below[j] = append(below[j], i)
		}
	}
	for len(next) > 0 {
		i := next[len(next)-1]
		next = append(next[:len(next)-1], below[i]...)
		order = append(order, i)
	}
	last := make([]int, len(facts))
	out := make(ranks, len(facts))
	for own, i := range slices.Backward(order) {
		last[i] = max(last[i], own)
		if j := above[i]; j >= 0 {
			last[j] = max(last[j], last[i])
		}
		out[facts[i].ID] = struct{ own, last int }{own, last[i]}
	}
	return out
}

// standing is standing for a list cut from those that were ranked.
func (r ranks) standing(facts []*fact) []*fact {
	sorted := slices.SortedFunc(slices.Values(facts), func(a, b *fact) int { return cmp.Compare(r[a.ID].own, r[b.ID].own) })
	reach, below := -1, map[*fact]bool{}
	for _, f := range sorted {
		if at := r[f.ID]; at.own <= reach {
			below[f] = true
		} else {
			reach = at.last
		}
	}
	return slices.DeleteFunc(slices.Clone(facts), func(f *fact) bool { return below[f] })
}

// largestWorks picks the sessions with the most tokens, preferring prompts a
// person wrote and skipping repeats, in the order they started.
// rest is how many more there are.
func largestWorks(facts []*fact, limit int, l *i18n.Locale, sessionURL func(*fact) string) (out []sessionLine, rest int) {
	sorted := slices.Clone(facts)
	rank := func(f *fact) int {
		_, plain := promptTitle(l, f.Prompt)
		switch {
		case plain && f.Parent == "":
			return 0
		case f.Parent == "":
			return 1
		case plain:
			return 2
		}
		return 3
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra < rb
		}
		x, _ := a.whole()
		y, _ := b.whole()
		return x > y
	})
	seen := map[string]bool{}
	for _, f := range sorted {
		if f.S.GetFiguresOnly() {
			continue
		}
		title, plain := promptTitle(l, f.Prompt)
		if !plain && len(out) > 0 && out[0].Plain {
			continue
		}
		key := title[:min(len(title), 40)]
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, newSessionLine(l, f, sessionURL(f)))
		if len(out) == limit {
			break
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	return out, len(sorted) - len(out)
}
