// Package opencode implements the prosa importer for OpenCode session
// histories stored in ~/.local/share/opencode/opencode.db (or
// $XDG_DATA_HOME/opencode). One SQLite file holds every session. Each
// session is projected to its own JSONL; the database is not copied.
//
// See docs/sources/opencode.md for the source layout.
package opencode

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/pkg/importer"
)

// Name is the agent identifier used in session rows and CLI output.
const Name = "opencode"

// Importer satisfies importer.Importer for OpenCode.
type Importer struct{}

// New returns an Importer. The type carries no configuration.
func New() *Importer { return &Importer{} }

func (i *Importer) Name() string { return Name }

func (i *Importer) DefaultRoots() []string {
	data, err := paths.DataHome()
	if err != nil {
		return nil
	}
	return i.RootsUnder(filepath.Join(data, "opencode"))
}

func (i *Importer) RootsUnder(base string) []string {
	return []string{base}
}

// Import reads one OpenCode SQLite database yielded by Walk.
func (i *Importer) Import(ctx context.Context, path string, sink importer.Sink, opts importer.ImportOptions) (importer.ImportResult, error) {
	if !isDatabase(filepath.Base(path)) {
		return importer.ImportResult{}, fmt.Errorf("unsupported opencode path: %s", path)
	}
	return importDatabase(ctx, path, sink, opts)
}
