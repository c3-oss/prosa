package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/require"
)

func TestProjectColorsStayWithTheProject(t *testing.T) {
	t.Parallel()

	few := projectColors([]Share{{"prosa", 9}, {"atlas", 1}})
	turned := projectColors([]Share{{"atlas", 9}, {"prosa", 1}})
	require.Equal(t, few["prosa"].GetForeground(), turned["prosa"].GetForeground(), "a rank gives no color")

	var many []Share
	for i := range 9 {
		many = append(many, Share{string(rune('a' + i)), 20 - i})
	}
	colors := projectColors(append(many, Share{unscopedProjectLabel, 100}))
	require.Len(t, colors, len(projectHues))
	seen := map[lipgloss.TerminalColor]bool{}
	for label, style := range colors {
		require.Less(t, label, "g", "the largest projects take the hues")
		seen[style.GetForeground()] = true
	}
	require.Len(t, seen, len(projectHues), "no hue twice")
}

func TestShareBarFillsItsWidth(t *testing.T) {
	t.Parallel()

	for _, shares := range [][]Share{
		{{"a", 1}},
		{{"a", 1000}, {"b", 1}, {"c", 1}},
		{{"a", 3}, {"b", 3}, {"c", 3}, {"d", 3}, {"e", 3}, {"f", 3}, {"g", 1}, {"h", 1}, {"i", 1}},
	} {
		colors := projectColors(shares)
		for _, width := range []int{20, 79, 120} {
			bar := shareBar(shares, colors, width)
			require.Equal(t, width, lipgloss.Width(bar))
			require.Len(t, strings.Fields(bar), len(foldShares(shares, colors)), "every segment shows")
		}
	}
	require.Empty(t, shareBar(nil, nil, 80))
	tight := []Share{{"a", 1}, {"b", 1}, {"c", 1}}
	require.Empty(t, shareBar(tight, projectColors(tight), 4))
}

func TestShareLegendNamesTheRest(t *testing.T) {
	t.Parallel()

	var shares []Share
	for i := range 9 {
		shares = append(shares, Share{strings.Repeat(string(rune('a'+i)), 12), 20 - i})
	}
	lines := shareLegend(shares, projectColors(shares), 40)
	require.Greater(t, len(lines), 1)
	for _, line := range lines {
		require.LessOrEqual(t, lipgloss.Width(line), 40)
	}
	require.Contains(t, lines[len(lines)-1], "3 other projects 39")
}
