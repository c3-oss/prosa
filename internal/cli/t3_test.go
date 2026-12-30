package cli

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/device"
	"github.com/c3-oss/prosa/internal/paths"
)

func TestT3LocalHistory(t *testing.T) {
	goldenStore(t)
	reset := device.SetResolveForTest("device-a", "laptop", "laptop", "one")
	t.Cleanup(reset)
	t.Setenv("T3CODE_HOME", filepath.Join(t.TempDir(), "work #1"))
	path, err := paths.T3Database()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	_, _, err = executeProfilesCommandForTest(t, "--t3", "--remote")
	require.ErrorContains(t, err, "local history")
	_, _, err = executeProfilesCommandForTest(t, "--t3")
	require.ErrorContains(t, err, "T3CODE_HOME")
	require.NoFileExists(t, path)

	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	defer db.Close()
	exec := func(q string) {
		_, err := db.Exec(q)
		require.NoError(t, err)
	}
	exec(`CREATE TABLE orchestration_v2_projection_provider_threads(provider_thread_id TEXT,thread_id TEXT,driver TEXT,provider TEXT,payload_json TEXT);
		CREATE TABLE orchestration_v2_projection_run_attempts(provider_thread_id TEXT,provider TEXT,payload_json TEXT);
		INSERT INTO orchestration_v2_projection_provider_threads VALUES
		('a','thread:import:s1','codex','work','{"nativeThreadRef":{"nativeId":"s1"}}'),
		('b','thread:b','claudeAgent','claudeAgent','{"nativeThreadRef":{"nativeId":"s2"}}')`)
	list := func(extra ...string) string {
		out, note, err := executeProfilesCommandForTest(t, append([]string{"--all", "--t3", "--since", "2026-06-01", "--limit", "1", "--json"}, extra...)...)
		require.NoError(t, err)
		if out == "" {
			require.Contains(t, note, "no sessions")
		} else {
			require.Empty(t, note)
		}
		return out
	}
	require.Empty(t, list(), "import-only and wrong-agent IDs are excluded")
	exec(`INSERT INTO orchestration_v2_projection_run_attempts VALUES ('a','work','{"nativeThreadId":"s1"}'),('a','work','{"nativeThreadId":"s1"}')`)
	require.Equal(t, goldenSession+"\n", list())
	require.Contains(t, goldenRun(t, "search", "linker", "--all", "--t3", "--since", "2026-06-01"), "linker")
	require.Empty(t, list("--profile", "default"))
	exec(`INSERT INTO orchestration_v2_projection_provider_threads VALUES
		('other','thread:other','claudeAgent','claudeAgent','{"nativeConversationHeadRef":{"nativeId":"s1"}}')`)
	require.Empty(t, list(), "ambiguous driver association")
	exec(`DELETE FROM orchestration_v2_projection_provider_threads;
		INSERT INTO orchestration_v2_projection_provider_threads VALUES
		('b','thread:b','codex','codex','{"nativeConversationHeadRef":{"nativeId":"s2"}}')`)
	require.Equal(t, goldenChild+"\n", list())
	restore := device.SetResolveForTest("device-b", "other", "other", "two")
	defer restore()
	require.Empty(t, list(), "a different device is not attributed to this T3 home")
	require.Equal(t, goldenChild+"\n"+goldenSession+"\n", goldenRun(t, "--all", "--since", "2026-06-01"))
}
