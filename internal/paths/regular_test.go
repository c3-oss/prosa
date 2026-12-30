package paths

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenRegularRefusesWhatMayNeverEnd(t *testing.T) {
	dir := t.TempDir()
	file, link, device, pipe := filepath.Join(dir, "file"), filepath.Join(dir, "link"), filepath.Join(dir, "device"), filepath.Join(dir, "pipe")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o600))
	require.NoError(t, os.Symlink(file, link))
	require.NoError(t, os.Symlink("/dev/zero", device))
	require.NoError(t, syscall.Mkfifo(pipe, 0o600))

	for _, path := range []string{file, link} {
		f, err := OpenRegular(path)
		require.NoError(t, err)
		require.NoError(t, f.Close())
		data, err := ReadRegular(path)
		require.NoError(t, err)
		require.Equal(t, []byte("x"), data)
	}
	for _, path := range []string{device, pipe, dir} {
		_, err := OpenRegular(path)
		require.ErrorContains(t, err, "not a regular file")
		require.True(t, errors.Is(err, ErrNotRegular))
		_, err = ReadRegular(path)
		require.True(t, errors.Is(err, ErrNotRegular))
	}
}
