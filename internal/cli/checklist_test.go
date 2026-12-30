package cli

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWrapWords(t *testing.T) {
	require.Equal(t, []string{"one two", "three"}, wrapWords("one two three", 8))
	require.Equal(t, []string{"see", "/a/long/path/to/copy", "now"}, wrapWords("see /a/long/path/to/copy now", 8))
	require.Equal(t, []string{"one", "", "two"}, wrapWords("one\n\ntwo", 8))
	require.Equal(t, []string{""}, wrapWords("", 8))
}

func TestStepLineKeepsItsColumns(t *testing.T) {
	require.Equal(t, "✓ auth        approved", stepLine(markDone, "auth", "approved").String())
	require.Equal(t, "· not installed", stepLine(markNote, "not installed", "").String())
	require.Equal(t, "✓ agents      codex\n              not found: cursor", stepLine(markDone, "agents", "codex\nnot found: cursor").String())
}
