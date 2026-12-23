package runner

import (
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"runtime"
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

// Off is a promise, so it is only said when the system did it.
func TestTurningOffSaysWhenItDidNotWork(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("this plays systemd")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home+":/usr/bin:/bin")
	path, err := ServicePath()
	require.NoError(t, err)
	was, err := Uninstall(t.Context())
	require.NoError(t, err)
	require.False(t, was)

	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	play := func(body string) {
		require.NoError(t, os.WriteFile(filepath.Join(home, "systemctl"), []byte("#!/bin/sh\n"+body), 0o700)) //nolint:gosec // it has to start
	}
	play(`case "$*" in *disable*) echo "Job for it failed" >&2; exit 1;; esac`)
	_, err = Uninstall(t.Context())
	require.ErrorContains(t, err, "Job for it failed")
	require.FileExists(t, path, "it can be tried again")

	play("exit 0")
	was, err = Uninstall(t.Context())
	require.NoError(t, err)
	require.True(t, was)
	require.NoFileExists(t, path)
}
