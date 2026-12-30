package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/device"
	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/rawlock"
	"github.com/c3-oss/prosa/internal/store"
	"github.com/c3-oss/prosa/pkg/session"
)

// prunableFixtureSession seeds one pushed, inactive session whose raw_hash
// is the sha256 of the file on disk, and returns that path and hash.
func prunableFixtureSession(t *testing.T, fx *reconcileFixture, id string) (string, string) {
	t.Helper()
	ctx := context.Background()
	fx.addSession(t, ctx, "dev", id)
	old := time.Now().UTC().Add(-60 * 24 * time.Hour)
	_, err := fx.store.DB().ExecContext(ctx,
		`UPDATE sessions SET last_activity_at = ? WHERE id = ?`,
		old.Format(time.RFC3339Nano), id)
	require.NoError(t, err)
	sess, err := fx.store.GetSession(ctx, id)
	require.NoError(t, err)
	body, err := os.ReadFile(sess.RawPath)
	require.NoError(t, err)
	sum := sha256.Sum256(body)
	hash := hex.EncodeToString(sum[:])
	_, err = fx.store.DB().ExecContext(ctx,
		`UPDATE sessions SET raw_hash = ?, raw_size = ? WHERE id = ?`,
		hash, len(body), id)
	require.NoError(t, err)
	require.NoError(t, fx.store.RecordSync(ctx, id, hash))
	require.NoError(t, fx.store.RecordPushed(ctx, id, hash, "s3://bucket/"+id))
	return sess.RawPath, hash
}

func confirmedManifest(id, hash string) map[string]serverManifestRow {
	return map[string]serverManifestRow{
		id: {RawHash: hash, ProjectionVersion: session.ProjectionVersion},
	}
}

func TestPruneOneDeletesConfirmedRaw(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	rawPath, hash := prunableFixtureSession(t, fx, "s1")

	status, err := pruneOne(ctx, fx.store, confirmedManifest("s1", hash), mustCandidate(t, fx, "s1"))
	require.NoError(t, err)
	require.Equal(t, "pruned", status)
	require.NoFileExists(t, rawPath)

	got, err := fx.store.GetSession(ctx, "s1")
	require.NoError(t, err)
	require.NotNil(t, got.PrunedAt)
}

func TestPruneOneSkipsWhenServerLacksSession(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	rawPath, _ := prunableFixtureSession(t, fx, "s1")

	status, err := pruneOne(ctx, fx.store, map[string]serverManifestRow{}, mustCandidate(t, fx, "s1"))
	require.Error(t, err)
	require.Equal(t, "skipped", status)
	require.FileExists(t, rawPath)

	got, err := fx.store.GetSession(ctx, "s1")
	require.NoError(t, err)
	require.Nil(t, got.PrunedAt)
}

func TestPruneOneSkipsOnServerHashMismatch(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	rawPath, _ := prunableFixtureSession(t, fx, "s1")

	serverHas := map[string]serverManifestRow{
		"s1": {RawHash: "other", ProjectionVersion: session.ProjectionVersion},
	}
	status, err := pruneOne(ctx, fx.store, serverHas, mustCandidate(t, fx, "s1"))
	require.Error(t, err)
	require.Equal(t, "skipped", status)
	require.FileExists(t, rawPath)
}

func TestPruneOneSkipsOnStaleServerProjection(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	rawPath, hash := prunableFixtureSession(t, fx, "s1")

	serverHas := map[string]serverManifestRow{
		"s1": {RawHash: hash, ProjectionVersion: session.ProjectionVersion - 1},
	}
	status, err := pruneOne(ctx, fx.store, serverHas, mustCandidate(t, fx, "s1"))
	require.Error(t, err)
	require.ErrorContains(t, err, "projection")
	require.Equal(t, "skipped", status)
	require.FileExists(t, rawPath)
}

func TestPruneOneAlreadyMissingFileStillPrunes(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	rawPath, hash := prunableFixtureSession(t, fx, "s1")
	require.NoError(t, os.Remove(rawPath))

	status, err := pruneOne(ctx, fx.store, confirmedManifest("s1", hash), mustCandidate(t, fx, "s1"))
	require.NoError(t, err)
	require.Equal(t, "pruned", status)
}

func TestPruneOneSecondRunIsSkipped(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	_, hash := prunableFixtureSession(t, fx, "s1")
	cand := mustCandidate(t, fx, "s1")

	status, err := pruneOne(ctx, fx.store, confirmedManifest("s1", hash), cand)
	require.NoError(t, err)
	require.Equal(t, "pruned", status)

	status, err = pruneOne(ctx, fx.store, confirmedManifest("s1", hash), cand)
	require.NoError(t, err)
	require.Equal(t, "skipped", status)
}

