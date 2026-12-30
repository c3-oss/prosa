package gemini

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWalkSkipsSpecialFiles(t *testing.T) {
	root := t.TempDir()
	pipeDir := filepath.Join(root, "pipe")
	deviceDir := filepath.Join(root, "device")
	require.NoError(t, os.MkdirAll(pipeDir, 0o700))
	require.NoError(t, os.MkdirAll(deviceDir, 0o700))
	require.NoError(t, syscall.Mkfifo(filepath.Join(pipeDir, "logs.json"), 0o600))
	require.NoError(t, os.Symlink("/dev/zero", filepath.Join(deviceDir, "logs.json")))
	require.NoError(t, syscall.Mkfifo(filepath.Join(pipeDir, "session-pipe.json"), 0o600))
	require.NoError(t, os.Symlink("/dev/zero", filepath.Join(deviceDir, "session-device.json")))
	require.NoError(t, os.Symlink(filepath.Join(root, "gone"), filepath.Join(root, "session-gone.json")))
	valid := filepath.Join(root, "logs.json")
	require.NoError(t, os.WriteFile(valid, []byte(`[{"sessionId":"valid-1"}]`), 0o600))

	got, err := New().Walk(context.Background(), root)
	require.NoError(t, err)
	require.Equal(t, []string{valid}, got)
}

func TestParseRefusesSpecialFiles(t *testing.T) {
	root := t.TempDir()
	pipe := filepath.Join(root, "session-pipe.json")
	device := filepath.Join(root, "session-device.json")
	require.NoError(t, syscall.Mkfifo(pipe, 0o600))
	require.NoError(t, os.Symlink("/dev/zero", device))
	for _, path := range []string{pipe, device} {
		_, err := peekSessionID(path)
		require.ErrorContains(t, err, "not a regular file")
		_, _, _, _, err = New().parseSession(context.Background(), path)
		require.ErrorContains(t, err, "not a regular file")
	}
	chat := filepath.Join(root, "chats", "session-valid.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(chat), 0o700))
	require.NoError(t, os.Symlink("/dev/zero", filepath.Join(root, "logs.json")))
	require.True(t, New().lastPrompt(chat, "valid-1").IsZero())
}

func TestWalkStreamsLargeLogAndKeepsFirstSessionOnTie(t *testing.T) {
	root := t.TempDir()
	chatDir := filepath.Join(root, "chats")
	require.NoError(t, os.MkdirAll(chatDir, 0o700))
	chat := filepath.Join(chatDir, "session-alpha.json")
	require.NoError(t, os.WriteFile(chat, []byte(`{}`), 0o600))
	const pairs = 25_000
	rowPair := `{"sessionId":"alpha-1"},{"sessionId":"beta-1"},`
	content := `[` + strings.Repeat(rowPair, pairs-1) + `{"sessionId":"alpha-1"},{"sessionId":"beta-1"}]`
	require.NoError(t, os.WriteFile(filepath.Join(root, "logs.json"), []byte(content), 0o600))

	got, err := New().Walk(context.Background(), root)
	require.NoError(t, err)
	require.Equal(t, []string{chat}, got)
}

func TestWalkLeavesMalformedLogForImport(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "logs.json")
	require.NoError(t, os.WriteFile(path, []byte(`[{"sessionId":"valid-1"},broken]`), 0o600))
	got, err := New().Walk(context.Background(), root)
	require.NoError(t, err)
	require.Equal(t, []string{path}, got)
}
