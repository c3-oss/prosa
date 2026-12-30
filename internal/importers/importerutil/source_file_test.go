package importerutil

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/device"
	"github.com/c3-oss/prosa/internal/store"
	"github.com/c3-oss/prosa/pkg/importer"
	"github.com/c3-oss/prosa/pkg/session"
)

func TestUnchangedSourceIsNotReadAgain(t *testing.T) {
	t.Setenv("PROSA_HOME", filepath.Join(t.TempDir(), "prosa-home"))
	ctx := context.Background()
	sink, err := store.Open(ctx, filepath.Join(t.TempDir(), "store.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = sink.Close() })
	require.NoError(t, sink.UpsertDevice(ctx, store.Device{ID: device.IDOnce(), Hostname: "laptop", FingerprintedAt: time.Now()}))
	path := filepath.Join(t.TempDir(), "source.jsonl")
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	write := func(file, body string, at time.Time) {
		t.Helper()
		require.NoError(t, os.WriteFile(file, []byte(body), 0o600))
		require.NoError(t, os.Chtimes(file, at, at))
	}
	reads, state := 0, session.UsageStatePresent
	run := func(overwrite bool) (importer.ImportResult, int) {
		t.Helper()
		before := reads
		res, err := RunSingleFile(ctx, SingleFileConfig{
			Agent: "agent", Path: path, Sink: sink, Opts: importer.ImportOptions{Overwrite: overwrite},
			Hash: func(path string) (string, int64, error) {
				reads++
				return HashAndSize(path)
			},
			PeekID: func(string) (string, error) { return "sess", nil },
			Parse: func(context.Context, string) (session.Session, []session.Turn, []session.ToolUsage, session.UsageState, error) {
				return session.Session{ID: "sess", Agent: "agent", StartedAt: old, LastActivityAt: old}, nil, nil, state, nil
			},
			PreserveRaw: func(src, id string, started time.Time) (string, error) {
				return PreserveRaw("agent", id, ".jsonl", started, src)
			},
		})
		require.NoError(t, err)
		return res, reads - before
	}

	write(path, "one\n", old)
	first, n := run(false)
	require.Equal(t, 1, n)
	require.False(t, first.Skipped)
	again, n := run(false)
	require.Zero(t, n)
	require.Equal(t, importer.ImportResult{SessionID: "sess", RawHash: first.RawHash, RawSize: 4, Skipped: true}, again,
		"the same answer as for a matching hash")

	_, n = run(true)
	require.Equal(t, 1, n, "--overwrite reads everything")

	write(path, "two\n", old.Add(time.Second))
	res, n := run(false)
	require.Equal(t, 1, n, "another time")
	require.False(t, res.Skipped)
	write(path, "two\nmore\n", old.Add(time.Second))
	_, n = run(false)
	require.Equal(t, 1, n, "another size")
	write(path+".new", "two\nMORE\n", old.Add(time.Second))
	require.NoError(t, os.Rename(path+".new", path))
	_, n = run(false)
	require.Equal(t, 1, n, "another file with the same time and size")

	write(path, "just now\n", time.Now())
	for range 2 {
		_, n = run(false)
		require.Equal(t, 1, n, "a file that may still change within the same clock step")
	}

	state = session.UsageStateExplicitZero
	write(path, "nothing used\n", old)
	res, n = run(false)
	require.Equal(t, 1, n)
	require.NotEmpty(t, res.SkipReason)
	res, n = run(false)
	require.Zero(t, n, "a session that was left out")
	require.NotEmpty(t, res.SkipReason)
}
