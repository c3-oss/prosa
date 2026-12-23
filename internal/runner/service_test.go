package runner

import (
	"encoding/xml"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// What the shell had must not add a line to the service, and keys stay out.
func TestTheServiceFilesSayWhatTheyShould(t *testing.T) {
	t.Setenv("PATH", `/opt/a b/bin:/usr/bin"$HOME%h`)
	t.Setenv("PROSA_HOME", "/x\nExecStartPre=/bin/evil")
	t.Setenv("CLAUDE_CONFIG_DIR", "/home/marlow/<claude>&co")
	t.Setenv("ANTHROPIC_API_KEY", "sk-secret")

	unit := string(systemdUnit("/opt/my tools/prosa"))
	require.Contains(t, unit, `ExecStart="/opt/my tools/prosa" runner run`+"\n")
	require.Contains(t, unit, `Environment="PATH=/opt/a b/bin:/usr/bin\"$HOME%%h"`+"\n")
	agent := string(launchAgent("/opt/my tools/prosa", "/tmp/log"))
	require.Contains(t, agent, "<string>/opt/my tools/prosa</string>")
	require.Contains(t, agent, "&lt;claude&gt;&amp;co")
	for d := xml.NewDecoder(strings.NewReader(agent)); ; {
		if _, err := d.Token(); err != nil {
			require.ErrorIs(t, err, io.EOF)
			break
		}
	}
	for _, file := range []string{unit, agent} {
		require.NotContains(t, file, "evil")
		require.NotContains(t, file, "sk-secret")
	}
}
