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
	require.ErrorContains(t, ending(&rawstore.Job{Kind: "move", State: rawstore.Running}), "is not finished", "the command was interrupted")
}
