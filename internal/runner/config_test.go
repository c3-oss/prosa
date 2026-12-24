package runner

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/internal/runs"
)

// A new machine lets agents only look. What an owner wrote down before stays.
func TestAMachineStartsWithLook(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PROSA_CONFIG_HOME", home)
	for file, want := range map[string]string{
		"":                     runs.Look,
		`{"folders": []}`:      runs.Look,
		`{"freedom": "edit"}`:  runs.Edit,
		`{"freedom": "full"}`:  runs.Full,
		`{"max_cost_day": 10}`: runs.Look,
	} {
		path := filepath.Join(home, "runner.json")
		_ = os.Remove(path)
		if file != "" {
			require.NoError(t, os.WriteFile(path, []byte(file), 0o600))
		}
		c, err := LoadConfig()
		require.NoError(t, err)
		require.Equal(t, want, c.Freedom, file)
		require.NoError(t, c.Save())
		c, err = LoadConfig()
		require.NoError(t, err)
		require.Equal(t, want, c.Freedom, "after %s was written again", file)
	}
}
