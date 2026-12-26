package hermes

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTranscriptReadersRefuseSpecialFiles(t *testing.T) {
	root := t.TempDir()
	pipe := filepath.Join(root, "pipe.jsonl")
	device := filepath.Join(root, "device.json")
	require.NoError(t, syscall.Mkfifo(pipe, 0o600))
	require.NoError(t, os.Symlink("/dev/zero", device))
	ctx := context.Background()
	for _, path := range []string{pipe, device} {
		_, ok := countJSONLLines(ctx, path)
		require.False(t, ok)
		_, ok = countSnapshotMessages(ctx, path)
		require.False(t, ok)
		_, err := peekSnapshotID(path)
		require.ErrorContains(t, err, "not a regular file")
		_, _, _, _, err = parseJSONL(ctx, path)
		require.ErrorContains(t, err, "not a regular file")
		_, _, _, _, err = parseSnapshot(ctx, path)
		require.ErrorContains(t, err, "not a regular file")
	}
}

func TestSnapshotCountHandlesLargeRegularHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session_large.json")
	const count = 50_000
	content := `{"messages":[` + strings.Repeat(`{},`, count-1) + `{}` + `]}`
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	n, ok := countSnapshotMessages(context.Background(), path)
	require.True(t, ok)
	require.Equal(t, count, n)
}
