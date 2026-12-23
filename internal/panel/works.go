package panel

import (
	"slices"
	"sort"
)

// standing leaves out the sessions that another one of the list stands for.
func standing(facts []*fact) []*fact {
	covered := map[string]bool{}
	for _, f := range facts {
		for _, id := range f.Subs.IDs {
			covered[id] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(facts), func(f *fact) bool { return covered[f.ID] })
}

// largestWorks picks the sessions with the most tokens, preferring prompts a
// person wrote and skipping subagents and repeats, in the order they started.
// rest is how many more there are.
func largestWorks(facts []*fact, limit int, sessionURL func(*fact) string) (out []sessionLine, rest int) {
	sorted := standing(facts)
	rank := func(f *fact) int {
		_, plain := promptTitle(f.Prompt)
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
		title, plain := promptTitle(f.Prompt)
		if !plain && len(out) > 0 && out[0].Plain {
			continue
		}
		key := title[:min(len(title), 40)]
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, newSessionLine(f, sessionURL(f)))
		if len(out) == limit {
			break
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	return out, len(sorted) - len(out)
}
