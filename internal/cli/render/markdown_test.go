package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/require"
)

func TestMarkdownWideTableStacksFields(t *testing.T) {
	const header = "|field1|field2|field3|field4|field5|field6|field7|field8|\n" +
		"|---|---|---|---|---|---|---|---|"
	lines := markdownLines(header+"\n|a|b|c|d|e|f|g|h|\n|1|2|3|4|5|6|7|"+strings.Repeat("界", 30)+"|", 40)
	for _, line := range lines {
		require.LessOrEqual(t, lipgloss.Width(line), 40, line)
	}
	out := strings.Join(lines, "\n")
	require.Contains(t, out, "field1: a\nfield2: b")
	require.Contains(t, out, "field8: h\n\nfield1: 1")
	require.Equal(t, 30, strings.Count(out, "界"))
	require.Equal(t, strings.Fields("field1 field2 field3 field4 field5 field6 field7 field8"), markdownLines(header, 40))
}
