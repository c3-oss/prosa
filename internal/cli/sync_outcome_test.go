package cli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/pkg/importer"
)

func runSyncCommand(t *testing.T, args ...string) error {
	t.Helper()
	before, verbose := g, syncVerboseFlag
	t.Cleanup(func() { g, syncVerboseFlag = before, verbose })
	cmd := newRootCmd()
	cmd.SetArgs(append([]string{"sync"}, args...))
	return cmd.Execute()
}

func syncHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PROSA_HOME", filepath.Join(home, "prosa-data"))
	t.Setenv("PROSA_CONFIG_HOME", filepath.Join(home, "prosa-config"))
	t.Setenv("PROSA_SERVER_URL", "")
	return home
}

func TestSyncRefusesWhatWouldSelectSessions(t *testing.T) {
	syncHome(t)
	require.ErrorContains(t, runSyncCommand(t, "--agent", "codex"), "sync does not accept --agent")
	require.ErrorContains(t, runSyncCommand(t, "--project", "app"), "sync does not accept --project")
	require.Error(t, runSyncCommand(t, "codex"))
}

func TestSyncFailsWhenASessionIsNotImported(t *testing.T) {
	home := syncHome(t)
	require.NoError(t, runSyncCommand(t))

	dir := filepath.Join(home, ".claude", "projects", "app")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.Symlink("/dev/zero", filepath.Join(dir, "0f8fad5b-d9cb-469f-a165-70867728950e.jsonl")))
	require.ErrorIs(t, runSyncCommand(t, "--verbose"), errSyncPartial)
}

func TestSyncCountsSayWhatWasLeftOut(t *testing.T) {
	require.NoError(t, (&syncCounts{liveImp: 1, remoteUnavailable: true}).err())
	require.ErrorContains(t, (&syncCounts{liveErr: 2, catchUpErr: 1}).err(), "2 not imported, 1 not sent")

	counts := &syncCounts{}
	foldReconcile(counts, reconcileCounts{}, errors.New("token was revoked"), nil)
	require.ErrorContains(t, counts.err(), "token was revoked")
	require.Equal(t, "prosa sync · done with errors", counts.title())

	counts = &syncCounts{}
	counts.record(syncJob{}, importer.ImportResult{Skipped: true, SkipReason: importer.SkipReasonEarlier}, nil)
	require.NoError(t, counts.err())
	require.Equal(t, 1, counts.liveSkip)
	require.Contains(t, counts.earlierText(), "1 file of an agent lacks part of the session")
}
