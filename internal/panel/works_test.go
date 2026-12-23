package panel

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLargestWorksPrefersWrittenPrompts(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(-5 * time.Hour)
	small, large, silent := testFact("small", "", at.Add(time.Hour), 0, 5), testFact("large", "", at.Add(2*time.Hour), 0, 50), testFact("silent", "", at, 0, 900)
	small.Prompt, large.Prompt, silent.Prompt = "fix the map", "write the calendar", ""
	works, rest := largestWorks([]*fact{large, small, silent}, 3, func(f *fact) string { return f.ID })
	require.Len(t, works, 2)
	require.Equal(t, 1, rest)
	require.Equal(t, []string{"small", "large"}, []string{works[0].URL, works[1].URL}, "in the order they started")
}
