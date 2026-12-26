package cli

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/store"
	"github.com/c3-oss/prosa/pkg/importer"
)

// reconcileCounts aggregates the catch-up phase results.
type reconcileCounts struct {
	sent, skipped, errs int
	localTotal          int
	remoteTotal         int
	elsewhere           int
}

// reconcileHooks drives interactive progress for the catch-up phase.
// Both callbacks are optional and nil-safe.
type reconcileHooks struct {
	onPlan func(total int)
	// onStep reports one catch-up push. err carries the real push error for
	// pushFailed outcomes so the UI can surface the server's message instead
	// of a generic "push failed"; it is nil for successful/skipped outcomes.
	onStep func(done, total int, sid string, outcome pushOutcome, err error)
}

// reconcileWithServer pushes any local session missing remotely or with a
// diverged raw_hash. With opts.Overwrite every session is re-pushed regardless.
func reconcileWithServer(
	ctx context.Context,
	push *pusher,
	deviceID string,
	opts importer.ImportOptions,
	hooks reconcileHooks,
) (reconcileCounts, error) {
	var counts reconcileCounts
	if push == nil {
		return counts, nil
	}

	serverHas, err := fetchServerManifest(ctx, push, false)
	if err != nil {
		return counts, err
	}
	for _, remote := range serverHas {
		if !remote.Elsewhere {
			counts.remoteTotal++
		}
	}

	local, err := push.store.ListSessionsManifest(ctx, deviceID, "", 0)
	if err != nil {
		return counts, fmt.Errorf("list local manifest: %w", err)
	}
	counts.localTotal = len(local)
	if err := markTaken(ctx, push, local, serverHas); err != nil {
		return counts, err
	}

	var work []string
	backfill := map[string]store.PushedBackfill{}
	prunedExcluded := 0
	for _, row := range local {
		if row.Pruned {
			// No local raw to read; the server copy was confirmed at prune
			// time. Excluded even under --overwrite.
			prunedExcluded++
			continue
		}
		remote, ok := serverHas[row.ID]
		if remote.Elsewhere {
			counts.elsewhere++
			// Prune asks as this login, which does not have it.
			if row.PushedHash != "" {
				backfill[row.ID] = store.PushedBackfill{}
			}
			continue
		}
		staleProjection := ok && remote.ProjectionVersion < row.ProjectionVersion
		if opts.Overwrite || !ok || remote.RawHash != row.RawHash || staleProjection {
			work = append(work, row.ID)
			continue
		}
		// Converged on the server but not recorded locally: sessions pushed
		// before push state existed. Backfill so prune can see them. Keep
		// the server's timestamp — time.Now() would hide the backlog from
		// the advisory for a week.
		if row.PushedHash != row.RawHash {
			backfill[row.ID] = store.PushedBackfill{Hash: row.RawHash, At: remote.LastSyncedAt}
		}
	}

	if prunedExcluded > 0 {
		push.log().InfoContext(ctx, "reconcile: pruned sessions excluded", "count", prunedExcluded)
	}
	if len(backfill) > 0 {
		if berr := push.store.RecordPushedBatch(ctx, backfill); berr != nil {
			push.log().WarnContext(ctx, "record pushed backfill", "err", berr)
		}
	}

	if hooks.onPlan != nil {
		hooks.onPlan(len(work))
	}

	if len(work) == 0 {
		push.log().InfoContext(ctx, "reconcile: converged",
			"device", deviceID, "local", counts.localTotal, "remote", counts.remoteTotal)
		return counts, nil
	}

	push.log().InfoContext(ctx, "reconcile: catching up",
		"device", deviceID, "to_push", len(work),
		"local", counts.localTotal, "remote", counts.remoteTotal)

	for i, sid := range work {
		if ctx.Err() != nil {
			return counts, ctx.Err()
		}
		outcome, perr := push.pushSession(ctx, sid)
		switch outcome {
		case pushImported:
			counts.sent++
		case pushAlreadyHashed, pushSkippedNoUsage, pushSkippedPruned, pushSkippedOutdated:
			counts.skipped++
		case pushSkippedElsewhere:
			counts.elsewhere++
		case pushFailed:
			counts.errs++
			push.log().WarnContext(ctx, "reconcile push failed", "session", sid, "err", perr)
		case pushSkippedRemoteUnavailable:
			if hooks.onStep != nil {
				hooks.onStep(i+1, len(work), sid, outcome, perr)
			}
			return counts, nil
		}
		if hooks.onStep != nil {
			hooks.onStep(i+1, len(work), sid, outcome, perr)
		}
	}
	return counts, nil
}

