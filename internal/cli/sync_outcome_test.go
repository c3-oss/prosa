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

	counts := &syncCounts{pushEnabled: true, pushImp: 1}
	foldReconcile(counts, reconcileCounts{}, errors.New("token was revoked"), nil)
	require.ErrorContains(t, counts.err(), "token was revoked")
	require.Equal(t, "prosa sync · done with errors", counts.title())
	_, tty := captureStdoutStderr(t, counts.printSummaryTTY)
	require.Contains(t, tty, "server      1 sent\n")
	require.NotContains(t, tty, "here")
	_, plain := captureStdoutStderr(t, counts.printSummary)
	require.NotContains(t, plain, "Catch-up:")

	counts = &syncCounts{}
	counts.record(syncJob{}, importer.ImportResult{Skipped: true, SkipReason: importer.SkipReasonEarlier}, nil)
	require.NoError(t, counts.err())
	require.Equal(t, 1, counts.liveSkip)
	require.Contains(t, counts.earlierText(), "1 file of an agent ends before")
}

func TestSyncSummaryTTYLeavesOutZeros(t *testing.T) {
	_, clean := captureStdoutStderr(t, (&syncCounts{liveImp: 3, liveSkip: 12}).printSummaryTTY)
	require.Contains(t, clean, "✓ complete\n")
	require.Contains(t, clean, "local       3 imported · 12 skipped\n")
	require.NotContains(t, clean, "error")
	require.NotContains(t, clean, "server")

	_, partial := captureStdoutStderr(t, (&syncCounts{
		liveSkip: 12, liveErr: 1, pushEnabled: true, pushImp: 1, catchUpSent: 2, catchUpErr: 3, reconcileRan: true, localTotal: 13, remoteTotal: 10,
	}).printSummaryTTY)
	require.Contains(t, partial, "✗ done with errors\n")
	require.Contains(t, partial, "local       12 skipped · 1 error\n")
	require.Contains(t, partial, "server      3 sent · 3 errors · 13 here, 10 there\n")

	_, away := captureStdoutStderr(t, (&syncCounts{liveImp: 1, pushEnabled: true, remoteUnavailable: true}).printSummaryTTY)
	require.Contains(t, away, "· saved here, not sent\n")
	require.Contains(t, away, "  server      server unavailable at the configured server;")
}
