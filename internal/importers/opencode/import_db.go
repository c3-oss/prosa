package opencode

import (
	"context"
	"fmt"
	"time"

	"github.com/c3-oss/prosa/internal/device"
	"github.com/c3-oss/prosa/internal/importers/importerutil"
	"github.com/c3-oss/prosa/internal/importers/importpolicy"
	"github.com/c3-oss/prosa/internal/projectid"
	"github.com/c3-oss/prosa/internal/rawlock"
	"github.com/c3-oss/prosa/internal/sessionkind"
	"github.com/c3-oss/prosa/pkg/importer"
	"github.com/c3-oss/prosa/pkg/session"
)

func importDatabase(ctx context.Context, path string, sink importer.Sink, opts importer.ImportOptions) (importer.ImportResult, error) {
	log := importerutil.Logger(opts)
	hash, size, err := importerutil.HashAndSize(path)
	if err != nil {
		return importer.ImportResult{}, fmt.Errorf("hash %s: %w", path, err)
	}
	synthetic := "opencode-db-" + hash[:12]

	if !opts.Overwrite {
		seen, err := importer.PreviouslySkipped(ctx, sink, synthetic, hash, importer.SkipReasonStateSeen)
		if err != nil {
			return importer.ImportResult{}, fmt.Errorf("read state seen %s: %w", synthetic, err)
		}
		if seen {
			return importer.ImportResult{
				SessionID: synthetic,
				RawHash:   hash,
				RawSize:   size,
				Skipped:   true,
			}, nil
		}
	}

	sessions, err := readDatabase(ctx, path)
	if err != nil {
		return importer.ImportResult{}, fmt.Errorf("read %s: %w", path, err)
	}

	imported := 0
	noUsageSkipped := 0
	for _, src := range sessions {
		if err := ctx.Err(); err != nil {
			return importer.ImportResult{}, err
		}
		if src.malformed > 0 {
			log.Warn("opencode: malformed JSON rows dropped",
				"session", src.id,
				"count", src.malformed,
				"first", src.firstBad,
			)
		}
		if err := session.ValidateID(src.id); err != nil {
			log.Warn("opencode: session id rejected", "session", src.id, "err", err)
			continue
		}

		sess, turns, tools, lines, state, err := projectSession(src)
		if err != nil {
			return importer.ImportResult{}, fmt.Errorf("project session %s: %w", src.id, err)
		}
		projHash, projSize := importerutil.HashProjectedLines(lines)

		if !opts.Overwrite {
			prev, found, err := sink.LastHash(ctx, src.id)
			if err != nil {
				return importer.ImportResult{}, fmt.Errorf("read last hash %s: %w", src.id, err)
			}
			if found && prev == projHash {
				continue
			}
			if _, ok, err := importpolicy.PreviouslySkippedNoUsage(ctx, sink, src.id, projHash, projSize); err != nil {
				return importer.ImportResult{}, fmt.Errorf("read import skip %s: %w", src.id, err)
			} else if ok {
				noUsageSkipped++
				continue
			}
		}

		if importpolicy.ClassifyForImport(state) == importpolicy.DecisionSkipNoUsage {
			if _, err := importpolicy.RecordNoUsageSkip(ctx, sink, src.id, projHash, projSize); err != nil {
				return importer.ImportResult{}, fmt.Errorf("record import skip %s: %w", src.id, err)
			}
			noUsageSkipped++
			continue
		}

		sess.ProjectionVersion = session.ProjectionVersion
		sess.Agent = Name
		sess.DeviceID = device.IDOnce()
		sess.Profile = session.ProfileOrDefault(opts.Profile)
		sess.Kinds = sessionkind.Classify(turns, importerutil.ToolNames(tools))

		started := sess.StartedAt
		if started.IsZero() {
			started = time.Unix(0, 0).UTC()
		}
		err = rawlock.With(src.id, func() error {
			rawPath, rawHash, rawSize, perr := importerutil.PreserveProjectedJSONL(Name, src.id, started, lines)
			if perr != nil {
				return fmt.Errorf("preserve projected raw %s: %w", src.id, perr)
			}
			sess.RawPath = rawPath
			sess.RawHash = rawHash
			sess.RawSize = rawSize
			projectid.Apply(&sess)
			if perr = sink.WriteSession(ctx, sess, tools, turns, projHash); perr != nil {
				return fmt.Errorf("write session %s: %w", src.id, perr)
			}
			return nil
		})
		if err != nil {
			return importer.ImportResult{}, err
		}
		imported++
	}

	if err := importer.RecordSkip(ctx, sink, synthetic, hash, importer.SkipReasonStateSeen); err != nil {
		return importer.ImportResult{}, fmt.Errorf("record state seen %s: %w", synthetic, err)
	}
	if imported == 0 && noUsageSkipped > 0 {
		return importpolicy.ImportSkippedNoUsageResult(synthetic, hash, size), nil
	}
	return importer.ImportResult{
		SessionID: synthetic,
		RawHash:   hash,
		RawSize:   size,
		Skipped:   false,
		Synthetic: true,
	}, nil
}
