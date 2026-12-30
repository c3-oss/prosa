package render

import (
	"cmp"
	"hash/fnv"
	"slices"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// Share is how many sessions of a view belong to one project.
type Share struct {
	Label string
	Count int
}

// ProjectColors gives each project of a view its color. The view's largest projects
// take the hues; the others share the muted tone.
type ProjectColors map[string]lipgloss.Style

func (c ProjectColors) style(label string) lipgloss.Style {
	if st, ok := c[label]; ok {
		return st
	}
	return StyleMuted
}

// projectColors picks a hue by the name of the project, so that a project tends to keep
// its color between views.
func projectColors(shares []Share) ProjectColors {
	names := make([]string, 0, len(projectHues))
	for _, s := range sortedShares(shares) {
		if s.Label != unscopedProjectLabel && len(names) < len(projectHues) {
			names = append(names, s.Label)
		}
	}
	slices.Sort(names)
	out, taken := ProjectColors{}, make([]bool, len(projectHues))
	for _, name := range names {
		h := fnv.New32a()
		_, _ = h.Write([]byte(name))
		slot := int(h.Sum32() % uint32(len(projectHues)))
		for taken[slot] {
			slot = (slot + 1) % len(projectHues)
		}
		taken[slot] = true
		out[name] = lipgloss.NewStyle().Foreground(projectHues[slot])
	}
	return out
}

// mergeShares sums the shares that have the same label.
func mergeShares(shares []Share) []Share {
	at, out := map[string]int{}, []Share{}
	for _, s := range shares {
		i, ok := at[s.Label]
		if !ok {
			i = len(out)
			at[s.Label] = i
			out = append(out, Share{Label: s.Label})
		}
		out[i].Count += s.Count
	}
	return out
}

func sortedShares(shares []Share) []Share {
	out := slices.Clone(shares)
	slices.SortStableFunc(out, func(a, b Share) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Label, b.Label))
	})
	return out
}

// foldShares orders the shares by size and joins the projects without a color of their
// own into one at the end.
func foldShares(shares []Share, colors ProjectColors) []Share {
	var out, rest []Share
	for _, s := range sortedShares(shares) {
		if _, ok := colors[s.Label]; ok {
			out = append(out, s)
		} else {
			rest = append(rest, s)
		}
	}
	if len(rest) < 2 {
		return append(out, rest...)
	}
	other := Share{Label: plural(len(rest), "other project")}
	for _, s := range rest {
		other.Count += s.Count
	}
	return append(out, other)
}

// shareBar draws one segment per project, as long as its part of the sessions, with a
// gap between neighbors.
func shareBar(shares []Share, colors ProjectColors, width int) string {
	shares = foldShares(shares, colors)
	cells := width - (len(shares) - 1)
	if len(shares) == 0 || cells < len(shares) {
		return ""
	}
	total := 0
	for _, s := range shares {
		total += s.Count
	}
	parts := make([]string, len(shares))
	seen, drawn := 0, 0
	for i, s := range shares {
		seen += s.Count
		// Every segment gets a cell, also the ones still to come.
		end := min(max(seen*cells/max(total, 1), drawn+1), cells-(len(shares)-1-i))
		parts[i] = colors.style(s.Label).Render(strings.Repeat("━", end-drawn))
		drawn = end
	}
	return strings.Join(parts, " ")
}

// shareLegend names the segments of a bar, wrapped to width.
func shareLegend(shares []Share, colors ProjectColors, width int) []string {
	folded := foldShares(shares, colors)
	parts := make([]string, len(folded))
	for i, s := range folded {
		n := formatInt(int64(s.Count))
		label := truncateWidth(s.Label, max(width-len(n)-3, 8))
		parts[i] = colors.style(s.Label).Render("■") + " " + label + " " + StyleMuted.Render(n)
	}
	return legendLines(parts, width)
}

// legendLines sets the parts of a legend side by side, on as many lines as they need.
func legendLines(parts []string, width int) []string {
	const gap = "   "
	var lines []string
	line, used := "", 0
	for _, part := range parts {
		w := lipgloss.Width(part)
		if used > 0 && used+len(gap)+w > width {
			lines = append(lines, line)
			line, used = "", 0
		}
		if used > 0 {
			line += gap
			used += len(gap)
		}
		line += part
		used += w
	}
	return append(lines, line)
}
