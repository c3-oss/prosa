package panel

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEveryFaceIsDrawn(t *testing.T) {
	t.Parallel()
	valid, seen := regexp.MustCompile(`^[a-z]{1,20}/[0-9]{1,2}$`), map[string]bool{}
	for _, d := range drawings {
		require.Regexp(t, valid, d.id+"/1")
		require.NotContains(t, d.svg, "#", "colors come from the tokens")
		seen[string(faceOf(d.id+"/1", ""))] = true
	}
	require.Len(t, seen, len(drawings))
	require.Contains(t, faceOf("owl/3", "codex"), "--chart-3")
	require.Contains(t, faceOf("owl/3", "codex"), "#mark-codex")
	for _, name := range []string{"grok", "grok-build"} {
		require.Contains(t, faceOf("owl/3", name), "#mark-grok-build")
	}
}

func TestAStrangeFaceIsStillAFace(t *testing.T) {
	t.Parallel()
	for _, face := range []string{"", "/", "dragon/3", "dragon/99", "dragon/0", `"><script>x()</script>/3`, "owl"} {
		got := string(faceOf(face, "codex"))
		require.Equal(t, got, string(faceOf(face, "codex")), "always the same one")
		require.Regexp(t, `--chart-[1-8]\)`, got, face)
		require.NotContains(t, got, "script")
		require.Equal(t, 1, strings.Count(got, "<svg class=\"face-art\""))
	}
	require.NotEqual(t, faceOf("dragon/3", ""), faceOf("yeti/3", ""))
}