func TestPruneCommandRequiresLogin(t *testing.T) {
	t.Setenv("PROSA_HOME", filepath.Join(t.TempDir(), "prosa-home"))
	t.Setenv("PROSA_CONFIG_HOME", filepath.Join(t.TempDir(), "config"))
	originalFlags := g
	t.Cleanup(func() { g = originalFlags })

	cmd := newRootCmd()
	cmd.SetArgs([]string{"prune"})
	err := cmd.Execute()
	require.ErrorContains(t, err, "prosa login")
}

func TestRemoveEmptyRawDirs(t *testing.T) {
	t.Setenv("PROSA_HOME", filepath.Join(t.TempDir(), "prosa-home"))

	root, err := paths.RawRoot("claude-code")
	require.NoError(t, err)
	empty := filepath.Join(root, "2025", "01")
	kept := filepath.Join(root, "2025", "02")
	require.NoError(t, os.MkdirAll(empty, 0o755))
	require.NoError(t, os.MkdirAll(kept, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(kept, "s.jsonl"), []byte("x"), 0o644))

	removeEmptyRawDirs(map[string]struct{}{"claude-code": {}})

	require.NoDirExists(t, empty)
	require.DirExists(t, kept)
	require.DirExists(t, root)
}

func TestHumanBytes(t *testing.T) {
	require.Equal(t, "512 B", humanBytes(512))
	require.Equal(t, "1.0 KiB", humanBytes(1024))
	require.Equal(t, "8.3 GiB", humanBytes(8912896000))
}

// mustCandidate builds the prune candidate for an already seeded session.
func mustCandidate(t *testing.T, fx *reconcileFixture, id string) store.PruneCandidate {
	t.Helper()
	sess, err := fx.store.GetSession(context.Background(), id)
	require.NoError(t, err)
	return store.PruneCandidate{
		ID:                sess.ID,
		Agent:             sess.Agent,
		RawPath:           sess.RawPath,
		RawHash:           sess.RawHash,
		RawSize:           sess.RawSize,
		LastActivityAt:    sess.LastActivityAt,
		ProjectionVersion: sess.ProjectionVersion,
	}
}

// A session whose source is gone stays on its import projection, and the
// server copy at that same projection is all there is to confirm.
func TestPruneOneAcceptsServerAtLocalProjection(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	rawPath, hash := prunableFixtureSession(t, fx, "s1")
	older := session.ProjectionVersion - 1
	_, err := fx.store.DB().ExecContext(ctx, `UPDATE sessions SET projection_version = ? WHERE id = 's1'`, older)
	require.NoError(t, err)

	candidates, err := fx.store.ListPruneCandidates(ctx, "dev", time.Now().UTC(), store.PruneScope{}, 0)
	require.NoError(t, err)
	require.Len(t, candidates, 1)
	require.Equal(t, older, candidates[0].ProjectionVersion)

	serverHas := map[string]serverManifestRow{"s1": {RawHash: hash, ProjectionVersion: older}}
	status, err := pruneOne(ctx, fx.store, serverHas, candidates[0])
	require.NoError(t, err)
	require.Equal(t, "pruned", status)
	require.NoFileExists(t, rawPath)
}

func TestPruneOneSkipsWhenFileBytesChange(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	rawPath, hash := prunableFixtureSession(t, fx, "s1")
	require.NoError(t, os.WriteFile(rawPath, []byte("replaced-raw"), 0o644))

	status, err := pruneOne(ctx, fx.store, confirmedManifest("s1", hash), mustCandidate(t, fx, "s1"))
	require.ErrorIs(t, err, errRawChanged)
	require.Equal(t, "skipped", status)
	require.FileExists(t, rawPath)

	got, err := fx.store.GetSession(ctx, "s1")
	require.NoError(t, err)
	require.Nil(t, got.PrunedAt)
}

