package opencode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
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
	synthetic, err := databaseMarker(path)
	if err != nil {
		return importer.ImportResult{}, err
	}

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

	imported := 0
	noUsageSkipped := 0
	err = forEachSession(ctx, path, func(src sourceSession) error {
		if err := ctx.Err(); err != nil {
			return err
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
			return nil
		}

		sess, turns, tools, lines, state, err := projectSession(src)
		if err != nil {
			return fmt.Errorf("project session %s: %w", src.id, err)
		}
		projHash, projSize := importerutil.HashProjectedLines(lines)

		if !opts.Overwrite {
			prev, found, err := sink.LastHash(ctx, src.id)
			if err != nil {
				return fmt.Errorf("read last hash %s: %w", src.id, err)
			}
			if found && prev == projHash {
				return nil
			}
			if _, ok, err := importpolicy.PreviouslySkippedNoUsage(ctx, sink, src.id, projHash, projSize); err != nil {
				return fmt.Errorf("read import skip %s: %w", src.id, err)
			} else if ok {
				noUsageSkipped++
				return nil
			}
		}

		if importpolicy.ClassifyForImport(state) == importpolicy.DecisionSkipNoUsage {
			if _, err := importpolicy.RecordNoUsageSkip(ctx, sink, src.id, projHash, projSize); err != nil {
				return fmt.Errorf("record import skip %s: %w", src.id, err)
			}
			noUsageSkipped++
			return nil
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
			return err
		}
		imported++
		return nil
	})
	if err != nil {
		return importer.ImportResult{}, err
	}

	if err := importer.RecordSkip(ctx, sink, synthetic, hash, importer.SkipReasonStateSeen); err != nil {
		return importer.ImportResult{}, fmt.Errorf("record state seen %s: %w", synthetic, err)
	}
	if imported == 0 && noUsageSkipped > 0 {
		return importpolicy.ImportSkippedNoUsageResult(synthetic, hash, size), nil
	}
	if imported == 0 {
		return importer.ImportResult{
			SessionID: synthetic,
			RawHash:   hash,
			RawSize:   size,
			Skipped:   true,
			Synthetic: true,
		}, nil
	}
	return importer.ImportResult{
		SessionID: synthetic,
		RawHash:   hash,
		RawSize:   size,
		Skipped:   false,
		Synthetic: true,
	}, nil
}

// databaseMarker identifies one source file across content changes. The
// stored hash is the latest import, so restoring an older copy of the same
// file is not treated as already seen.
func databaseMarker(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("abs %s: %w", path, err)
	}
	sum := sha256.Sum256([]byte(filepath.Clean(abs)))
	return "opencode-db-" + hex.EncodeToString(sum[:])[:12], nil
}
