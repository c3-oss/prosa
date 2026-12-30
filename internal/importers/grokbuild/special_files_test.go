package grokbuild

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWalkSkipsSpecialSummaries(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	for _, id := range []string{uuidA, uuidB, uuidC} {
		require.NoError(t, os.MkdirAll(filepath.Join(project, id), 0o700))
	}
	pipe := filepath.Join(project, uuidA, "summary.json")
	device := filepath.Join(project, uuidB, "summary.json")
	valid := filepath.Join(project, uuidC, "summary.json")
	require.NoError(t, syscall.Mkfifo(pipe, 0o600))
	require.NoError(t, os.Symlink("/dev/zero", device))
	require.NoError(t, os.WriteFile(valid, []byte(`{}`), 0o600))

	got, err := New().Walk(context.Background(), root)
	require.NoError(t, err)
	require.Equal(t, []string{valid}, got)
}

func TestSideFilesRefuseSpecialSources(t *testing.T) {
	root := t.TempDir()
	pipe := filepath.Join(root, "chat_history.jsonl")
	device := filepath.Join(root, "updates.jsonl")
	require.NoError(t, syscall.Mkfifo(pipe, 0o600))
	require.NoError(t, os.Symlink("/dev/zero", device))
	for _, path := range []string{pipe, device} {
		_, err := readJSONLines(context.Background(), path, slog.Default())
		require.ErrorContains(t, err, "not a regular file")
	}

	childDir := filepath.Join(root, uuidA)
	metaDir := filepath.Join(root, uuidB, "subagents", uuidA)
	require.NoError(t, os.MkdirAll(childDir, 0o700))
	require.NoError(t, os.MkdirAll(metaDir, 0o700))
	require.NoError(t, syscall.Mkfifo(filepath.Join(metaDir, "meta.json"), 0o600))
	id, raw := resolveParentMeta(childDir, uuidA, slog.Default())
	require.Empty(t, id)
	require.Empty(t, raw)
}
