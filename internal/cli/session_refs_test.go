package cli

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/store"
)

func TestGitReferencesInTimelineAndSearch(t *testing.T) {
	goldenStore(t)
	ctx := t.Context()
	path, err := paths.StorePath()
	require.NoError(t, err)
	s, err := store.Open(ctx, path)
	require.NoError(t, err)
	sess, err := s.GetSession(ctx, "s1")
	require.NoError(t, err)
	sess.Branches = []string{"fix/login"}
	sess.PullRequests = []string{"c3-oss/prosa#42"}
	require.NoError(t, s.UpsertSession(ctx, sess, nil))
	require.NoError(t, s.Close())
	wire := remoteSessionToLocal(sessionToProto(sess))
	require.Equal(t, sess.Branches, wire.Branches)
	require.Equal(t, sess.PullRequests, wire.PullRequests)
	text, _, err := executeProfilesCommandForTest(t, "show", "s1", "--text")
	require.NoError(t, err)
	require.Contains(t, text, "branches: fix/login")
	require.Contains(t, text, "pull_requests: c3-oss/prosa#42")
	for _, prefix := range [][]string{nil, {"search", "linker"}} {
		got := goldenRun(t, append(prefix, "--since", "2026-06-01", "--all", "--branch", "fix/login", "--pr", "C3-OSS/Prosa#42")...)
		require.Contains(t, got, `"branches":["fix/login"]`)
		require.Contains(t, got, `"pull_requests":["c3-oss/prosa#42"]`)
		require.NotContains(t, got, `"id":"s2"`)
		out, note, err := executeProfilesCommandForTest(t, append(prefix, "--since", "2026-06-01", "--all", "--pr", "other/project#42", "--json")...)
		require.NoError(t, err)
		require.Empty(t, out)
		require.Contains(t, note, "no ")
		_, _, err = executeProfilesCommandForTest(t, append(prefix, "--pr", "42")...)
		require.ErrorContains(t, err, "owner/repo#number")
	}
}
