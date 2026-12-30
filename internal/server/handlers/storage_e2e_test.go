package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/server/auth"
	"github.com/c3-oss/prosa/internal/server/rawstore"
)

func TestStorageIsForTheOwner(t *testing.T) {
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	insertDeviceToken(t, ctx, pool, "device-a", "device-bearer")
	old, next := t.TempDir(), t.TempDir()
	const secret = "a-secret-nobody-should-see"
	files, err := rawstore.Open(ctx, pool, []rawstore.Setting{
		{Name: "main", Var: "PROSA_STORAGE", Main: true, Address: "file://" + old},
		{Name: "next", Var: "PROSA_STORAGE_NEXT", Address: "file://" + next},
		{Name: "away", Var: "PROSA_STORAGE_AWAY", Address: "s3://bucket?endpoint=http://127.0.0.1:1", Key: "key", Secret: secret},
	})
	require.NoError(t, err)
	t.Cleanup(files.Close)

	svc := auth.New(pool, "admin-token", "http://panel.test")
	_, app, err := svc.CreateAppToken(ctx, "widget")
	require.NoError(t, err)
	mux := http.NewServeMux()
	path, handler := prosav1connect.NewStorageServiceHandler(NewStorageHandler(files), connect.WithInterceptors(auth.Interceptor(svc)))
	mux.Handle(path, handler)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	// Every call there is, also one that is added later.
	methods := prosav1.File_prosa_v1_storage_proto.Services().ByName("StorageService").Methods()
	require.NotZero(t, methods.Len())
	for i := range methods.Len() {
		for _, as := range []string{"", "Bearer device-bearer", "App " + app, "Admin wrong"} {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+path+string(methods.Get(i).Name()), strings.NewReader("{}"))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", as)
			resp, err := server.Client().Do(req)
			require.NoError(t, err)
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			require.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, resp.StatusCode, "%s as %q: %s", methods.Get(i).Name(), as, body)
		}
	}

	client := prosav1connect.NewStorageServiceClient(server.Client(), server.URL, connect.WithInterceptors(connect.UnaryInterceptorFunc(func(call connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			req.Header().Set("Authorization", "Admin admin-token")
			return call(ctx, req)
		}
	})))
	uri, _, err := files.Put(ctx, "one.jsonl", strings.NewReader("hello\n"), 6, "")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO sessions(id, agent, device_id, started_at, last_activity_at, raw_uri, raw_hash, raw_size)
		VALUES ('s1', 'codex', 'device-a', NOW(), NOW(), $1, '5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03', 6)`, uri)
	require.NoError(t, err)

	seen, err := client.GetStorage(ctx, connect.NewRequest(&prosav1.GetStorageRequest{}))
	require.NoError(t, err)
	require.Len(t, seen.Msg.Places, 3)
	require.True(t, seen.Msg.Places[0].Current)
	require.EqualValues(t, 1, seen.Msg.Places[0].Files)
	require.Equal(t, "unreachable", seen.Msg.Places[2].Trouble.Kind)
	require.NotContains(t, protojson.Format(seen.Msg), secret)

	tested, err := client.TestStoragePlace(ctx, connect.NewRequest(&prosav1.TestStoragePlaceRequest{Name: "away"}))
	require.NoError(t, err)
	require.NotNil(t, tested.Msg.Steps[0].Trouble)
	require.NotContains(t, protojson.Format(tested.Msg), secret)

	// Nothing moves to a place that does not work, and new files do not go there.
	_, err = client.StartStorageJob(ctx, connect.NewRequest(&prosav1.StartStorageJobRequest{Kind: "move", To: "away"}))
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	_, err = client.ChooseStoragePlace(ctx, connect.NewRequest(&prosav1.ChooseStoragePlaceRequest{Name: "away"}))
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))

	go files.Work(ctx)
	started, err := client.StartStorageJob(ctx, connect.NewRequest(&prosav1.StartStorageJobRequest{Kind: "move", To: "next", RemoveOld: true}))
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		job, err := client.GetStorageJob(ctx, connect.NewRequest(&prosav1.GetStorageJobRequest{Id: started.Msg.Job.Id}))
		return err == nil && job.Msg.Job.State == "done" && job.Msg.Job.DoneFiles == 1
	}, 10*time.Second, 20*time.Millisecond)
	require.NoFileExists(t, strings.TrimPrefix(uri, "file://"))
	require.FileExists(t, filepath.Join(old, "prosa-place.json"))
}

// callers are the storage service for the owner, and the session service for the owner and for
// the device whose bearer is given.
func callers(t *testing.T, pool *pgxpool.Pool, files *rawstore.Files, bearer string) (prosav1connect.StorageServiceClient, prosav1connect.SessionsServiceClient, prosav1connect.SessionsServiceClient) {
	t.Helper()
	mux := http.NewServeMux()
	as := connect.WithInterceptors(auth.Interceptor(auth.New(pool, "admin-token", "http://panel.test")))
	mux.Handle(prosav1connect.NewStorageServiceHandler(NewStorageHandler(files), as))
	mux.Handle(prosav1connect.NewSessionsServiceHandler(NewSessionsHandler(pool, files), as))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	says := func(who string) connect.ClientOption {
		return connect.WithInterceptors(connect.UnaryInterceptorFunc(func(call connect.UnaryFunc) connect.UnaryFunc {
			return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
				req.Header().Set("Authorization", who)
				return call(ctx, req)
			}
		}))
	}
	return prosav1connect.NewStorageServiceClient(server.Client(), server.URL, says("Admin admin-token")),
		prosav1connect.NewSessionsServiceClient(server.Client(), server.URL, says("Admin admin-token")),
		prosav1connect.NewSessionsServiceClient(server.Client(), server.URL, says("Bearer "+bearer))
}

func TestALossIsAcceptedOnceADeviceWasAsked(t *testing.T) {
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	files, err := rawstore.Open(ctx, pool, []rawstore.Setting{{Name: "main", Var: "PROSA_STORAGE", Main: true, Address: "file://" + t.TempDir()}})
	require.NoError(t, err)
	t.Cleanup(files.Close)
	storage, sessions, device := callers(t, pool, files, "bearer-a")
	push := func(body string) {
		_, err := device.Push(ctx, kindSessionPush("bearer-a", "one", "", body))
		require.NoError(t, err)
	}
	push("body")
	uri := func() (path string) {
		require.NoError(t, pool.QueryRow(ctx, `SELECT raw_uri FROM sessions`).Scan(&path))
		return strings.TrimPrefix(path, "file://")
	}
	require.NoError(t, os.WriteFile(uri(), []byte("rubbish"), 0o600))
	go files.Work(ctx)
	check := func() *prosav1.GetStorageResponse {
		started, err := storage.StartStorageJob(ctx, connect.NewRequest(&prosav1.StartStorageJobRequest{Kind: "check", Reads: "all"}))
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			job, err := files.Job(ctx, started.Msg.Job.Id)
			return err == nil && job.State == rawstore.Done
		}, 10*time.Second, 20*time.Millisecond)
		seen, err := storage.GetStorage(ctx, connect.NewRequest(&prosav1.GetStorageRequest{}))
		require.NoError(t, err)
		return seen.Msg
	}
	seen := check()
	require.Len(t, seen.Problems, 1)
	require.Len(t, seen.Checks, 1)
	require.Empty(t, seen.Problems[0].NoSender)
	require.Equal(t, "month", seen.Routine.Every)

	accept := func() error {
		_, err := storage.AcceptStorageLoss(ctx, connect.NewRequest(&prosav1.AcceptStorageLossRequest{SessionIds: []string{"one"}}))
		return err
	}
	told := func() (at *time.Time) {
		require.NoError(t, pool.QueryRow(ctx, `SELECT told_at FROM storage_problems`).Scan(&at))
		return at
	}
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(accept()))
	_, err = device.Manifest(ctx, connect.NewRequest(&prosav1.ManifestRequest{OnlyCompares: true}))
	require.NoError(t, err)
	require.Nil(t, told())
	manifest, err := device.Manifest(ctx, connect.NewRequest(&prosav1.ManifestRequest{}))
	require.NoError(t, err)
	require.Empty(t, manifest.Msg.Entries[0].RawHash)
	require.NotNil(t, told())
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(accept()), "its sync may still come to it")
	_, err = pool.Exec(ctx, `UPDATE storage_problems SET told_at = NOW() - INTERVAL '1 day'`)
	require.NoError(t, err)
	_, err = device.Manifest(ctx, connect.NewRequest(&prosav1.ManifestRequest{}))
	require.NoError(t, err)
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(accept()), "and so may this one")
	_, err = pool.Exec(ctx, `UPDATE storage_problems SET asked_at = asked_at - INTERVAL '2 hours'`)
	require.NoError(t, err)
	require.NoError(t, accept())

	seen = check()
	require.Zero(t, seen.ProblemCount)
	require.EqualValues(t, 1, seen.LossCount)
	require.EqualValues(t, 1, seen.Places[0].BadFiles)
	require.EqualValues(t, 1, seen.Places[0].LostFiles)
	require.Zero(t, seen.Checks[0].FailedFiles)
	require.EqualValues(t, 1, seen.Checks[0].LostFiles)
	require.FileExists(t, uri())
	one, err := sessions.Get(ctx, connect.NewRequest(&prosav1.GetRequest{Id: "one"}))
	require.NoError(t, err)
	require.NotNil(t, one.Msg.RawProblem.AcceptedAt)

	push("body") // the device had it after all
	seen = check()
	require.Zero(t, seen.LossCount)
	require.Zero(t, seen.ProblemCount)
	one, err = sessions.Get(ctx, connect.NewRequest(&prosav1.GetRequest{Id: "one"}))
	require.NoError(t, err)
	require.Nil(t, one.Msg.RawProblem)
}

func TestTheRoutineOfChecks(t *testing.T) {
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	files, err := rawstore.Open(ctx, pool, []rawstore.Setting{{Name: "main", Var: "PROSA_STORAGE", Main: true, Address: "file://" + t.TempDir()}})
	require.NoError(t, err)
	t.Cleanup(files.Close)
	storage, _, _ := callers(t, pool, files, "")
	set := func(every, reads string) error {
		_, err := storage.SetStorageRoutine(ctx, connect.NewRequest(&prosav1.SetStorageRoutineRequest{Every: every, Reads: reads}))
		return err
	}
	for _, wrong := range [][2]string{{"", ""}, {"day", "all"}, {"week", "none"}, {"week", ""}} {
		require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(set(wrong[0], wrong[1])))
	}
	require.NoError(t, set("week", "all"))
	require.NoError(t, set("never", "near"))
	seen, err := storage.GetStorage(ctx, connect.NewRequest(&prosav1.GetStorageRequest{}))
	require.NoError(t, err)
	require.Equal(t, "never", seen.Msg.Routine.Every)
	require.Equal(t, "near", seen.Msg.Routine.Reads)
	require.Nil(t, seen.Msg.Routine.Next)
	_, err = storage.StartStorageJob(ctx, connect.NewRequest(&prosav1.StartStorageJobRequest{Kind: "check"}))
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

// The server stops right after a push of the same transcript by a newer importer, and the
// file that came with it is lost. The one before is whole, and a check finds it.
func TestACheckRepairsFromTheFileThatAPushReplaced(t *testing.T) {
	ctx := t.Context()
	p := &pushed{T: t, pool: newHandlersPostgresPool(t, ctx)}
	insertDeviceToken(t, ctx, p.pool, "device-a", "bearer-a")
	files, err := rawstore.Open(ctx, p.pool, []rawstore.Setting{{Name: "main", Var: "PROSA_STORAGE", Main: true, Address: "file://" + t.TempDir()}})
	require.NoError(t, err)
	t.Cleanup(files.Close)
	push := func(pool *pgxpool.Pool, version int32) error {
		req := kindSessionPush("bearer-a", "one", "", "body")
		req.Msg.Session.ProjectionVersion = version
		_, err := newPushClient(t, pool, files, "admin-token").Push(ctx, req)
		return err
	}
	at := func() (path string) {
		require.NoError(t, p.pool.QueryRow(ctx, `SELECT raw_uri FROM sessions`).Scan(&path))
		return strings.TrimPrefix(path, "file://")
	}
	require.NoError(t, push(p.pool, 1))
	before := at()
	require.Error(t, push(p.losing(false), 2))
	now := at()
	require.NotEqual(t, before, now)
	require.FileExists(t, before)
	require.NoError(t, os.Remove(now))

	go files.Work(ctx)
	job, err := files.Check(ctx, rawstore.ReadAll)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		job, err = files.Job(ctx, job.ID)
		return err == nil && job.State == rawstore.Done
	}, 10*time.Second, 20*time.Millisecond)
	require.EqualValues(t, 1, job.Fixed)
	require.Zero(t, job.Failed)
	require.FileExists(t, at())
}

// A push that began before a move commits after it, by the handler that devices use.
func TestPushesAndAMove(t *testing.T) {
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	old, next := t.TempDir(), t.TempDir()
	files, err := rawstore.Open(ctx, pool, []rawstore.Setting{
		{Name: "main", Var: "PROSA_STORAGE", Main: true, Address: "file://" + old},
		{Name: "next", Var: "PROSA_STORAGE_NEXT", Address: "file://" + next},
	})
	require.NoError(t, err)
	t.Cleanup(files.Close)
	client := newPushClient(t, pool, files, "admin-token")
	push := func(id, body string) error {
		_, err := client.Push(ctx, kindSessionPush("bearer-a", id, "", body))
		return err
	}
	stored := func(dir string) (n int) {
		require.NoError(t, filepath.WalkDir(filepath.Join(dir, "device-a"), func(_ string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				n++
			}
			return nil
		}))
		return n
	}
	bodies := map[string]string{"late": "arrives late"}
	for i := range 8 {
		id := fmt.Sprintf("s%d", i)
		bodies[id] = "first " + id
		require.NoError(t, push(id, bodies[id]))
	}

	// The upload is over, and the commit waits for its turn.
	turn, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = turn.Rollback(ctx) }()
	_, err = turn.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('late'))`)
	require.NoError(t, err)
	late := make(chan error, 1)
	go func() { late <- push("late", bodies["late"]) }()
	require.Eventually(t, func() bool { return stored(old) == 9 }, 10*time.Second, 10*time.Millisecond)

	to, err := files.Named("next")
	require.NoError(t, err)
	job, err := files.Move(ctx, to, true)
	require.NoError(t, err)
	go files.Work(ctx)
	for i := range 4 { // these are replaced while they move
		id := fmt.Sprintf("s%d", i)
		bodies[id] += " second " + id // an append, so the first file can go
		require.NoError(t, push(id, bodies[id]))
	}
	require.Eventually(t, func() bool {
		job, err = files.Job(ctx, job.ID)
		return err == nil && job.State == rawstore.Done
	}, 10*time.Second, 20*time.Millisecond)
	require.Empty(t, late, "it waits for the other change of that session")
	require.NoError(t, turn.Rollback(ctx))
	require.NoError(t, <-late)

	for id, body := range bodies {
		var uri, synced string
		require.NoError(t, pool.QueryRow(ctx, `SELECT raw_uri, last_hash FROM sessions JOIN sync_state ON session_id = id WHERE id = $1`, id).Scan(&uri, &synced))
		require.True(t, strings.HasPrefix(uri, "file://"+next), "%s is at %s", id, uri)
		rc, _, err := files.OpenURI(ctx, uri, int64(len(body)), 0, -1)
		require.NoError(t, err)
		got, err := io.ReadAll(rc)
		require.NoError(t, err)
		require.NoError(t, rc.Close())
		require.Equal(t, body, string(got))
		sum := sha256.Sum256(got)
		require.Equal(t, hex.EncodeToString(sum[:]), synced)
	}
	require.Equal(t, len(bodies), stored(next), "one file for each session")
	require.Zero(t, stored(old), "and nothing is left behind")
}
