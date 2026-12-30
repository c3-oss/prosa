package importerutil

import (
	"context"
	"fmt"
	"time"

	"github.com/c3-oss/prosa/internal/device"
	"github.com/c3-oss/prosa/internal/importers/importpolicy"
	"github.com/c3-oss/prosa/internal/sessionkind"
	"github.com/c3-oss/prosa/pkg/importer"
	"github.com/c3-oss/prosa/pkg/session"
)

type HashFunc func(path string) (hash string, size int64, err error)

type PeekIDFunc func(path string) (string, error)

type ParseFunc func(ctx context.Context, path string) (session.Session, []session.Turn, []session.ToolUsage, session.UsageState, error)

type PreserveRawFunc func(srcPath, sessionID string, startedAt time.Time) (string, error)

type SingleFileConfig struct {
	Agent string
	Path  string
	Sink  importer.Sink
	Opts  importer.ImportOptions

	Hash        HashFunc
	PeekID      PeekIDFunc
	Parse       ParseFunc
	PreserveRaw PreserveRawFunc

	// UseParsedSessionID uses sess.ID from Parse instead of the peeked ID for
	// the raw path and result; allows parsers that refine the session ID.
	UseParsedSessionID bool
}

func RunSingleFile(ctx context.Context, cfg SingleFileConfig) (importer.ImportResult, error) {
	source := lookAt(ctx, cfg) // before reading, so that a write in between shows next time
	if source.unchanged {
		if res, ok, err := alreadyImported(ctx, cfg.Sink, source.SessionID, source.Hash, source.Size); err != nil || ok {
			return res, err
		}
	}
	res, err := importSingleFile(ctx, cfg)
	if err == nil {
		source.remember(ctx, cfg, res)
	}
	return res, err
}

func importSingleFile(ctx context.Context, cfg SingleFileConfig) (importer.ImportResult, error) {
	hash, size, err := cfg.Hash(cfg.Path)
	if err != nil {
		return importer.ImportResult{}, fmt.Errorf("hash %s: %w", cfg.Path, err)
	}

	peekID, err := cfg.PeekID(cfg.Path)
	if err != nil {
		return importer.ImportResult{}, fmt.Errorf("peek session id %s: %w", cfg.Path, err)
	}

	if !cfg.Opts.Overwrite {
		if res, ok, err := alreadyImported(ctx, cfg.Sink, peekID, hash, size); err != nil || ok {
			return res, err
		}
	}

	sess, turns, tools, usageState, err := cfg.Parse(ctx, cfg.Path)
	if err != nil {
		return importer.ImportResult{}, fmt.Errorf("parse %s: %w", cfg.Path, err)
	}
	if sess.ID == "" {
		sess.ID = peekID
	}
	sess.ProjectionVersion = session.ProjectionVersion
	if sess.RequestCoverage == "" {
		sess.RequestCoverage = session.RequestCoverageNone
	}
	sess.Agent = cfg.Agent
	sess.DeviceID = device.IDOnce()
	sess.Profile = session.ProfileOrDefault(cfg.Opts.Profile)
	sess.RawHash = hash
	sess.RawSize = size

	writeID := peekID
	if cfg.UseParsedSessionID {
		writeID = sess.ID
	}
	if importpolicy.ClassifyForImport(usageState) == importpolicy.DecisionSkipNoUsage {
		return importpolicy.RecordNoUsageSkip(ctx, cfg.Sink, writeID, hash, size)
	}

	// Classify the single-session kinds (goal/workflow/ralph-loop) from the
	// turns and tool counters. The orchestrator kind is edge-dependent and
	// reconciled post-sweep via store.RefreshOrchestratorKinds.
	sess.Kinds = sessionkind.Classify(turns, ToolNames(tools))

	sess.ID = writeID
	return Save(ctx, cfg.Sink, Version{
		Session: sess, Tools: tools, Turns: turns, Hash: hash, Source: cfg.Path,
		Preserve: func() (string, error) { return cfg.PreserveRaw(cfg.Path, writeID, sess.StartedAt) },
	}, cfg.Opts.Overwrite)
}

// alreadyImported returns the result for bytes that are in the store, or were left out,
// at the current projection.
func alreadyImported(ctx context.Context, sink importer.Sink, sessionID, hash string, size int64) (importer.ImportResult, bool, error) {
	if prev, found, err := sink.LastHash(ctx, sessionID); err == nil && found && prev == hash {
		return importer.ImportResult{SessionID: sessionID, RawHash: hash, RawSize: size, Skipped: true}, true, nil
	}
	res, ok, err := importpolicy.PreviouslySkipped(ctx, sink, sessionID, hash, size)
	if err != nil {
		return importer.ImportResult{}, false, fmt.Errorf("read import skip %s: %w", sessionID, err)
	}
	return res, ok, nil
}

// ToolNames projects the tool-usage slice to bare names for the kind
// classifier, which only cares about presence (e.g. the Workflow tool).
func ToolNames(tools []session.ToolUsage) []string {
	if len(tools) == 0 {
		return nil
	}
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name)
	}
	return names
}
