package panel

import (
	"slices"
	"sort"
	"time"
)

type workLine struct {
	Title, Full, URL string
	Clock            string
	Agent            string
	Length           string
	Plain            bool
	at               time.Time
}

// largestWorks picks the sessions with the most tokens, preferring prompts a
// person wrote and skipping subagents and repeats, in the order they started.
func largestWorks(facts []*fact, limit int, sessionURL func(*fact) string) []workLine {
	sorted := slices.Clone(facts)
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
		return a.Tokens > b.Tokens
	})
	var out []workLine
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
		out = append(out, workLine{
			Title: title, Full: f.Prompt, URL: sessionURL(f), Agent: displayAgent(f.Agent), Plain: plain,
			Clock: f.Start.In(time.Local).Format("15:04"), Length: formatOpen(f.End.Sub(f.Start)), at: f.Start,
		})
		if len(out) == limit {
			break
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	return out
}
