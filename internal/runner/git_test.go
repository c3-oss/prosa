package runner

import (
	"os"
	"path/filepath"
	"strings"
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

func TestChangesShowModes(t *testing.T) {
	for _, tc := range []struct {
		name, beforeMode, afterMode string
		before, after               func(string) error
		lineChange                  bool
	}{
		{"became executable", "100644", "100755", func(path string) error { return os.WriteFile(path, []byte("one\n"), 0o644) }, func(path string) error { return os.Chmod(path, 0o755) }, false},
		{"stopped being executable", "100755", "100644", func(path string) error { return os.WriteFile(path, []byte("one\n"), 0o755) }, func(path string) error { return os.Chmod(path, 0o644) }, false},
		{"mode and lines", "100644", "100755", func(path string) error { return os.WriteFile(path, []byte("one\n"), 0o644) }, func(path string) error {
			if err := os.WriteFile(path, []byte("two\n"), 0o644); err != nil {
				return err
			}
			return os.Chmod(path, 0o755)
		}, true},
		{"became a link", "100644", "120000", func(path string) error { return os.WriteFile(path, []byte("one\n"), 0o644) }, func(path string) error {
			if err := os.Remove(path); err != nil {
				return err
			}
			return os.Symlink("target", path)
		}, true},
		{"stopped being a link", "120000", "100644", func(path string) error { return os.Symlink("target", path) }, func(path string) error {
			if err := os.Remove(path); err != nil {
				return err
			}
			return os.WriteFile(path, []byte("one\n"), 0o644)
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			run := func(args ...string) {
				_, err := git(ctx, dir, []string{"GIT_AUTHOR_NAME=m", "GIT_AUTHOR_EMAIL=m@example.com", "GIT_COMMITTER_NAME=m", "GIT_COMMITTER_EMAIL=m@example.com"}, args...)
				require.NoError(t, err)
			}
			run("init", "-q")
			run("config", "core.filemode", "true")
			path := filepath.Join(dir, "script")
			require.NoError(t, tc.before(path))
			if tc.beforeMode != "120000" {
				require.NoError(t, os.Chmod(path, 0o644))
				if tc.beforeMode == "100755" {
					require.NoError(t, os.Chmod(path, 0o755))
				}
			}
			run("add", ".")
			run("commit", "-qm", "before")
			require.NoError(t, tc.after(path))
			changes, err := (workspace{Repo: dir, Base: "HEAD"}).changes(ctx)
			require.NoError(t, err)
			require.Len(t, changes, 1)
			want := "old mode " + tc.beforeMode + "\nnew mode " + tc.afterMode + "\n"
			require.True(t, strings.HasPrefix(changes[0].Patch, want), changes[0].Patch)
			if tc.lineChange {
				require.Contains(t, changes[0].Patch, "@@")
			} else {
				require.Equal(t, want, changes[0].Patch)
				require.Zero(t, changes[0].Added)
				require.Zero(t, changes[0].Removed)
			}
		})
	}
}
