package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/server/rawstore"
)

func TestAScriptSeesWhatDidNotFinish(t *testing.T) {
	require.NoError(t, ending(&rawstore.Job{Kind: "move", State: rawstore.Done}))
	require.ErrorIs(t, ending(&rawstore.Job{Kind: "check", State: rawstore.Done, Failed: 1}), errFound)
	require.ErrorContains(t, ending(&rawstore.Job{Kind: "move", State: rawstore.Paused, Note: "It answered with an error."}), "not finished")
	require.ErrorContains(t, ending(&rawstore.Job{Kind: "move", State: rawstore.Stopped}), "before its end")
	require.ErrorContains(t, ending(&rawstore.Job{Kind: "move", State: rawstore.Done, RemoveOld: true, Kept: 2}), "2 old copies could not be removed")
	require.EqualError(t, ending(&rawstore.Job{Kind: "clean", State: rawstore.Done, Kept: 1}), "1 old copy could not be removed, because prosa did not write it, its place is not set up or does not let prosa delete it, or the file in use went to SFTP meanwhile. Find out which before you delete it by hand")
	require.EqualError(t, ending(&rawstore.Job{Kind: "clean", State: rawstore.Done, Failed: 1}), "some files are missing, damaged or out of reach, so their old copies stay")
	require.EqualError(t, ending(&rawstore.Job{Kind: "move", State: rawstore.Done, Failed: 1, Kept: 1}), "some files are missing, damaged or out of reach, and 1 old copy could not be removed. prosa-server storage clean tries again")
	require.NotContains(t, progress(&rawstore.Job{Kind: "clean", State: rawstore.Done, Kept: 3}), "damaged")
	require.ErrorContains(t, ending(&rawstore.Job{Kind: "move", State: rawstore.Running}), "is not finished", "the command was interrupted")
}

func TestOldCopiesThatStay(t *testing.T) {
	require.Equal(t, " prosa-server storage clean removes them.", cleaning(rawstore.OldCopies{Files: 2}))
	some := cleaning(rawstore.OldCopies{Files: 5, Stay: 2})
	require.Contains(t, some, "clean removes 3 of them. An old copy stays while")
	require.Contains(t, some, "SFTP")
	all := cleaning(rawstore.OldCopies{Files: 5, Stay: 5})
	require.Contains(t, all, " An old copy stays while")
	require.NotContains(t, all, "removes")
}