func TestPruneOneDoesNotUnlinkRawReplacedUnderLock(t *testing.T) {
	ctx := context.Background()
	fx := newReconcileFixture(t, "dev")
	rawPath, hash := prunableFixtureSession(t, fx, "s1")
	cand := mustCandidate(t, fx, "s1")

	release, err := rawlock.Hold("s1")
	require.NoError(t, err)
	newBody := []byte("newer-raw-bytes")
	require.NoError(t, os.WriteFile(rawPath, newBody, 0o644))
	sum := sha256.Sum256(newBody)
	newHash := hex.EncodeToString(sum[:])
	_, err = fx.store.DB().ExecContext(ctx,
		`UPDATE sessions SET raw_hash = ?, raw_size = ? WHERE id = ?`,
		newHash, len(newBody), "s1")
	require.NoError(t, err)

	done := make(chan struct{})
	var status string
	var perr error
	go func() {
		status, perr = pruneOne(ctx, fx.store, confirmedManifest("s1", hash), cand)
		close(done)
	}()
	select {
	case <-done:
		release()
		t.Fatal("prune finished while the importer still held the raw lock")
	case <-time.After(50 * time.Millisecond):
	}
	release()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("prune did not finish after the raw lock was released")
	}
	require.NoError(t, perr)
	require.Equal(t, "skipped", status)
	body, err := os.ReadFile(rawPath)
	require.NoError(t, err)
	require.Equal(t, newBody, body)
	got, err := fx.store.GetSession(ctx, "s1")
	require.NoError(t, err)
	require.Nil(t, got.PrunedAt)
	require.Equal(t, newHash, got.RawHash)
}

func TestPruneJSONExitsNonZeroWhenDeleteFails(t *testing.T) {
	s := openPruneCommandStore(t)
	rawPath, hash := seedCommandSession(t, s, "locked", 60*24*time.Hour, []byte("raw-locked"))
	require.NoError(t, os.Chmod(filepath.Dir(rawPath), 0o555))
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(rawPath), 0o755) })

	restorePruneHooks(t)
	loadPruneManifest = func(context.Context, string, string) (map[string]serverManifestRow, error) {
		return confirmedManifest("locked", hash), nil
	}

	stdout, _ := captureStdoutStderr(t, func() {
		cmd := newRootCmd()
		cmd.SetArgs([]string{"--json", "prune"})
		err := cmd.Execute()
		require.ErrorContains(t, err, "prune finished with 1 errors")
	})
	require.NotContains(t, stdout, `"status":"pruned"`)
	require.Contains(t, stdout, `"status":"error"`)
	require.Contains(t, stdout, `"errors":1`)
	require.FileExists(t, rawPath)
	got, err := s.GetSession(context.Background(), "locked")
	require.NoError(t, err)
	require.Nil(t, got.PrunedAt)
}

// The manifest is from before the loop. What counts is what the server finds when it
// reads its copy right before this one goes.
func TestPruneKeepsWhatTheServerCannotConfirm(t *testing.T) {
	s := openPruneCommandStore(t)
	rawPath, hash := seedCommandSession(t, s, "spoiled", 60*24*time.Hour, []byte("raw"))
	restorePruneHooks(t)
	loadPruneManifest = func(context.Context, string, string) (map[string]serverManifestRow, error) {
		return confirmedManifest("spoiled", hash), nil
	}
	var asked string
	confirmHeld = func(_ context.Context, _ prosav1connect.SessionsServiceClient, c store.PruneCandidate) error {
		asked = c.RawHash
		return errors.New("the copy on the server is damaged")
	}
	_, stderr := captureStdoutStderr(t, func() {
		cmd := newRootCmd()
		cmd.SetArgs([]string{"prune"})
		require.NoError(t, cmd.Execute())
	})
	require.Equal(t, hash, asked)
	require.Contains(t, stderr, "the copy on the server is damaged")
	require.Contains(t, stderr, "pruned 0 sessions")
	require.FileExists(t, rawPath)
}

func TestPruneHelpCallsTheDryRunAnEstimate(t *testing.T) {
	require.Contains(t, newPruneCmd().Flags().Lookup("dry-run").Usage, "estimate")
}

type olderServer struct {
	prosav1connect.UnimplementedSessionsServiceHandler
	body []byte
}

func (o olderServer) GetRaw(context.Context, *connect.Request[prosav1.GetRawRequest]) (*connect.Response[prosav1.GetRawResponse], error) {
	return connect.NewResponse(&prosav1.GetRawResponse{Chunk: o.body, Eof: true}), nil
}

// An older server cannot check its copy, so prune reads it.
func TestConfirmHeldWithAnOlderServer(t *testing.T) {
	sum := sha256.Sum256([]byte("raw"))
	c := store.PruneCandidate{ID: "s", RawHash: hex.EncodeToString(sum[:])}
	for body, held := range map[string]bool{"raw": true, "rot": false, "": false} {
		mux := http.NewServeMux()
		mux.Handle(prosav1connect.NewSessionsServiceHandler(olderServer{body: []byte(body)}))
		srv := httptest.NewServer(mux)
		err := confirmHeld(t.Context(), rpc.PatientSessions(srv.URL, "t"), c)
		srv.Close()
		require.Equal(t, held, err == nil, "%q: %v", body, err)
	}
}

