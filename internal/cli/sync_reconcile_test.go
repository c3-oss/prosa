package cli

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/store"
	"github.com/c3-oss/prosa/pkg/importer"
	"github.com/c3-oss/prosa/pkg/session"
)

// fakeSessionsClient implements just enough of the SessionsService client
// for the reconcile tests: Manifest returns a canned response keyed by
// AfterId, and Push records every call so the test can assert which
// sessions were sent. The other RPCs are left unimplemented.
type fakeSessionsClient struct {
	// manifestPages maps after_id ("" for first page) → response.
	manifestPages map[string]*prosav1.ManifestResponse
	// taken are sessions that another person sent from this computer.
	taken         []string
	manifestErr   error
	pushed        []*prosav1.PushRequest
	pushCalls     int
	pushErr       error
	pushSkippedID map[string]bool // sessions for which Push returns Skipped=true
	pushOutdated  bool            // every Push finds a later version on the server
	pushRawURI    string          // raw_uri returned on every Push response
}

func (f *fakeSessionsClient) ConfirmRaw(context.Context, *connect.Request[prosav1.ConfirmRawRequest]) (*connect.Response[prosav1.ConfirmRawResponse], error) {
	return connect.NewResponse(&prosav1.ConfirmRawResponse{Held: true}), nil
}

func (f *fakeSessionsClient) Push(_ context.Context, req *connect.Request[prosav1.PushRequest]) (*connect.Response[prosav1.PushResponse], error) {
	f.pushCalls++
	if f.pushErr != nil {
		return nil, f.pushErr
	}
	f.pushed = append(f.pushed, req.Msg)
	skipped := f.pushOutdated || (req.Msg.Session != nil && f.pushSkippedID[req.Msg.Session.Id])
	return connect.NewResponse(&prosav1.PushResponse{Skipped: skipped, Outdated: f.pushOutdated, RawUri: f.pushRawURI}), nil
}

func (f *fakeSessionsClient) PushChunk(_ context.Context, _ *connect.Request[prosav1.PushChunkRequest]) (*connect.Response[prosav1.PushChunkResponse], error) {
	return nil, errors.New("not implemented")
}

func (f *fakeSessionsClient) List(_ context.Context, _ *connect.Request[prosav1.ListRequest]) (*connect.Response[prosav1.ListResponse], error) {
	return nil, errors.New("not implemented")
}

func (f *fakeSessionsClient) Get(_ context.Context, _ *connect.Request[prosav1.GetRequest]) (*connect.Response[prosav1.GetResponse], error) {
	return nil, errors.New("not implemented")
}

func (f *fakeSessionsClient) Search(_ context.Context, _ *connect.Request[prosav1.SearchRequest]) (*connect.Response[prosav1.SearchResponse], error) {
	return nil, errors.New("not implemented")
}

func (f *fakeSessionsClient) GetRaw(_ context.Context, _ *connect.Request[prosav1.GetRawRequest]) (*connect.Response[prosav1.GetRawResponse], error) {
	return nil, errors.New("not implemented")
}

func (f *fakeSessionsClient) SetPrivate(_ context.Context, _ *connect.Request[prosav1.SetPrivateRequest]) (*connect.Response[prosav1.SetPrivateResponse], error) {
	return nil, errors.New("not implemented")
}

func (f *fakeSessionsClient) ListChildren(_ context.Context, _ *connect.Request[prosav1.ListChildrenRequest]) (*connect.Response[prosav1.ListChildrenResponse], error) {
	return nil, errors.New("not implemented")
}

