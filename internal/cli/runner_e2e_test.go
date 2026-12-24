package cli

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/boardmcp"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/device"
	"github.com/c3-oss/prosa/internal/runner"
	"github.com/c3-oss/prosa/internal/runner/fakeagent"
	"github.com/c3-oss/prosa/internal/runs"
	"github.com/c3-oss/prosa/internal/server"
	"github.com/c3-oss/prosa/internal/server/auth"
)

func TestMain(m *testing.M) {
	runner.BecomeAgent()
	fakeagent.Main()
	if os.Getenv(boardmcp.CredEnv) != "" { // an agent started its way to the board
		os.Exit(Execute())
	}
	os.Exit(m.Run())
}

// realLab is a server with its database, and a machine that is signed in to it.
type realLab struct {
	t      *testing.T
	db     *pgx.Conn
	folder string // of the project
	login  rpc.AuthFile

	stopServer, stopRunner func()
	conf                   server.Config
}

func newRealLab(t *testing.T) *realLab {
	t.Helper()
	dbURL := os.Getenv("PROSA_TEST_PG_URL")
	if dbURL == "" {
		t.Skip("set PROSA_TEST_PG_URL to run it")
	}
	l := &realLab{t: t}
	ctx := t.Context()
	db, err := pgx.Connect(ctx, dbURL)
	require.NoError(t, err)
	l.db = db
	schema := "runner_test_" + strings.ToLower(filepath.Base(t.TempDir())) + time.Now().Format("150405000000")
	name := pgx.Identifier{schema}.Sanitize()
	_, err = db.Exec(ctx, "CREATE SCHEMA "+name)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), "DROP SCHEMA "+name+" CASCADE")
		_ = db.Close(context.Background())
	})
	_, err = db.Exec(ctx, "SET search_path TO "+name)
	require.NoError(t, err)

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	l.folder = filepath.Join(root, "code", "shop")
	for _, dir := range []string{"bin", "home", "claude", "code/shop"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, dir), 0o700))
	}
	require.NoError(t, fakeagent.Install(filepath.Join(root, "bin")))
	t.Setenv("PATH", filepath.Join(root, "bin")+":/usr/bin:/bin")
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, "claude"))
	t.Setenv("PROSA_HOME", filepath.Join(root, "prosa"))
	t.Setenv("PROSA_CONFIG_HOME", filepath.Join(root, "conf"))
	t.Setenv("GORACE", "atexit_sleep_ms=0")

	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("ETag", `"x"`)
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(files.Close)
	free, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := free.Addr().String()
	require.NoError(t, free.Close())
	mark := "?"
	if strings.Contains(dbURL, "?") {
		mark = "&"
	}
	l.conf = server.Config{
		ListenAddr: addr, DBURL: dbURL + mark + "search_path=" + schema, AdminToken: strings.Repeat("a", 40),
		S3Endpoint: strings.TrimPrefix(files.URL, "http://"), S3Bucket: "raw", S3AccessKey: "k", S3SecretKey: "s", S3Region: "us-east-1",
	}
	l.serve()
	t.Cleanup(func() { l.stopServer() })

	_, err = db.Exec(ctx, `INSERT INTO devices(id, hostname, machine_id, friendly_name, fingerprinted_at) VALUES ($1, 'h', 'm', 'Desk', now())`, device.IDOnce())
	require.NoError(t, err)
	_, err = db.Exec(ctx, `INSERT INTO device_tokens(token_hash, device_id) VALUES ($1, $2)`, auth.HashBearer("secret"), device.IDOnce())
	require.NoError(t, err)
	l.login = rpc.AuthFile{Server: "http://" + addr, DeviceID: device.IDOnce(), Token: "secret"}
	require.NoError(t, rpc.SaveAuth(l.login))
	allowed := runner.DefaultConfig()
	allowed.Folders, allowed.Freedom = []string{filepath.Join(root, "code")}, runs.Edit
	require.NoError(t, allowed.Save())

	l.run()
	t.Cleanup(func() { l.stopRunner() })
	return l
}

func (l *realLab) serve() {
	on, off := context.WithCancel(context.Background())
	srv, err := server.New(on, l.conf)
	require.NoError(l.t, err)
	done := make(chan error, 1)
	go func() { done <- srv.Serve(on) }()
	l.stopServer = sync.OnceFunc(func() { off(); <-done; srv.Close() })
}