// sharedServer has sessions that another device sent, so its manifest is empty for this one.
type sharedServer struct {
	prosav1connect.UnimplementedSessionsServiceHandler
	sessions map[string]*prosav1.GetResponse
	getErr   map[string]connect.Code
	spoiled  string // what ConfirmRaw finds damaged
	mute     bool   // ConfirmRaw does not answer
	asked    []string
	confirms []string
}

func (s *sharedServer) Manifest(context.Context, *connect.Request[prosav1.ManifestRequest]) (*connect.Response[prosav1.ManifestResponse], error) {
	return connect.NewResponse(&prosav1.ManifestResponse{}), nil
}

func (s *sharedServer) Get(_ context.Context, req *connect.Request[prosav1.GetRequest]) (*connect.Response[prosav1.GetResponse], error) {
	s.asked = append(s.asked, req.Msg.Id)
	if code, ok := s.getErr[req.Msg.Id]; ok {
		return nil, connect.NewError(code, errors.New("no answer"))
	}
	if resp, ok := s.sessions[req.Msg.Id]; ok {
		return connect.NewResponse(resp), nil
	}
	return nil, connect.NewError(connect.CodeNotFound, errors.New("no session"))
}

func (s *sharedServer) ConfirmRaw(_ context.Context, req *connect.Request[prosav1.ConfirmRawRequest]) (*connect.Response[prosav1.ConfirmRawResponse], error) {
	s.confirms = append(s.confirms, req.Msg.Id)
	if s.mute {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("no answer"))
	}
	return connect.NewResponse(&prosav1.ConfirmRawResponse{Held: req.Msg.Id != s.spoiled}), nil
}

func (s *sharedServer) has(id, hash string, problem *prosav1.StorageProblem) {
	s.sessions[id] = &prosav1.GetResponse{RawProblem: problem, Session: &prosav1.Session{
		DeviceId: "another", RawHash: hash, ProjectionVersion: session.ProjectionVersion,
	}}
}

// pruneAgainst returns a prune command that talks to srv.
func pruneAgainst(t *testing.T, srv *sharedServer) func(args ...string) (string, error) {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(prosav1connect.NewSessionsServiceHandler(srv))
	web := httptest.NewServer(mux)
	t.Cleanup(web.Close)
	require.NoError(t, rpc.SaveAuth(rpc.AuthFile{Server: web.URL, Token: "tok", DeviceID: "d"}))
	confirm := confirmHeld
	restorePruneHooks(t)
	confirmHeld = confirm
	return func(args ...string) (stderr string, err error) {
		_, stderr = captureStdoutStderr(t, func() {
			cmd := newRootCmd()
			cmd.SetArgs(append([]string{"prune"}, args...))
			err = cmd.Execute()
		})
		return stderr, err
	}
}

func TestPruneFindsSessionsThatAnotherDeviceSent(t *testing.T) {
	s := openPruneCommandStore(t)
	age := 60 * 24 * time.Hour
	srv := &sharedServer{sessions: map[string]*prosav1.GetResponse{}, spoiled: "spoiled"}
	samePath, hash := seedCommandSession(t, s, "same", age, []byte("same"))
	srv.has("same", hash, nil)
	spoiledPath, hash := seedCommandSession(t, s, "spoiled", age, []byte("spoiled"))
	srv.has("spoiled", hash, nil)
	brokenPath, hash := seedCommandSession(t, s, "broken", age, []byte("broken"))
	srv.has("broken", hash, &prosav1.StorageProblem{})
	otherPath, _ := seedCommandSession(t, s, "other", age, []byte("other"))
	srv.has("other", "other-hash", nil)
	otherBrokenPath, _ := seedCommandSession(t, s, "other-broken", age, []byte("other-broken"))
	srv.has("other-broken", "other-hash", &prosav1.StorageProblem{})
	absentPath, _ := seedCommandSession(t, s, "absent", age, []byte("absent"))
	run := pruneAgainst(t, srv)

	stderr, err := run("--dry-run")
	require.NoError(t, err)
	require.Contains(t, stderr, "would prune 2 sessions")
	require.Empty(t, srv.confirms)
	require.FileExists(t, samePath)

	stderr, err = run("--dry-run=false")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"same", "spoiled"}, srv.confirms)
	require.Contains(t, stderr, "pruned 1 sessions")
	require.Contains(t, stderr, "prune spoiled: the server's copy is missing or damaged")
	require.Contains(t, stderr, "prune broken: the server's copy is missing or damaged")
	require.Contains(t, stderr, "prune other: the server has a different copy")
	require.Contains(t, stderr, "prune other-broken: the server has a different copy")
	require.Contains(t, stderr, "prune absent: not on the server")
	require.NoFileExists(t, samePath)
	for _, path := range []string{spoiledPath, brokenPath, otherPath, otherBrokenPath, absentPath} {
		require.FileExists(t, path)
	}
}

