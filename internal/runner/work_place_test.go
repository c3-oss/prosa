package runner

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/runs"
)

func TestEarlierTurnStaysInItsCopy(t *testing.T) {
	root := t.TempDir()
	copies := filepath.Join(root, "worktrees")
	copy := filepath.Join(copies, "run")
	workDir := filepath.Join(copy, "nested")
	outside := filepath.Join(root, "outside")
	for _, dir := range []string{workDir, outside} {
		require.NoError(t, os.MkdirAll(dir, 0o700))
	}
	task := newTask(&Runner{copies: copies}, &record{
		Run:  &runJSON{&prosav1.Run{}},
		Work: workspace{Dir: workDir, Copy: copy, Base: "before"},
	})
	require.NoError(t, task.place(context.Background(), filepath.Join(root, "project", "nested"), runs.Look))

	require.NoError(t, os.Remove(workDir))
	require.NoError(t, os.Symlink(outside, workDir))
	require.ErrorContains(t, task.place(context.Background(), filepath.Join(root, "project", "nested"), runs.Look), "changed its place")
}

func TestEarlierTurnCannotChangeItsSubfolder(t *testing.T) {
	root := t.TempDir()
	copies := filepath.Join(root, "worktrees")
	copy := filepath.Join(copies, "run")
	workDir := filepath.Join(copy, "nested")
	sibling := filepath.Join(copy, "sibling")
	for _, dir := range []string{workDir, sibling} {
		require.NoError(t, os.MkdirAll(dir, 0o700))
	}
	task := newTask(&Runner{copies: copies}, &record{
		Run:  &runJSON{&prosav1.Run{}},
		Work: workspace{Dir: workDir, Copy: copy, Base: "before"},
	})
	require.NoError(t, os.Remove(workDir))
	require.NoError(t, os.Symlink(sibling, workDir))
	require.ErrorContains(t, task.place(context.Background(), filepath.Join(root, "project", "nested"), runs.Look), "changed its place")
}
