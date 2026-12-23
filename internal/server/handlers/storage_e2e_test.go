package handlers

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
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
		bodies[id] = "second " + id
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
		rc, _, err := files.OpenURI(ctx, uri, 0, -1)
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

// A device keeps its file when the server keeps its own over SFTP, and hears it beforehand.
func TestADeviceKeepsWhatIsOverSFTP(t *testing.T) {
	at := os.Getenv("PROSA_TEST_SFTP")
	if at == "" {
		t.Skip("PROSA_TEST_SFTP is not set")
	}
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	far := rawstore.Setting{Name: "far", Var: "PROSA_STORAGE", Main: true, Address: at + "/raw/" + strings.ToLower(rand.Text()), Secret: "prosa"}
	_, err := rawstore.Open(ctx, pool, []rawstore.Setting{far})
	require.Error(t, err)
	_, key, _ := strings.Cut(err.Error(), "hostkey=")
	far.Address += "?hostkey=" + strings.Fields(key)[0]
	near := rawstore.Setting{Name: "near", Var: "PROSA_STORAGE_NEAR", Address: "file://" + t.TempDir()}
	files, err := rawstore.Open(ctx, pool, []rawstore.Setting{far, near})
	require.NoError(t, err)
	t.Cleanup(files.Close)
	client := newPushClient(t, pool, files, "admin-token")

	for name, unproven := range map[string]bool{"far": true, "near": false} {
		place, err := files.Named(name)
		require.NoError(t, err)
		require.NoError(t, files.Choose(ctx, place))
		push := kindSessionPush("bearer-a", name, "", "body of "+name)
		_, err = client.Push(ctx, push)
		require.NoError(t, err)

		ask := connect.NewRequest(&prosav1.ConfirmRawRequest{Id: name, RawHash: push.Msg.Session.RawHash})
		ask.Header().Set("Authorization", "Bearer bearer-a")
		said, err := client.ConfirmRaw(ctx, ask)
		require.NoError(t, err)
		require.Equal(t, unproven, said.Msg.Unproven)
		require.Equal(t, !unproven, said.Msg.Held)

		list := connect.NewRequest(&prosav1.ManifestRequest{})
		list.Header().Set("Authorization", "Bearer bearer-a")
		manifest, err := client.Manifest(ctx, list)
		require.NoError(t, err)
		i := slices.IndexFunc(manifest.Msg.Entries, func(e *prosav1.ManifestEntry) bool { return e.Id == name })
		require.Equal(t, unproven, manifest.Msg.Entries[i].Unproven)
		require.Equal(t, push.Msg.Session.RawHash, manifest.Msg.Entries[i].RawHash, "nothing is sent again")
	}

	// A newer version over SFTP takes the place of one over SFTP, and of no other.
	place, err := files.Named("far")
	require.NoError(t, err)
	require.NoError(t, files.Choose(ctx, place))
	for _, body := range []string{"second", "third"} {
		for _, id := range []string{"near", "far"} {
			_, err = client.Push(ctx, kindSessionPush("bearer-a", id, "", body))
			require.NoError(t, err)
		}
	}
	var stays string
	require.NoError(t, pool.QueryRow(ctx, `SELECT string_agg(uri, ' ') FROM storage_copies`).Scan(&stays))
	require.True(t, strings.HasPrefix(stays, near.Address), stays)
	require.NotContains(t, stays, " ")
	require.FileExists(t, strings.TrimPrefix(stays, "file://"))

	// The version before has the same bytes when only the projection is newer, so it can repair.
	var first, sum string
	var size int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT raw_hash, size FROM storage_copies`).Scan(&first, &size))
	kept, _, err := files.OpenURI(ctx, stays, 0, -1)
	require.NoError(t, err)
	hash := sha256.New()
	_, err = io.Copy(hash, kept)
	require.NoError(t, err)
	require.NoError(t, kept.Close())
	sum = hex.EncodeToString(hash.Sum(nil))
	require.Equal(t, sum, first)
	require.Positive(t, size)

	// A place that is away is no matter of SFTP.
	alone, err := rawstore.Open(ctx, pool, []rawstore.Setting{far})
	require.NoError(t, err)
	t.Cleanup(alone.Close)
	_, err = pool.Exec(ctx, `UPDATE sessions SET raw_uri = $1 WHERE id = 'near'`, stays)
	require.NoError(t, err)
	list := connect.NewRequest(&prosav1.ManifestRequest{})
	list.Header().Set("Authorization", "Bearer bearer-a")
	manifest, err := newPushClient(t, pool, alone, "admin-token").Manifest(ctx, list)
	require.NoError(t, err)
	for _, e := range manifest.Msg.Entries {
		require.Equal(t, e.Id == "far", e.Unproven, e.Id)
		require.Equal(t, e.Id == "far", e.RawHash != "", e.Id)
	}
}