func TestPruneFailsWhenALookupDoes(t *testing.T) {
	s := openPruneCommandStore(t)
	first, _ := seedCommandSession(t, s, "first", 90*24*time.Hour, []byte("first"))
	second, hash := seedCommandSession(t, s, "second", 60*24*time.Hour, []byte("second"))
	srv := &sharedServer{sessions: map[string]*prosav1.GetResponse{}, getErr: map[string]connect.Code{"first": connect.CodeUnavailable}}
	srv.has("second", hash, nil)
	run := pruneAgainst(t, srv)

	stderr, err := run()
	require.ErrorContains(t, err, "prune finished with 1 errors")
	require.Contains(t, stderr, "prune first: the server could not be asked about it")
	require.Equal(t, []string{"first"}, srv.asked, "a server that is away is not asked again")
	require.FileExists(t, second)

	srv.getErr["first"] = connect.CodeInternal
	stderr, err = run()
	require.ErrorContains(t, err, "prune finished with 1 errors")
	require.Contains(t, stderr, "pruned 1 sessions")
	require.FileExists(t, first)
	require.NoFileExists(t, second)
}

func TestPruneFailsWhenAConfirmationDoes(t *testing.T) {
	s := openPruneCommandStore(t)
	srv := &sharedServer{sessions: map[string]*prosav1.GetResponse{}, mute: true}
	first, hash := seedCommandSession(t, s, "first", 90*24*time.Hour, []byte("first"))
	srv.has("first", hash, nil)
	second, hash := seedCommandSession(t, s, "second", 60*24*time.Hour, []byte("second"))
	srv.has("second", hash, nil)

	stderr, err := pruneAgainst(t, srv)()
	require.ErrorContains(t, err, "prune finished with 1 errors")
	require.Contains(t, stderr, "prune first: the server could not read its copy")
	require.Equal(t, []string{"first"}, srv.confirms)
	require.FileExists(t, first)
	require.FileExists(t, second)
}

func TestPruneHonorsTheScopeFlags(t *testing.T) {
	rows := map[string][3]string{ // agent, profile, project
		"all":           {"codex", "work", "/src/api_v2"},
		"other-agent":   {"cursor", "work", "/src/api_v2"},
		"other-profile": {"codex", "default", "/src/api_v2"},
		"other-project": {"codex", "work", "/src/api-v2"},
	}
	for flags, want := range map[string][]string{
		"--agent codex":    {"all", "other-profile", "other-project"},
		"--profile work":   {"all", "other-agent", "other-project"},
		"--project api_v2": {"all", "other-agent", "other-profile"},
		"--agent codex --profile work --project api_v2": {"all"},
	} {
		t.Run(flags, func(t *testing.T) {
			s := openPruneCommandStore(t)
			files, manifest := map[string]string{}, map[string]serverManifestRow{}
			for id, row := range rows {
				path, hash := seedCommandSession(t, s, id, 60*24*time.Hour, []byte(id))
				files[id], manifest[id] = path, serverManifestRow{RawHash: hash, ProjectionVersion: session.ProjectionVersion}
				_, err := s.DB().ExecContext(t.Context(),
					`UPDATE sessions SET agent = ?, profile = ?, project_path = ? WHERE id = ?`, row[0], row[1], row[2], id)
				require.NoError(t, err)
			}
			restorePruneHooks(t)
			loadPruneManifest = func(context.Context, string, string) (map[string]serverManifestRow, error) {
				return manifest, nil
			}
			captureStdoutStderr(t, func() {
				cmd := newRootCmd()
				cmd.SetArgs(append([]string{"prune"}, strings.Fields(flags)...))
				require.NoError(t, cmd.Execute())
			})
			var gone []string
			for id, path := range files {
				if _, err := os.Stat(path); os.IsNotExist(err) {
					gone = append(gone, id)
				}
			}
			require.ElementsMatch(t, want, gone)
		})
	}
}

