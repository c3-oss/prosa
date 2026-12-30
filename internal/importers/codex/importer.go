// Package codex implements the prosa importer for Codex CLI session
// JSONL transcripts stored under ~/.codex/sessions/<YYYY>/<MM>/<DD>/
// rollout-*.jsonl. See docs/canonical-session.md for how each Codex
// record projects into session.Session / Turn / ToolUsage and
// docs/sources/codex.md for the envelope vs. legacy record shapes the
// parser handles.
package codex

import (
	"context"
	"path/filepath"
	"time"

	"github.com/c3-oss/prosa/internal/importers/importerutil"
	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/pkg/importer"
	"github.com/c3-oss/prosa/pkg/session"
)

// Name is the agent identifier used in session rows and CLI output.
const Name = "codex"

// Importer satisfies importer.Importer for Codex.
type Importer struct{}

// New returns a zero-state Codex importer.
func New() *Importer { return &Importer{} }

func (i *Importer) Name() string { return Name }

func (i *Importer) DefaultRoots() []string {
	home, err := paths.UserHome()
	if err != nil {
		return nil
	}
	return i.RootsUnder(filepath.Join(home, ".codex"))
}

func (i *Importer) RootsUnder(base string) []string {
	return []string{filepath.Join(base, "sessions")}
}

// SessionIn implements importer.SessionFiles.
func (i *Importer) SessionIn(path string) (id, parent string, err error) {
	return peekSession(path)
}

// SessionOf implements importer.SessionFiles. Codex keeps nothing beside its rollouts.
func (i *Importer) SessionOf(string) string { return "" }

// Import is the per-file entry point used by the CLI sync command.
func (i *Importer) Import(ctx context.Context, jsonlPath string, sink importer.Sink, opts importer.ImportOptions) (importer.ImportResult, error) {
	return importerutil.RunSingleFile(ctx, importerutil.SingleFileConfig{
		Agent:  Name,
		Path:   jsonlPath,
		Sink:   sink,
		Opts:   opts,
		Hash:   importerutil.HashAndSize,
		PeekID: peekSessionID,
		Parse: func(ctx context.Context, p string) (session.Session, []session.Turn, []session.ToolUsage, session.UsageState, error) {
			return parseSession(ctx, p, importerutil.Logger(opts))
		},
		PreserveRaw: func(srcPath, sessionID string, startedAt time.Time) (string, error) {
			return importerutil.PreserveRaw(Name, sessionID, ".jsonl", startedAt, srcPath)
		},
	})
}
