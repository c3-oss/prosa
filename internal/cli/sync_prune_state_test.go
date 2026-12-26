package cli

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/pkg/importer"
	"github.com/c3-oss/prosa/pkg/session"
)

func TestPushRecordsPushedState(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSession(t, ctx, "dev", "s1")
	require.NoError(t, fx.store.RecordSync(ctx, "s1", "h-s1"))
	fx.fake.pushRawURI = "s3://bucket/dev/claude-code/s1.jsonl"

	outcome, err := fx.pusher.pushSession(ctx, "s1")
	require.NoError(t, err)
	require.Equal(t, pushImported, outcome)

	var pushedHash, remoteURI string
	require.NoError(t, fx.store.DB().QueryRowContext(
		ctx,
		`SELECT pushed_hash, remote_uri FROM sync_state WHERE session_id = 's1'`,
	).Scan(&pushedHash, &remoteURI))
	require.Equal(t, "h-s1", pushedHash)
	require.Equal(t, "s3://bucket/dev/claude-code/s1.jsonl", remoteURI)
}

func TestPushAlreadyHashedRecordsPushedState(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSession(t, ctx, "dev", "s1")
	require.NoError(t, fx.store.RecordSync(ctx, "s1", "h-s1"))
	fx.fake.pushSkippedID["s1"] = true

	outcome, err := fx.pusher.pushSession(ctx, "s1")
	require.NoError(t, err)
	require.Equal(t, pushAlreadyHashed, outcome)

	var pushedHash string
	require.NoError(t, fx.store.DB().QueryRowContext(
		ctx,
		`SELECT pushed_hash FROM sync_state WHERE session_id = 's1'`,
	).Scan(&pushedHash))
	require.Equal(t, "h-s1", pushedHash)
}

// The server has other bytes than this device, so what it confirmed before is over.
func TestPushOfAnOlderVersionIsNotConfirmed(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSession(t, ctx, "dev", "s1")
	require.NoError(t, fx.store.RecordSync(ctx, "s1", "h-s1"))
	require.NoError(t, fx.store.RecordPushed(ctx, "s1", "h-s1", "s3://bucket/s1"))
	fx.fake.pushOutdated = true

	counts, err := reconcileWithServer(ctx, fx.pusher, "dev", importer.ImportOptions{}, reconcileHooks{})
	require.NoError(t, err)
	require.Equal(t, 1, counts.skipped)
	require.Equal(t, 1, fx.fake.pushCalls)
	require.Equal(t, "skipped", pushStatusString(pushSkippedOutdated))
	require.True(t, pushCountsAsSkipped(pushSkippedOutdated))

	var pushed bool
	require.NoError(t, fx.store.DB().QueryRowContext(
		ctx,
		`SELECT pushed_hash IS NOT NULL FROM sync_state WHERE session_id = 's1'`,
	).Scan(&pushed))
	require.False(t, pushed)
}

func TestPushSkipsPrunedSession(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSession(t, ctx, "dev", "s1")
	ok, err := fx.store.MarkPruned(ctx, "s1", "h-s1")
	require.NoError(t, err)
	require.True(t, ok)

	outcome, err := fx.pusher.pushSession(ctx, "s1")
	require.NoError(t, err)
	require.Equal(t, pushSkippedPruned, outcome)
	require.Zero(t, fx.fake.pushCalls)
}

func TestReconcileExcludesPrunedSessions(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSession(t, ctx, "dev", "s1")
	fx.addSession(t, ctx, "dev", "s2")
	ok, err := fx.store.MarkPruned(ctx, "s1", "h-s1")
	require.NoError(t, err)
	require.True(t, ok)

	// Server reports s1 with a divergent hash and a stale projection —
	// normally the strongest re-push triggers. Pruned wins.
	fx.fake.manifestPages[""] = &prosav1.ManifestResponse{
		Entries: []*prosav1.ManifestEntry{
			{Id: "s1", RawHash: "stale", LastSyncedAt: timestamppb.Now(), ProjectionVersion: 1},
		},
	}

	counts, err := reconcileWithServer(ctx, fx.pusher, "dev", importer.ImportOptions{}, reconcileHooks{})
	require.NoError(t, err)
	require.Equal(t, 1, counts.sent, "only the live session is pushed")
	require.Len(t, fx.fake.pushed, 1)
	require.Equal(t, "s2", fx.fake.pushed[0].Session.Id)
}

func TestReconcileExcludesPrunedEvenWithOverwrite(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSession(t, ctx, "dev", "s1")
	ok, err := fx.store.MarkPruned(ctx, "s1", "h-s1")
	require.NoError(t, err)
	require.True(t, ok)
	fx.fake.manifestPages[""] = &prosav1.ManifestResponse{}

	counts, err := reconcileWithServer(ctx, fx.pusher, "dev",
		importer.ImportOptions{Overwrite: true}, reconcileHooks{})
	require.NoError(t, err)
	require.Zero(t, counts.sent)
	require.Empty(t, fx.fake.pushed)
}

