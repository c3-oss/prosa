package panel

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSessionsNarrowToAPlace(t *testing.T) {
	p := newAtlasPanel(t, nil)
	body := getPage(t, p, "/sessions?place=acme%2Frocket")
	require.Contains(t, body, "prompt one")
	require.Contains(t, body, "prompt two")
	require.NotContains(t, body, `hx-get="/sessions/three"`)
	require.NotContains(t, body, `hx-get="/sessions/one-child"`)
	require.Contains(t, body, `name="place" value="acme/rocket"`)
}

func TestTrimSharedKeepsWhatDiffers(t *testing.T) {
	t.Parallel()
	branches := []branch{
		{Title: "You are a subagent of another session. Front one, check login"},
		{Title: "You are a subagent of another session. Front two, check tokens"},
		{Title: "Rewrite the plan"},
	}
	trimShared(branches)
	require.Equal(t, "…one, check login", branches[0].Title)
	require.Equal(t, "…two, check tokens", branches[1].Title)
	require.Equal(t, "Rewrite the plan", branches[2].Title)

	same := []branch{{Title: "do the very same thing"}, {Title: "do the very same thing"}}
	trimShared(same)
	require.Equal(t, "do the very same thing", same[0].Title)
}
