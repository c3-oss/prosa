package runner

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Git keeps whole seconds of the time of a file, so the size has to change, or
// the index has to be as old as the file.
func TestAChangeRightAfterTheCheckoutIsSeen(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	run := func(args ...string) {
		_, err := git(ctx, dir, []string{"GIT_AUTHOR_NAME=m", "GIT_AUTHOR_EMAIL=m@example.com", "GIT_COMMITTER_NAME=m", "GIT_COMMITTER_EMAIL=m@example.com"}, args...)
		require.NoError(t, err)
	}
	run("init", "-q")
	at := time.Now().Add(-time.Hour).Truncate(time.Second)
	write := func(text string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte(text), 0o600))
		require.NoError(t, os.Chtimes(filepath.Join(dir, "a.txt"), at, at))
	}
	write("one\n")
	run("config", "core.trustctime", "false")
	run("add", ".")
	run("commit", "-qm", "first")
	require.NoError(t, os.Chtimes(filepath.Join(dir, ".git", "index"), at, at))
	before, err := snapshot(ctx, dir)
	require.NoError(t, err)
	write("two\n")
	after, err := snapshot(ctx, dir)
	require.NoError(t, err)
	require.NotEqual(t, before, after)
}
