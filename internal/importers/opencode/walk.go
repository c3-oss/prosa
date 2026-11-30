package opencode

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// Walk yields OpenCode session databases at the top level of root.
//
//	<root>/opencode.db
//	<root>/opencode-<channel>.db
//
// Sidecars (-wal, -shm), opencode-next.db, and every subdirectory are
// left in place. A missing root returns an empty slice.
func (i *Importer) Walk(ctx context.Context, root string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !isDatabase(name) {
			continue
		}
		out = append(out, filepath.Join(root, name))
	}
	return out, nil
}

func isDatabase(name string) bool {
	if name == "opencode-next.db" {
		return false
	}
	if strings.HasSuffix(name, "-wal") || strings.HasSuffix(name, "-shm") {
		return false
	}
	if name == "opencode.db" {
		return true
	}
	return strings.HasPrefix(name, "opencode-") && strings.HasSuffix(name, ".db")
}
