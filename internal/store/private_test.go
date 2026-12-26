package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenLeavesTheStoreToItsUser(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "prosa")
	path := filepath.Join(dir, "store.db")
	requirePrivate := func() {
		t.Helper()
		s, err := Open(context.Background(), path)
		require.NoError(t, err)
		defer func() { require.NoError(t, s.Close()) }()
		for _, p := range []string{dir, path, path + "-wal", path + "-shm"} {
			info, err := os.Stat(p)
			require.NoError(t, err)
			require.Zero(t, info.Mode().Perm()&0o077, p)
		}
	}
	requirePrivate()

	require.NoError(t, os.Chmod(dir, 0o755))
	require.NoError(t, os.Chmod(path, 0o644))
	requirePrivate()
}
