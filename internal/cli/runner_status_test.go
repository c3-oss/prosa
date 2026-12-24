package cli

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/runner"
	"github.com/c3-oss/prosa/internal/runs"
)

func TestTheRunnerSaysHowToAllowMore(t *testing.T) {
	const how = "prosa runner on --freedom edit"
	c := runner.DefaultConfig()
	c.Folders = []string{"/work"}
	var out bytes.Buffer
	printRunner(&out, c, runner.Status{}, true, nil)
	require.Contains(t, out.String(), "up to look")
	require.Contains(t, out.String(), how)

	c.Freedom = runs.Edit
	out.Reset()
	printRunner(&out, c, runner.Status{}, true, nil)
	require.NotContains(t, out.String(), how)
}