func TestPruneRejectsFlagsItCannotHonor(t *testing.T) {
	for want, args := range map[string][]string{
		"does not accept --last":    {"--last", "30d"},
		"does not accept --since":   {"--since", "2026-01-01"},
		"does not accept --between": {"--between", "2026-01-01..2026-02-01"},
		"does not accept --device":  {"--device", "laptop"},
		"does not accept --remote":  {"--remote"},
		"--limit must be >= 0":      {"--limit", "-1"},
		"--profile is empty":        {"--profile", ""},
		"unknown command":           {"s1"},
		`unknown command "--dry-r`:  {"--", "--dry-run"},
		"too long a window":         {"--older-than", "213504d"},
	} {
		t.Run(want, func(t *testing.T) {
			s := openPruneCommandStore(t)
			rawPath, _ := seedCommandSession(t, s, "s1", 60*24*time.Hour, []byte("raw"))
			restorePruneHooks(t)
			loadPruneManifest = func(context.Context, string, string) (map[string]serverManifestRow, error) {
				t.Error("the server was asked")
				return nil, nil
			}
			cmd := newRootCmd()
			cmd.SetArgs(append([]string{"prune"}, args...))
			require.ErrorContains(t, cmd.Execute(), want)
			require.FileExists(t, rawPath)
		})
	}
}

// A cap before the subcommand is a cap all the same.
func TestPruneTakesALimitBeforeItsName(t *testing.T) {
	s := openPruneCommandStore(t)
	seedCommandSession(t, s, "s1", 60*24*time.Hour, []byte("raw"))
	restorePruneHooks(t)
	cmd := newRootCmd()
	cmd.SetArgs([]string{"--limit", "-1", "prune"})
	require.ErrorContains(t, cmd.Execute(), "--limit must be >= 0")
}

func TestPruneOfAFileThatIsGoneReclaimsNothing(t *testing.T) {
	s := openPruneCommandStore(t)
	rawPath, hash := seedCommandSession(t, s, "gone", 60*24*time.Hour, []byte("raw"))
	require.NoError(t, os.Remove(rawPath))
	restorePruneHooks(t)
	loadPruneManifest = func(context.Context, string, string) (map[string]serverManifestRow, error) {
		return confirmedManifest("gone", hash), nil
	}
	for _, args := range [][]string{{"--json", "prune", "--dry-run"}, {"--json", "prune", "--dry-run=false"}} {
		stdout, _ := captureStdoutStderr(t, func() {
			cmd := newRootCmd()
			cmd.SetArgs(args)
			require.NoError(t, cmd.Execute())
		})
		require.Contains(t, stdout, `"pruned":1`)
		require.Contains(t, stdout, `"reclaimed_bytes":0`)
	}
}

func TestPruneLimitDoesNotCountServerSkips(t *testing.T) {
	s := openPruneCommandStore(t)
	skipPath, _ := seedCommandSession(t, s, "skip-old", 90*24*time.Hour, []byte("old"))
	keepPath, keepHash := seedCommandSession(t, s, "keep-new", 40*24*time.Hour, []byte("keep"))

	restorePruneHooks(t)
	loadPruneManifest = func(context.Context, string, string) (map[string]serverManifestRow, error) {
		return map[string]serverManifestRow{
			"skip-old": {RawHash: "not-the-file", ProjectionVersion: session.ProjectionVersion},
			"keep-new": {RawHash: keepHash, ProjectionVersion: session.ProjectionVersion},
		}, nil
	}

	_, stderr := captureStdoutStderr(t, func() {
		cmd := newRootCmd()
		cmd.SetArgs([]string{"prune", "--limit", "1"})
		require.NoError(t, cmd.Execute())
	})
	require.Contains(t, stderr, "pruned 1 sessions")
	require.FileExists(t, skipPath)
	require.NoFileExists(t, keepPath)
}