func TestReconcileBackfillsPushedState(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSession(t, ctx, "dev", "s1")
	require.NoError(t, fx.store.RecordSync(ctx, "s1", "h-s1"))

	// Server already converged (pushed before push state existed locally).
	// The manifest time is historical. Backfill must keep it: stamping
	// time.Now() would hide this session from the week-long advisory grace.
	pushedAt := time.Now().Add(-40 * 24 * time.Hour).UTC()
	fx.fake.manifestPages[""] = &prosav1.ManifestResponse{
		Entries: []*prosav1.ManifestEntry{
			{Id: "s1", RawHash: "h-s1", LastSyncedAt: timestamppb.New(pushedAt), ProjectionVersion: int32(session.ProjectionVersion)},
		},
	}

	counts, err := reconcileWithServer(ctx, fx.pusher, "dev", importer.ImportOptions{}, reconcileHooks{})
	require.NoError(t, err)
	require.Zero(t, counts.sent)

	var pushedHash, pushedAtRaw string
	require.NoError(t, fx.store.DB().QueryRowContext(
		ctx,
		`SELECT pushed_hash, pushed_at FROM sync_state WHERE session_id = 's1'`,
	).Scan(&pushedHash, &pushedAtRaw))
	require.Equal(t, "h-s1", pushedHash)
	gotAt, err := time.Parse(time.RFC3339Nano, pushedAtRaw)
	require.NoError(t, err)
	require.WithinDuration(t, pushedAt, gotAt, time.Second)

	adv, _, err := fx.store.PruneAdvisory(ctx, "dev",
		time.Now().UTC().Add(24*time.Hour), time.Now().UTC().Add(-7*24*time.Hour))
	require.NoError(t, err)
	require.Equal(t, 1, adv)
}

// Prune asks the organization of the login, so what is in another one is not
// offered.
func TestReconcileLeavesOutWhatIsElsewhere(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSession(t, ctx, "dev", "s1")
	require.NoError(t, fx.store.RecordSync(ctx, "s1", "h-s1"))
	require.NoError(t, fx.store.RecordPushed(ctx, "s1", "h-s1", ""))
	prunable := func() int {
		later := time.Now().UTC().Add(24 * time.Hour)
		n, _, err := fx.store.PruneAdvisory(ctx, "dev", later, later)
		require.NoError(t, err)
		return n
	}
	require.Equal(t, 1, prunable())

	entry := &prosav1.ManifestEntry{Id: "s1", Elsewhere: true}
	fx.fake.manifestPages[""] = &prosav1.ManifestResponse{Entries: []*prosav1.ManifestEntry{entry}}
	counts, err := reconcileWithServer(ctx, fx.pusher, "dev", importer.ImportOptions{}, reconcileHooks{})
	require.NoError(t, err)
	require.Empty(t, fx.fake.pushed)
	require.Equal(t, 1, counts.elsewhere)
	require.Zero(t, prunable())

	entry.Elsewhere, entry.RawHash, entry.ProjectionVersion = false, "h-s1", int32(session.ProjectionVersion)
	_, err = reconcileWithServer(ctx, fx.pusher, "dev", importer.ImportOptions{}, reconcileHooks{})
	require.NoError(t, err)
	require.Equal(t, 1, prunable(), "back in the first organization")
}

// What another person sent from this computer is not sent again to be refused.
func TestReconcileLeavesWhatAnotherPersonSent(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSession(t, ctx, "dev", "theirs")
	fx.addSession(t, ctx, "dev", "mine")
	fx.fake.taken = []string{"theirs"}
	counts, err := reconcileWithServer(ctx, fx.pusher, "dev", importer.ImportOptions{}, reconcileHooks{})
	require.NoError(t, err)
	require.Equal(t, 1, counts.elsewhere)
	require.Zero(t, counts.errs)
	require.Equal(t, 1, counts.sent)

	// From another computer the server tells it only when it is sent.
	fx.addSession(t, ctx, "dev", "copied")
	fx.fake.pushErr = connect.NewError(connect.CodeAlreadyExists, errors.New("under another person"))
	counts, err = reconcileWithServer(ctx, fx.pusher, "dev", importer.ImportOptions{}, reconcileHooks{})
	require.NoError(t, err)
	require.Zero(t, counts.skipped)
	require.Greater(t, counts.elsewhere, 1)

	outcome, err := fx.pusher.pushChunkError(connect.NewError(connect.CodeAlreadyExists, errors.New("under another person")))
	require.NoError(t, err)
	require.Equal(t, pushSkippedElsewhere, outcome)
}

func TestSyncSummaryShowsPruneAdvisory(t *testing.T) {
	counts := &syncCounts{prunableCount: 3, prunableBytes: 5 * 1024 * 1024 * 1024}

	_, stderr := captureStdoutStderr(t, counts.printSummary)
	require.Contains(t, stderr, "Prune:    3 sessions (5.0 GiB) already on the server")
	require.Contains(t, stderr, "run `prosa prune` to reclaim disk")

	_, stderrTTY := captureStdoutStderr(t, counts.printSummaryTTY)
	require.Contains(t, stderrTTY, "3 sessions (5.0 GiB) already on the server")
}

func TestSyncSummaryOmitsPruneAdvisoryWhenZero(t *testing.T) {
	counts := &syncCounts{}
	_, stderr := captureStdoutStderr(t, counts.printSummary)
	require.NotContains(t, stderr, "Prune:")
}

func TestSyncJSONSummaryCarriesPrunable(t *testing.T) {
	var buf bytes.Buffer
	emitSyncJSONSummary(&buf, &syncCounts{prunableCount: 2, prunableBytes: 4096})
	require.Contains(t, buf.String(), `"prunable_sessions":2`)
	require.Contains(t, buf.String(), `"prunable_bytes":4096`)

	buf.Reset()
	emitSyncJSONSummary(&buf, &syncCounts{})
	require.Contains(t, buf.String(), `"prunable_sessions":0`,
		"zero counts stay in the payload for a stable shape")
}
