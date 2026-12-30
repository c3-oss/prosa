package diskchoice

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSelection(t *testing.T) {
	parts := []string{"copy", "agent"}
	numbers := []int32{3, 1}
	got := Selection(parts, numbers)
	// The panel and server can be upgraded separately.
	require.Equal(t, "d4dc7ff6a8b8d43865141a7cd1fae8d99ace7b45326a1338489a52d85d108dfa", got)
	require.Equal(t, got, Selection([]string{"agent", "copy"}, []int32{1, 3}))
	require.NotEqual(t, got, Selection([]string{"agent", "extra"}, numbers))
	require.NotEqual(t, got, Selection(parts, []int32{1, 2}))
	require.Equal(t, []string{"copy", "agent"}, parts)
	require.Equal(t, []int32{3, 1}, numbers)
}