func TestPruneDryRunConfirmsWithServer(t *testing.T) {
	s := openPruneCommandStore(t)
	skipPath, _ := seedCommandSession(t, s, "skip-old", 90*24*time.Hour, []byte("old"))
	keepPath, keepHash := seedCommandSession(t, s, "keep-new", 40*24*time.Hour, []byte("keep"))

	restorePruneHooks(t)
	loadPruneManifest = func(context.Context, string, string) (map[string]serverManifestRow, error) {
		return map[string]serverManifestRow{
			"skip-old": {RawHash: "not-the-file", ProjectionVersion: session.ProjectionVersion},
			"keep-new": {RawHash: keepHash, ProjectionVersion: session.ProjectionVersion},
		}, nil
	}

	stdout, _ := captureStdoutStderr(t, func() {
		cmd := newRootCmd()
		cmd.SetArgs([]string{"--json", "prune", "--dry-run"})
		require.NoError(t, cmd.Execute())
	})
	require.NotContains(t, stdout, `"status":"pruned"`)
	require.Contains(t, stdout, `"status":"would_prune"`)
	require.Contains(t, stdout, `"status":"skipped"`)
	require.Contains(t, stdout, `"dry_run":true`)
	require.Contains(t, stdout, `"unverified":true`)
	require.FileExists(t, skipPath)
	require.FileExists(t, keepPath)

	var sawWould, sawSkip bool
	for _, line := range splitLines(stdout) {
		var rec map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &rec))
		switch rec["session_id"] {
		case "keep-new":
			require.Equal(t, "would_prune", rec["status"])
			sawWould = true
		case "skip-old":
			require.Equal(t, "skipped", rec["status"])
			sawSkip = true
		}
	}
	require.True(t, sawWould)
	require.True(t, sawSkip)
}