func (l *realLab) run() {
	on, off := context.WithCancel(context.Background())
	log := slog.New(slog.DiscardHandler)
	imp, err := openRunImporter(on, log)
	require.NoError(l.t, err)
	self, err := os.Executable()
	require.NoError(l.t, err)
	r, err := runner.New(runner.Options{Client: rpc.Runner(l.login.Server, l.login.Token), Server: l.login.Server, Import: imp.Import, Log: log, Self: self})
	require.NoError(l.t, err)
	done := make(chan error, 1)
	go func() { done <- r.Run(on) }()
	l.stopRunner = sync.OnceFunc(func() { off(); <-done; _ = imp.Close() })
}

// What an agent says has to end up in one session, once, also when the server
// or the runner goes away in the middle.
func TestOneConversationIsOneSession(t *testing.T) {
	l := newRealLab(t)
	ctx, db, login, folder := t.Context(), l.db, l.login, l.folder
	client := rpc.Runs(login.Server, login.Token)
	// said is what the server has of every session, in order.
	said := func() (out []string) {
		rows, err := db.Query(ctx, `SELECT role || ' ' || content FROM turns ORDER BY session_id, ts, id`)
		require.NoError(t, err)
		out, err = pgx.CollectRows(rows, pgx.RowTo[string])
		require.NoError(t, err)
		return out
	}
	has := func(line string) {
		t.Helper()
		require.Eventually(t, func() bool { s := said(); return len(s) > 0 && s[len(s)-1] == line }, 20*time.Second, 50*time.Millisecond, line)
	}
	var id string
	ends := func(state string) *prosav1.Run {
		t.Helper()
		var got *prosav1.Run
		require.Eventually(t, func() bool {
			resp, err := client.GetRun(ctx, connect.NewRequest(&prosav1.GetRunRequest{Id: id}))
			if err == nil {
				got = resp.Msg.Run
			}
			return err == nil && got.State == state
		}, 30*time.Second, 50*time.Millisecond, state)
		return got
	}

	require.Eventually(t, func() bool {
		resp, err := client.CreateRun(ctx, connect.NewRequest(&prosav1.CreateRunRequest{
			DeviceId: login.DeviceID, Folder: folder, Agent: "claude-code", Freedom: runs.Look, Prompt: "say one\nsleep 2500\nsay two",
		}))
		if err == nil {
			id = resp.Msg.Run.Id
		}
		return err == nil
	}, 20*time.Second, 100*time.Millisecond)
	has("assistant one")
	l.stopServer()
	time.Sleep(3 * time.Second) // the agent goes on without it
	l.serve()
	first := ends(runs.Done)
	want := []string{"user say one\nsleep 2500\nsay two", "assistant one", "assistant two"}
	has("assistant two")
	require.Equal(t, want, said())

	reply := func(body string) {
		_, err := client.ReplyToRun(ctx, connect.NewRequest(&prosav1.ReplyToRunRequest{Id: id, Body: body}))
		require.NoError(t, err)
	}
	reply("say three\nsleep 60000\nsay never")
	has("assistant three")
	l.stopRunner()
	l.run()
	require.Equal(t, first.SessionId, ends(runs.Interrupted).SessionId)
	reply("say four")
	has("assistant four")
	require.Equal(t, first.SessionId, ends(runs.Done).SessionId)
	want = append(want, "user say three\nsleep 60000\nsay never", "assistant three", "user say four", "assistant four")
	require.Equal(t, want, said())
	got, err := client.GetRun(ctx, connect.NewRequest(&prosav1.GetRunRequest{Id: id}))
	require.NoError(t, err)
	require.Len(t, got.Msg.Messages, 3)
	for _, m := range got.Msg.Messages {
		require.NotNil(t, m.TurnsBefore)
		require.Equal(t, "user "+m.Body, want[*m.TurnsBefore], "the machine and the server count the same")
	}

	// An ordinary sync finds nothing new.
	sync := newSyncCmd()
	sync.SetArgs(nil)
	sync.SetContext(ctx)
	require.NoError(t, sync.Execute())
	require.Equal(t, want, said())
	var sessions []string
	rows, err := db.Query(ctx, `SELECT id FROM sessions`)
	require.NoError(t, err)
	sessions, err = pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	require.Equal(t, []string{first.SessionId}, sessions)
}
