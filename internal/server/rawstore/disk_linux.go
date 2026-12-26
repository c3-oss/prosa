package rawstore

import "syscall"

func freeSpace(dir string) (int64, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(dir, &s); err != nil {
		return 0, err
	}
	return int64(s.Bavail) * s.Bsize, nil
}

// isLayer reports whether dir is in the top layer of a container, which goes
// when the container does.
func isLayer(dir string) bool {
	const overlay = 0x794c7630
	var s syscall.Statfs_t
	return syscall.Statfs(dir, &s) == nil && int64(s.Type) == overlay
}