func (f *fakeSessionsClient) Manifest(_ context.Context, req *connect.Request[prosav1.ManifestRequest]) (*connect.Response[prosav1.ManifestResponse], error) {
	if f.manifestErr != nil {
		return nil, f.manifestErr
	}
	if len(req.Msg.AskIds) > 0 {
		out := &prosav1.ManifestResponse{}
		for _, id := range f.taken {
			if slices.Contains(req.Msg.AskIds, id) {
				out.Entries = append(out.Entries, &prosav1.ManifestEntry{Id: id, Elsewhere: true})
			}
		}
		return connect.NewResponse(out), nil
	}
	resp, ok := f.manifestPages[req.Msg.AfterId]
	if !ok {
		// Page that wasn't programmed → treat as empty (end of stream).
		return connect.NewResponse(&prosav1.ManifestResponse{}), nil
	}
	return connect.NewResponse(resp), nil
}

type reconcileFixture struct {
	dir    string
	store  *store.Store
	fake   *fakeSessionsClient
	pusher *pusher
}

func newReconcileFixture(t *testing.T, deviceID string) *reconcileFixture {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	t.Setenv("PROSA_HOME", filepath.Join(dir, "prosa-home"))
	s, err := store.Open(ctx, filepath.Join(dir, "store.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })

	require.NoError(t, s.UpsertDevice(ctx, store.Device{
		ID:              deviceID,
		Hostname:        "host",
		MachineID:       "m",
		FriendlyName:    "fixture",
		FingerprintedAt: time.Now().UTC(),
	}))

	fake := &fakeSessionsClient{
		manifestPages: map[string]*prosav1.ManifestResponse{},
		pushSkippedID: map[string]bool{},
	}
	return &reconcileFixture{
		dir:    dir,
		store:  s,
		fake:   fake,
		pusher: &pusher{client: fake, store: s, server: "http://localhost:7070"},
	}
}

func (f *reconcileFixture) addSession(t *testing.T, ctx context.Context, deviceID, id string) {
	t.Helper()
	rawPath := f.writeRaw(t, "claude-code", id+".jsonl", "raw-"+id)
	sess := session.Session{
		ID:             id,
		Agent:          "claude-code",
		DeviceID:       deviceID,
		StartedAt:      time.Now().UTC(),
		LastActivityAt: time.Now().UTC(),
		RawPath:        rawPath,
		RawHash:        "h-" + id,
		RawSize:        int64(len("raw-" + id)),
		Usage:          &session.TokenUsage{TotalTokens: 1},
	}
	require.NoError(t, f.store.UpsertSession(ctx, sess, nil))
}

// addSessionMissingRaw registers a session whose raw file does not exist on disk.
func (f *reconcileFixture) addSessionMissingRaw(t *testing.T, ctx context.Context, deviceID, id string) {
	t.Helper()
	rawPath := f.rawPath(t, "claude-code", "ghost", id+".jsonl")
	sess := session.Session{
		ID:             id,
		Agent:          "claude-code",
		DeviceID:       deviceID,
		StartedAt:      time.Now().UTC(),
		LastActivityAt: time.Now().UTC(),
		RawPath:        rawPath, // does not exist
		RawHash:        "h-" + id,
		RawSize:        0,
		Usage:          &session.TokenUsage{TotalTokens: 1},
	}
	require.NoError(t, f.store.UpsertSession(ctx, sess, nil))
}

func TestReconcileUsesStoredProjectionVersionForHistoricalSessions(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSession(t, ctx, "dev", "historical")
	sess, err := fx.store.GetSession(ctx, "historical")
	require.NoError(t, err)
	sess.ProjectionVersion = session.ProjectionVersion - 1
	require.NoError(t, fx.store.UpsertSession(ctx, sess, nil))
	fx.fake.manifestPages[""] = &prosav1.ManifestResponse{Entries: []*prosav1.ManifestEntry{
		{Id: sess.ID, RawHash: sess.RawHash, ProjectionVersion: int32(sess.ProjectionVersion)},
	}}
	counts, err := reconcileWithServer(ctx, fx.pusher, "dev", importer.ImportOptions{}, reconcileHooks{})
	require.NoError(t, err)
	require.Zero(t, counts.sent)
	require.Zero(t, fx.fake.pushCalls)
}

func (f *reconcileFixture) writeRaw(t *testing.T, agent, name, body string) string {
	t.Helper()
	rawPath := f.rawPath(t, agent, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(rawPath), 0o755))
	require.NoError(t, os.WriteFile(rawPath, []byte(body), 0o644))
	return rawPath
}

func (f *reconcileFixture) rawPath(t *testing.T, agent string, elems ...string) string {
	t.Helper()
	root, err := paths.RawRoot(agent)
	require.NoError(t, err)
	parts := append([]string{root}, elems...)
	return filepath.Join(parts...)
}

func TestSafeRawPathForPushAllowsRawRootFile(t *testing.T) {
	fx := newReconcileFixture(t, "dev")
	rawPath := fx.writeRaw(t, "codex", "s1.jsonl", "raw-s1")

	got, err := safeRawPathForPush("codex", rawPath)
	require.NoError(t, err)
	want, err := filepath.EvalSymlinks(rawPath)
	require.NoError(t, err)
	require.Equal(t, filepath.Clean(want), got)
}

func TestSafeRawPathForPushRejectsOutsideRawRoot(t *testing.T) {
	fx := newReconcileFixture(t, "dev")
	require.NoError(t, os.MkdirAll(fx.rawPath(t, "codex"), 0o755))
	rawPath := filepath.Join(fx.dir, "outside.jsonl")
	require.NoError(t, os.WriteFile(rawPath, []byte("secret"), 0o644))

	_, err := safeRawPathForPush("codex", rawPath)
	require.ErrorContains(t, err, "outside raw root")
}

func TestSafeRawPathForPushRejectsSymlinkEscape(t *testing.T) {
	fx := newReconcileFixture(t, "dev")
	root := fx.rawPath(t, "codex")
	require.NoError(t, os.MkdirAll(root, 0o755))
	target := filepath.Join(fx.dir, "secret.jsonl")
	require.NoError(t, os.WriteFile(target, []byte("secret"), 0o644))
	link := filepath.Join(root, "linked.jsonl")
	require.NoError(t, os.Symlink(target, link))

	_, err := safeRawPathForPush("codex", link)
	require.ErrorContains(t, err, "outside raw root")
}

func TestReconcileMissingPushed(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSession(t, ctx, "dev", "s1")
	fx.addSession(t, ctx, "dev", "s2")

	// Server has nothing → both should be pushed.
	fx.fake.manifestPages[""] = &prosav1.ManifestResponse{}

	counts, err := reconcileWithServer(ctx, fx.pusher, "dev", importer.ImportOptions{}, reconcileHooks{})
	require.NoError(t, err)
	require.Equal(t, 2, counts.sent)
	require.Equal(t, 0, counts.skipped)
	require.Equal(t, 0, counts.errs)
	require.Equal(t, 2, counts.localTotal)
	require.Equal(t, 0, counts.remoteTotal)
	require.Len(t, fx.fake.pushed, 2)
}

// TestReconcileUsesPusherLogger asserts the catch-up phase writes through
// the pusher's scoped logger and never touches the process-global slog
// default. This is what lets the interactive TTY path silence reconcile
// chatter (issue #75) without swapping slog.SetDefault for the whole
// process.
func TestReconcileUsesPusherLogger(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSession(t, ctx, "dev", "s1")
	fx.fake.manifestPages[""] = &prosav1.ManifestResponse{}

	var scoped bytes.Buffer
	fx.pusher.logger = slog.New(slog.NewTextHandler(&scoped, nil))

	// Trip the global default; if reconcile leaks onto it the test fails.
	var global bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&global, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	_, err := reconcileWithServer(ctx, fx.pusher, "dev", importer.ImportOptions{}, reconcileHooks{})
	require.NoError(t, err)

	require.Contains(t, scoped.String(), "reconcile: catching up")
	require.Empty(t, global.String(), "reconcile must not write to the global slog default")
}

// onStep must carry the real push error for pushFailed outcomes so the
// interactive spinner can show the server's message instead of a generic
// "push failed". See issue #71.
func TestReconcileOnStepCarriesPushError(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSession(t, ctx, "dev", "s1")
	fx.fake.manifestPages[""] = &prosav1.ManifestResponse{}
	fx.fake.pushErr = errors.New("session 7e3 violates manifest")

	var gotOutcome pushOutcome
	var gotErr error
	_, err := reconcileWithServer(ctx, fx.pusher, "dev", importer.ImportOptions{}, reconcileHooks{
		onStep: func(_, _ int, _ string, outcome pushOutcome, e error) {
			gotOutcome = outcome
			gotErr = e
		},
	})
	require.NoError(t, err)
	require.Equal(t, pushFailed, gotOutcome)
	require.Error(t, gotErr)
	require.Contains(t, gotErr.Error(), "violates manifest")
}

func TestReconcileDivergentPushed(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSession(t, ctx, "dev", "s1")
	fx.addSession(t, ctx, "dev", "s2")

	// Server has s1 with a stale hash, s2 with the same hash.
	fx.fake.manifestPages[""] = &prosav1.ManifestResponse{
		Entries: []*prosav1.ManifestEntry{
			{Id: "s1", RawHash: "stale", LastSyncedAt: timestamppb.Now(), ProjectionVersion: int32(session.ProjectionVersion)},
			{Id: "s2", RawHash: "h-s2", LastSyncedAt: timestamppb.Now(), ProjectionVersion: int32(session.ProjectionVersion)},
		},
	}

	counts, err := reconcileWithServer(ctx, fx.pusher, "dev", importer.ImportOptions{}, reconcileHooks{})
	require.NoError(t, err)
	require.Equal(t, 1, counts.sent) // only s1 re-pushed
	require.Equal(t, 0, counts.skipped)
	require.Equal(t, 0, counts.errs)
	require.Equal(t, 2, counts.localTotal)
	require.Equal(t, 2, counts.remoteTotal)
	require.Len(t, fx.fake.pushed, 1)
	require.Equal(t, "s1", fx.fake.pushed[0].Session.Id)
}

// TestReconcileOverwriteEnqueuesConverged asserts that --overwrite
// degenerates the divergence predicate to "always enqueue": every local
// session is re-pushed even when the remote already has a matching
// hash and projection version. This is how `prosa sync --overwrite`
// refreshes a converged remote from local state.
func TestReconcileOverwriteEnqueuesConverged(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSession(t, ctx, "dev", "s1")
	fx.addSession(t, ctx, "dev", "s2")

	// Server already converged: same hashes and current projection.
	fx.fake.manifestPages[""] = &prosav1.ManifestResponse{
		Entries: []*prosav1.ManifestEntry{
			{Id: "s1", RawHash: "h-s1", LastSyncedAt: timestamppb.Now(), ProjectionVersion: int32(session.ProjectionVersion)},
			{Id: "s2", RawHash: "h-s2", LastSyncedAt: timestamppb.Now(), ProjectionVersion: int32(session.ProjectionVersion)},
		},
	}

	counts, err := reconcileWithServer(ctx, fx.pusher, "dev",
		importer.ImportOptions{Overwrite: true}, reconcileHooks{})
	require.NoError(t, err)
	require.Equal(t, 2, counts.sent,
		"overwrite must re-push both sessions even when remote has matching hashes")
	require.Equal(t, 0, counts.skipped)
	require.Equal(t, 0, counts.errs)
	require.Len(t, fx.fake.pushed, 2)
}

func TestReconcileConverged(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSession(t, ctx, "dev", "s1")
	fx.addSession(t, ctx, "dev", "s2")

	// Server already has both with matching hashes → zero pushes.
	fx.fake.manifestPages[""] = &prosav1.ManifestResponse{
		Entries: []*prosav1.ManifestEntry{
			{Id: "s1", RawHash: "h-s1", LastSyncedAt: timestamppb.Now(), ProjectionVersion: int32(session.ProjectionVersion)},
			{Id: "s2", RawHash: "h-s2", LastSyncedAt: timestamppb.Now(), ProjectionVersion: int32(session.ProjectionVersion)},
		},
	}

	counts, err := reconcileWithServer(ctx, fx.pusher, "dev", importer.ImportOptions{}, reconcileHooks{})
	require.NoError(t, err)
	require.Equal(t, 0, counts.sent)
	require.Equal(t, 0, counts.skipped)
	require.Equal(t, 0, counts.errs)
	require.Empty(t, fx.fake.pushed)
}

func TestReconcileRawMissingCountsAsError(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSessionMissingRaw(t, ctx, "dev", "ghost-1")
	fx.addSession(t, ctx, "dev", "live-1")

	fx.fake.manifestPages[""] = &prosav1.ManifestResponse{} // server has nothing

	counts, err := reconcileWithServer(ctx, fx.pusher, "dev", importer.ImportOptions{}, reconcileHooks{})
	require.NoError(t, err) // reconcile itself succeeds; per-session error tallied below
	require.Equal(t, 1, counts.sent)
	require.Equal(t, 1, counts.errs)
	require.Equal(t, 2, counts.localTotal)
	// Only the live one made it to the wire.
	require.Len(t, fx.fake.pushed, 1)
	require.Equal(t, "live-1", fx.fake.pushed[0].Session.Id)
}

func TestReconcilePaginatesManifest(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	for _, id := range []string{"s1", "s2", "s3", "s4"} {
		fx.addSession(t, ctx, "dev", id)
	}

	// Two-page manifest: server already has s1+s2 on page 1, s3 on
	// page 2 with a divergent hash; s4 is absent entirely → should push.
	fx.fake.manifestPages[""] = &prosav1.ManifestResponse{
		Entries: []*prosav1.ManifestEntry{
			{Id: "s1", RawHash: "h-s1", LastSyncedAt: timestamppb.Now(), ProjectionVersion: int32(session.ProjectionVersion)},
			{Id: "s2", RawHash: "h-s2", LastSyncedAt: timestamppb.Now(), ProjectionVersion: int32(session.ProjectionVersion)},
		},
		NextAfterId: "s2",
	}
	fx.fake.manifestPages["s2"] = &prosav1.ManifestResponse{
		Entries: []*prosav1.ManifestEntry{
			{Id: "s3", RawHash: "stale", LastSyncedAt: timestamppb.Now(), ProjectionVersion: int32(session.ProjectionVersion)},
		},
		// Empty NextAfterId — end of stream.
	}

	counts, err := reconcileWithServer(ctx, fx.pusher, "dev", importer.ImportOptions{}, reconcileHooks{})
	require.NoError(t, err)
	require.Equal(t, 2, counts.sent) // s3 (divergent) + s4 (missing)
	require.Equal(t, 4, counts.localTotal)
	require.Equal(t, 3, counts.remoteTotal)

	pushedIDs := make(map[string]bool, len(fx.fake.pushed))
	for _, req := range fx.fake.pushed {
		pushedIDs[req.Session.Id] = true
	}
	require.True(t, pushedIDs["s3"])
	require.True(t, pushedIDs["s4"])
}

func TestReconcileNilPusherNoOp(t *testing.T) {
	counts, err := reconcileWithServer(context.Background(), nil, "dev", importer.ImportOptions{}, reconcileHooks{})
	require.NoError(t, err)
	require.Equal(t, reconcileCounts{}, counts)
}

func TestPushUnavailableStopsFurtherRemoteAttempts(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSession(t, ctx, "dev", "s1")
	fx.addSession(t, ctx, "dev", "s2")
	fx.fake.pushErr = connect.NewError(connect.CodeUnavailable, errors.New("connection refused"))

	outcome, err := fx.pusher.pushSession(ctx, "s1")
	require.NoError(t, err)
	require.Equal(t, pushSkippedRemoteUnavailable, outcome)
	require.True(t, fx.pusher.remoteUnavailable)
	require.Equal(t, 1, fx.fake.pushCalls)

	outcome, err = fx.pusher.pushSession(ctx, "s2")
	require.NoError(t, err)
	require.Equal(t, pushSkippedRemoteUnavailable, outcome)
	require.Equal(t, 1, fx.fake.pushCalls)

	var counts syncCounts
	counts.recordPush(outcome, err)
	require.Equal(t, 0, counts.pushErr)
	require.Equal(t, 0, counts.pushImp)
	require.Equal(t, 0, counts.pushSkip)
}

// TestPushAdmitsSessionWithoutUsage asserts that pushSession no longer
// filters by HasTokenUsage at the client. After the tri-state migration,
// no-usage gating happens at the importer (explicit-zero → recorded as
// no_usage skip and never reaches the store). Anything in the store is
// admissible to push — including cursor and pre-token_count codex rows.
func TestPushAdmitsSessionWithoutUsage(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	rawPath := fx.writeRaw(t, "cursor", "s1.jsonl", "raw-s1")
	require.NoError(t, fx.store.UpsertSession(ctx, session.Session{
		ID:             "s1",
		Agent:          "cursor",
		DeviceID:       "dev",
		StartedAt:      time.Now().UTC(),
		LastActivityAt: time.Now().UTC(),
		RawPath:        rawPath,
		RawHash:        "h-s1",
		RawSize:        int64(len("raw-s1")),
	}, nil))

	outcome, err := fx.pusher.pushSession(ctx, "s1")
	require.NoError(t, err)
	require.Equal(t, pushImported, outcome,
		"sessions without usage must reach the wire; server stores them with NULL session_usage")
	require.Equal(t, 1, fx.fake.pushCalls)
}

func TestPushRejectsRawPathOutsideRawRoot(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	require.NoError(t, os.MkdirAll(fx.rawPath(t, "codex"), 0o755))
	rawPath := filepath.Join(fx.dir, "outside.jsonl")
	require.NoError(t, os.WriteFile(rawPath, []byte("secret"), 0o644))
	require.NoError(t, fx.store.UpsertSession(ctx, session.Session{
		ID:             "s1",
		Agent:          "codex",
		DeviceID:       "dev",
		StartedAt:      time.Now().UTC(),
		LastActivityAt: time.Now().UTC(),
		RawPath:        rawPath,
		RawHash:        "h-s1",
		RawSize:        int64(len("secret")),
	}, nil))

	outcome, err := fx.pusher.pushSession(ctx, "s1")
	require.ErrorContains(t, err, "validate raw path")
	require.ErrorContains(t, err, "outside raw root")
	require.Equal(t, pushFailed, outcome)
	require.Equal(t, 0, fx.fake.pushCalls)
}

// TestReconcilePushesSessionsWithoutUsage mirrors the above through the
// reconcile path: catch-up sees one local session that isn't on the
// remote, pushes it (no usage filter), and counts the outcome as sent.
func TestReconcilePushesSessionsWithoutUsage(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	rawPath := fx.writeRaw(t, "cursor", "s1.jsonl", "raw-s1")
	require.NoError(t, fx.store.UpsertSession(ctx, session.Session{
		ID:             "s1",
		Agent:          "cursor",
		DeviceID:       "dev",
		StartedAt:      time.Now().UTC(),
		LastActivityAt: time.Now().UTC(),
		RawPath:        rawPath,
		RawHash:        "h-s1",
		RawSize:        int64(len("raw-s1")),
	}, nil))
	fx.fake.manifestPages[""] = &prosav1.ManifestResponse{}

	counts, err := reconcileWithServer(ctx, fx.pusher, "dev", importer.ImportOptions{}, reconcileHooks{})
	require.NoError(t, err)
	require.Equal(t, 1, counts.sent)
	require.Equal(t, 0, counts.skipped)
	require.Equal(t, 0, counts.errs)
	require.Equal(t, 1, fx.fake.pushCalls)
}

func TestReconcileUnavailableRecordsFriendlyRemoteState(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSession(t, ctx, "dev", "s1")
	fx.fake.manifestErr = connect.NewError(connect.CodeUnavailable, errors.New("connection refused"))

	var counts syncCounts
	runSyncReconcile(ctx, fx.pusher, "dev", &counts, importer.ImportOptions{})

	require.False(t, counts.reconcileRan)
	require.True(t, counts.remoteUnavailable)
	require.Equal(t, "http://localhost:7070", counts.remoteServer)
	require.Equal(t, 0, counts.catchUpErr)
}

func TestReconcilePushUnavailableStopsCatchUp(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSession(t, ctx, "dev", "s1")
	fx.addSession(t, ctx, "dev", "s2")
	fx.fake.manifestPages[""] = &prosav1.ManifestResponse{}
	fx.fake.pushErr = connect.NewError(connect.CodeUnavailable, errors.New("connection refused"))

	var counts syncCounts
	runSyncReconcile(ctx, fx.pusher, "dev", &counts, importer.ImportOptions{})

	require.False(t, counts.reconcileRan)
	require.True(t, counts.remoteUnavailable)
	require.Equal(t, 1, fx.fake.pushCalls)
	require.Equal(t, 0, counts.catchUpErr)
}

func TestSyncSummaryRendersFriendlyRemoteUnavailableMessage(t *testing.T) {
	counts := &syncCounts{
		pushEnabled:       true,
		remoteUnavailable: true,
		remoteServer:      "http://localhost:7070",
	}

	stdout, stderr := captureStdoutStderr(t, counts.printSummary)

	require.Empty(t, stdout)
	require.Contains(t, stderr, "Remote:   server unavailable at http://localhost:7070")
	require.Contains(t, stderr, "local import is saved")
	require.NotContains(t, stderr, "manifest rpc")
	require.NotContains(t, stderr, "connection refused")
	require.NotContains(t, stderr, "reconcile failed")
}

func TestReconcileProgressCallback(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	fx.addSession(t, ctx, "dev", "s1")
	fx.addSession(t, ctx, "dev", "s2")
	fx.fake.manifestPages[""] = &prosav1.ManifestResponse{}

	type planTick struct{ total int }
	type stepTick struct {
		done, total int
		sid         string
		outcome     pushOutcome
	}
	var plans []planTick
	var steps []stepTick
	_, err := reconcileWithServer(ctx, fx.pusher, "dev", importer.ImportOptions{}, reconcileHooks{
		onPlan: func(total int) {
			plans = append(plans, planTick{total})
		},
		onStep: func(done, total int, sid string, outcome pushOutcome, _ error) {
			steps = append(steps, stepTick{done, total, sid, outcome})
		},
	})
	require.NoError(t, err)
	require.Equal(t, []planTick{{2}}, plans)
	require.Equal(t, []stepTick{
		{1, 2, "s1", pushImported},
		{2, 2, "s2", pushImported},
	}, steps)
}

func captureStdoutStderr(t *testing.T, fn func()) (string, string) {
	t.Helper()
	origOut, origErr := os.Stdout, os.Stderr
	outR, outW, err := os.Pipe()
	require.NoError(t, err)
	errR, errW, err := os.Pipe()
	require.NoError(t, err)
	os.Stdout = outW
	os.Stderr = errW
	t.Cleanup(func() {
		os.Stdout = origOut
		os.Stderr = origErr
	})

	fn()
	require.NoError(t, outW.Close())
	require.NoError(t, errW.Close())
	os.Stdout = origOut
	os.Stderr = origErr

	var outBuf, errBuf bytes.Buffer
	_, err = outBuf.ReadFrom(outR)
	require.NoError(t, err)
	_, err = errBuf.ReadFrom(errR)
	require.NoError(t, err)
	require.NoError(t, outR.Close())
	require.NoError(t, errR.Close())
	return normalizeNewlines(outBuf.String()), normalizeNewlines(errBuf.String())
}

func normalizeNewlines(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}
