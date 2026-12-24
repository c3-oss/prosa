package panel

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInitials(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"Marlow Reyes": "MR", "Ana de Sousa Prado": "AP", "marlow": "M", "ines.okafor@example.com": "IO",
		"élodie": "É", "@marlow": "M", "  ": "?", "": "?", "森 愛子": "森愛",
	} {
		require.Equal(t, want, initials(name), name)
	}
}

func TestAnAvatarIsSafeAndAlwaysTheSame(t *testing.T) {
	t.Parallel()
	require.Equal(t, avatar("person", "Marlow Reyes"), avatar("person", "Marlow Reyes"))
	require.Equal(t, nameColor("Marlow Reyes"), nameColor(" marlow reyes "))
	require.NotContains(t, avatar(`"><b>`, `<i>`, `is-"><b>`), "<b>")
	require.NotContains(t, avatar("agent", "<script>"), "<script>")
}

func TestAStackNeverHidesOnlyOne(t *testing.T) {
	t.Parallel()
	all := []face{{Name: "A"}, {Name: "B"}, {Name: "C"}, {Name: "D"}, {Name: "E"}}
	for n, want := range map[int][2]int{0: {0, 0}, 2: {2, 0}, 3: {3, 0}, 4: {4, 0}, 5: {3, 2}} {
		got := newFaces("Members", all[:n], 3)
		require.Equal(t, want, [2]int{len(got.Shown), got.More}, "%d", n)
	}
	require.Equal(t, "Members: A, B", newFaces("Members", all[:2], 3).Names)
}