func TestPruneDryRunFindsSessionsReboundFromStaleDevice(t *testing.T) {
	const (
		pinnedID  = "aabbccddeeff0011"
		pinnedMid = "machine-pinned"
		staleID   = "stale-dhcp"
	)
	restore := device.SetResolveForTest(pinnedID, "tbox", "tbox", pinnedMid)
	t.Cleanup(restore)

	s := openPruneCommandStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	require.Equal(t, pinnedID, device.IDOnce())
	require.NoError(t, s.UpsertDevice(ctx, store.Device{
		ID:              staleID,
		Hostname:        "192.168.0.19",
		MachineID:       pinnedMid,
		FriendlyName:    "192.168.0.19",
		FingerprintedAt: now.Add(-time.Hour),
	}))
	rawPath, hash := seedCommandSession(t, s, "stale-sess", 60*24*time.Hour, []byte("raw-stale"))
	_, err := s.DB().ExecContext(ctx, `UPDATE sessions SET device_id = ? WHERE id = ?`, staleID, "stale-sess")
	require.NoError(t, err)

	before := time.Now().UTC().Add(-30 * 24 * time.Hour)
	got, err := s.ListPruneCandidates(ctx, device.IDOnce(), before, store.PruneScope{}, 0)
	require.NoError(t, err)
	require.Empty(t, got)

	restorePruneHooks(t)
	loadPruneManifest = func(context.Context, string, string) (map[string]serverManifestRow, error) {
		return confirmedManifest("stale-sess", hash), nil
	}

	stdout, _ := captureStdoutStderr(t, func() {
		cmd := newRootCmd()
		cmd.SetArgs([]string{"--json", "prune", "--dry-run"})
		require.NoError(t, cmd.Execute())
	})
	require.Contains(t, stdout, `"session_id":"stale-sess"`)
	require.Contains(t, stdout, `"status":"would_prune"`)
	require.FileExists(t, rawPath)

	var deviceID string
	require.NoError(t, s.DB().QueryRowContext(ctx,
		`SELECT device_id FROM sessions WHERE id = 'stale-sess'`).Scan(&deviceID))
	require.Equal(t, pinnedID, deviceID)
	var staleRows int
	require.NoError(t, s.DB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM devices WHERE id = ?`, staleID).Scan(&staleRows))
	require.Zero(t, staleRows)
}

func TestPruneNothingHintsUnconfirmed(t *testing.T) {
	s := openPruneCommandStore(t)
	ctx := context.Background()
	rawPath, _ := seedCommandSession(t, s, "old-null", 60*24*time.Hour, []byte("raw-null"))
	_, err := s.DB().ExecContext(ctx, `UPDATE sync_state SET pushed_hash = NULL WHERE session_id = ?`, "old-null")
	require.NoError(t, err)
	seedCommandSession(t, s, "old-diverged", 50*24*time.Hour, []byte("raw-diverged"))
	_, err = s.DB().ExecContext(ctx, `UPDATE sync_state SET pushed_hash = ? WHERE session_id = ?`, "other-hash", "old-diverged")
	require.NoError(t, err)
	seedCommandSession(t, s, "recent-null", time.Hour, []byte("raw-recent"))
	_, err = s.DB().ExecContext(ctx, `UPDATE sync_state SET pushed_hash = NULL WHERE session_id = ?`, "recent-null")
	require.NoError(t, err)

	restorePruneHooks(t)
	_, stderr := captureStdoutStderr(t, func() {
		cmd := newRootCmd()
		cmd.SetArgs([]string{"prune", "--dry-run"})
		require.NoError(t, cmd.Execute())
	})
	require.Contains(t, stderr, "Nothing to prune. Unconfirmed sessions older than the window: 2. Run `prosa sync` to send them. Those on the server under another login keep their files.")
	require.FileExists(t, rawPath)

	stdout, _ := captureStdoutStderr(t, func() {
		cmd := newRootCmd()
		cmd.SetArgs([]string{"--json", "prune", "--dry-run"})
		require.NoError(t, cmd.Execute())
	})
	require.Contains(t, stdout, `"unconfirmed":2`)
	require.Contains(t, stdout, `"dry_run":true`)
	require.NotContains(t, stdout, `"status":"would_prune"`)
}

func TestPruneDryRunErrorsWhenServerUnreachable(t *testing.T) {
	s := openPruneCommandStore(t)
	rawPath, _ := seedCommandSession(t, s, "s1", 60*24*time.Hour, []byte("raw"))

	restorePruneHooks(t)
	loadPruneManifest = func(context.Context, string, string) (map[string]serverManifestRow, error) {
		return nil, pruneNetTimeout{}
	}

	_, _ = captureStdoutStderr(t, func() {
		cmd := newRootCmd()
		cmd.SetArgs([]string{"prune", "--dry-run"})
		err := cmd.Execute()
		require.ErrorContains(t, err, "nothing was pruned")
	})
	require.FileExists(t, rawPath)
}

func restorePruneHooks(t *testing.T) {
	t.Helper()
	origG := g
	origManifest, origConfirm := loadPruneManifest, confirmHeld
	confirmHeld = func(context.Context, prosav1connect.SessionsServiceClient, store.PruneCandidate) error { return nil }
	origOlder := pruneOlderThanFlag
	origDry := pruneDryRunFlag
	origLimit := pruneLimitFlag
	t.Cleanup(func() {
		g = origG
		loadPruneManifest, confirmHeld = origManifest, origConfirm
		pruneOlderThanFlag = origOlder
		pruneDryRunFlag = origDry
		pruneLimitFlag = origLimit
	})
}

func openPruneCommandStore(t *testing.T) *store.Store {
	t.Helper()
	t.Setenv("PROSA_HOME", filepath.Join(t.TempDir(), "prosa-home"))
	t.Setenv("PROSA_CONFIG_HOME", filepath.Join(t.TempDir(), "config"))
	require.NoError(t, rpc.SaveAuth(rpc.AuthFile{
		Server: "http://127.0.0.1:9", Token: "tok", DeviceID: "d",
	}))
	ctx := context.Background()
	storePath, err := paths.StorePath()
	require.NoError(t, err)
	s, err := store.Open(ctx, storePath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	require.NoError(t, s.UpsertDevice(ctx, store.Device{
		ID:              device.IDOnce(),
		Hostname:        "host",
		MachineID:       "m",
		FriendlyName:    "fixture",
		FingerprintedAt: time.Now().UTC(),
	}))
	return s
}

func seedCommandSession(t *testing.T, s *store.Store, id string, ago time.Duration, body []byte) (string, string) {
	t.Helper()
	ctx := context.Background()
	root, err := paths.RawRoot("claude-code")
	require.NoError(t, err)
	dir := filepath.Join(root, "2020", "01")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	rawPath := filepath.Join(dir, id+".jsonl")
	require.NoError(t, os.WriteFile(rawPath, body, 0o644))
	sum := sha256.Sum256(body)
	hash := hex.EncodeToString(sum[:])
	now := time.Now().UTC()
	sess := session.Session{
		ID:             id,
		Agent:          "claude-code",
		DeviceID:       device.IDOnce(),
		StartedAt:      now.Add(-ago),
		LastActivityAt: now.Add(-ago),
		RawPath:        rawPath,
		RawHash:        hash,
		RawSize:        int64(len(body)),
		Usage:          &session.TokenUsage{TotalTokens: 1},
	}
	require.NoError(t, s.UpsertSession(ctx, sess, nil))
	require.NoError(t, s.RecordSync(ctx, id, hash))
	require.NoError(t, s.RecordPushed(ctx, id, hash, "s3://bucket/"+id))
	return rawPath, hash
}

func splitLines(s string) []string {
	var out []string
	for _, line := range bytesSplit(s) {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// pruneNetTimeout satisfies net.Error so prune treats the manifest fetch
// as "server unreachable" and deletes nothing.
type pruneNetTimeout struct{}

func (pruneNetTimeout) Error() string   { return "timeout" }
func (pruneNetTimeout) Timeout() bool   { return true }
func (pruneNetTimeout) Temporary() bool { return true }

func bytesSplit(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}
