package handlers

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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