// fetchServerManifest pages the Manifest RPC (page size 1000) until exhausted.
type serverManifestRow struct {
	RawHash           string
	ProjectionVersion int
	LastSyncedAt      time.Time
	Elsewhere         bool // under another login
}

// askLimit is how many sessions the server answers for at a time.
const askLimit = 5000

// markTaken adds to the manifest the sessions that are on the server from another
// login, so that they are not sent again and again to be refused. A server that
// does not know the question names none.
func markTaken(ctx context.Context, push *pusher, local []store.ManifestRow, serverHas map[string]serverManifestRow) error {
	var ask []string
	for _, row := range local {
		if _, ok := serverHas[row.ID]; !ok && !row.Pruned {
			ask = append(ask, row.ID)
		}
	}
	for ids := range slices.Chunk(ask, askLimit) {
		resp, err := push.client.Manifest(ctx, connect.NewRequest(&prosav1.ManifestRequest{AskIds: ids}))
		if err != nil {
			if isRemoteUnavailable(err) {
				push.markRemoteUnavailable(err)
			}
			return fmt.Errorf("manifest rpc: %w", err)
		}
		for _, e := range resp.Msg.Entries {
			if e.Elsewhere {
				serverHas[e.Id] = serverManifestRow{Elsewhere: true}
			}
		}
	}
	return nil
}

func fetchServerManifest(ctx context.Context, push *pusher, onlyCompares bool) (map[string]serverManifestRow, error) {
	out := map[string]serverManifestRow{}
	after := ""
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		resp, err := push.client.Manifest(ctx, connect.NewRequest(&prosav1.ManifestRequest{
			AfterId:      after,
			Limit:        1000,
			OnlyCompares: onlyCompares,
		}))
		if err != nil {
			if isRemoteUnavailable(err) {
				push.markRemoteUnavailable(err)
				return nil, fmt.Errorf("manifest rpc: %w", err)
			}
			return nil, fmt.Errorf("manifest rpc: %w", err)
		}
		for _, e := range resp.Msg.Entries {
			row := serverManifestRow{
				RawHash:           e.RawHash,
				ProjectionVersion: int(e.ProjectionVersion),
				Elsewhere:         e.Elsewhere,
			}
			if e.LastSyncedAt != nil {
				row.LastSyncedAt = e.LastSyncedAt.AsTime()
			}
			out[e.Id] = row
		}
		if resp.Msg.NextAfterId == "" {
			return out, nil
		}
		after = resp.Msg.NextAfterId
	}
}

func foldReconcile(counts *syncCounts, rc reconcileCounts, err error, push *pusher) {
	if err != nil {
		if push != nil && (push.remoteUnavailable || isRemoteUnavailable(err)) {
			counts.recordRemoteUnavailable(push)
			return
		}
		logger := slog.Default()
		if push != nil {
			logger = push.log()
		}
		logger.Warn("reconcile failed", "err", err)
		counts.reconcileErr = err
	}
	if push != nil && push.remoteUnavailable {
		counts.recordRemoteUnavailable(push)
		return
	}
	counts.catchUpSent = rc.sent
	counts.catchUpSkip = rc.skipped
	counts.catchUpErr = rc.errs
	counts.reconcileRan = true
	counts.localTotal = rc.localTotal
	counts.remoteTotal = rc.remoteTotal
	counts.elsewhere = rc.elsewhere
}

func runSyncReconcile(ctx context.Context, push *pusher, deviceID string, counts *syncCounts, opts importer.ImportOptions) {
	if push == nil {
		return
	}
	if push.remoteUnavailable {
		counts.recordRemoteUnavailable(push)
		return
	}
	hooks := reconcileHooks{
		onStep: func(done, total int, _ string, _ pushOutcome, _ error) {
			if done == total || done%25 == 0 {
				slog.Info("reconcile progress",
					"done", done, "total", total)
			}
		},
	}
	rc, err := reconcileWithServer(ctx, push, deviceID, opts, hooks)
	foldReconcile(counts, rc, err, push)
}
