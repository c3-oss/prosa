package cli

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTheTurnsOfASessionAreItsOwn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PROSA_HOME", filepath.Join(home, "prosa"))
	t.Setenv("PROSA_CONFIG_HOME", filepath.Join(home, "conf"))
	const (
		id      = "11111111-2222-4333-8444-555555555555"
		asked   = `{"type":"user","sessionId":"` + id + `","timestamp":"2026-01-02T10:00:00Z","message":{"role":"user","content":"Draw a map"}}` + "\n"
		nothing = `{"type":"assistant","sessionId":"` + id + `","timestamp":"2026-01-02T10:00:01Z","message":{"id":"m0","role":"assistant","model":"claude-haiku-4-5","content":[{"type":"text","text":"Overloaded"}],"usage":{"input_tokens":0,"output_tokens":0}}}` + "\n"
		answer  = `{"type":"assistant","sessionId":"` + id + `","timestamp":"2026-01-02T10:00:05Z","message":{"id":"m1","role":"assistant","model":"claude-haiku-4-5","content":[{"type":"text","text":"Here it is"}],"usage":{"input_tokens":10,"output_tokens":5}}}` + "\n"
	)
	own, helper := filepath.Join(home, "projects", "x", id+".jsonl"), filepath.Join(home, "projects", "x", id, "subagents", "agent-a1b2c3d4e5f60718.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(helper), 0o700))
	i, err := openRunImporter(t.Context(), slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	defer func() { require.NoError(t, i.Close()) }()
	turns := func(files ...string) int64 {
		got, err := i.Import(t.Context(), "claude-code", "", files, false)
		require.NoError(t, err)
		return got.Turns
	}

	require.NoError(t, os.WriteFile(own, []byte(asked+nothing), 0o600))
	require.NoError(t, os.WriteFile(helper, []byte(asked+answer), 0o600))
	require.Equal(t, int64(-1), turns(own, helper), "prosa does not keep a session that spent nothing")
	require.NoError(t, os.WriteFile(own, []byte(asked+nothing+answer), 0o600))
	require.Equal(t, int64(3), turns(own, helper))
	require.Equal(t, int64(3), turns(own, helper), "also when nothing is new")
}
