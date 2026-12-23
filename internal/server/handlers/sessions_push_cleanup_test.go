package handlers

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jackc/pgx/v5/pgxpool"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/server/auth"
	"github.com/c3-oss/prosa/internal/server/storage"
)

// When a metadata write fails, the raw object uploaded earlier in Push must
// not be left orphaned in the bucket. We force the tx to fail by dropping
// the turns table so replaceTurns errors after upsertSession has run, then
// assert the just-uploaded object was cleaned up and the session row was
// rolled back. See issue #87.
func TestSessionsPushCleansUpRawOnMetadataFailure(t *testing.T) {
	ctx := context.Background()
	pool := newHandlersPostgresPool(t, ctx)
	obj, fake := newTestObjectStoreWithFake(t)

	const (
		adminToken = "admin-token"
		bearer     = "device-bearer"
		deviceID   = "device-a"
		sessionID  = "session-cleanup"
		agent      = "codex"
	)
	insertDeviceToken(t, ctx, pool, deviceID, bearer)

	// Force replaceTurns to fail mid-tx.
	_, err := pool.Exec(ctx, `DROP TABLE turns CASCADE`)
	require.NoError(t, err)

	client := newPushClient(t, pool, obj, adminToken)
	started := time.Date(2026, 5, 30, 12, 0, 0, 0, time.UTC)
	key := rawKey(deviceID, agent, sessionID, started.UTC())

	pushReq := connect.NewRequest(&prosav1.PushRequest{
		Session: &prosav1.Session{
			Id:             sessionID,
			Agent:          agent,
			StartedAt:      timestamppb.New(started),
			LastActivityAt: timestamppb.New(started),
			RawHash:        sha256Hex([]byte("raw")),
			RawSize:        3,
		},
		Raw:   []byte("raw"),
		Turns: []*prosav1.Turn{{Role: "user", Content: "hi", Ts: timestamppb.New(started)}},
	})
	pushReq.Header().Set("Authorization", "Bearer "+bearer)

	_, err = client.Push(ctx, pushReq)
	require.Error(t, err)
	require.Equal(t, connect.CodeInternal, connect.CodeOf(err))

	// Object was uploaded then removed on the rollback path: no orphan.
	_, found := fake.object(key)
	require.False(t, found, "orphaned raw object was not cleaned up")

	// Metadata was rolled back: no session row leaked.
	var count int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM sessions WHERE id = $1`, sessionID).Scan(&count))
	require.Zero(t, count)
}

// A re-push that overwrites an already-stored object must not delete it when
// the metadata tx fails: the pre-existing object is still referenced by the
// previously committed sessions row. Only newly-created objects are eligible
// for cleanup.
func TestSessionsPushKeepsPreexistingRawOnMetadataFailure(t *testing.T) {
	ctx := context.Background()
	pool := newHandlersPostgresPool(t, ctx)
	obj, fake := newTestObjectStoreWithFake(t)

	const (
		adminToken = "admin-token"
		bearer     = "device-bearer"
		deviceID   = "device-a"
		sessionID  = "session-repush"
		agent      = "codex"
	)
	insertDeviceToken(t, ctx, pool, deviceID, bearer)

	started := time.Date(2026, 5, 30, 12, 0, 0, 0, time.UTC)
	key := rawKey(deviceID, agent, sessionID, started.UTC())
	fake.put(key, []byte("previously-committed-raw"))

	_, err := pool.Exec(ctx, `DROP TABLE turns CASCADE`)
	require.NoError(t, err)

	client := newPushClient(t, pool, obj, adminToken)
	pushReq := connect.NewRequest(&prosav1.PushRequest{
		Session: &prosav1.Session{
			Id:             sessionID,
			Agent:          agent,
			StartedAt:      timestamppb.New(started),
			LastActivityAt: timestamppb.New(started),
			RawHash:        sha256Hex([]byte("raw")),
			RawSize:        3,
		},
		Raw:   []byte("raw"),
		Turns: []*prosav1.Turn{{Role: "user", Content: "hi", Ts: timestamppb.New(started)}},
	})
	pushReq.Header().Set("Authorization", "Bearer "+bearer)

	_, err = client.Push(ctx, pushReq)
	require.Error(t, err)

	_, found := fake.object(key)
	require.True(t, found, "pre-existing raw object must not be deleted on failure")
}

// A client that hangs up once its transcript has replaced the one before does
// not leave it under the row of the old one.
func TestPushGoesOnWithoutItsClient(t *testing.T) {
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	obj, fake := newTestObjectStoreWithFake(t)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	_, handler := prosav1connect.NewSessionsServiceHandler(
		NewSessionsHandler(pool, obj), connect.WithInterceptors(auth.Interceptor(auth.New(pool, "admin-token", "http://panel.test"))),
	)
	ended := make(chan struct{}, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		context.AfterFunc(r.Context(), func() { ended <- struct{}{} })
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	client := prosav1connect.NewSessionsServiceClient(server.Client(), server.URL)
	pushKindSession(t, ctx, client, "bearer-a", "one", "parent", "old")
	<-ended

	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	require.NoError(t, lockFamilies(ctx, tx, "parent"))
	calling, hangUp := context.WithCancel(ctx)
	defer hangUp()
	pushed := make(chan error, 1)
	go func() {
		_, err := client.Push(calling, kindSessionPush("bearer-a", "one", "parent", "new"))
		pushed <- err
	}()
	waitForOther(t, ctx, pool, tx, pushed)
	hangUp()
	require.Equal(t, connect.CodeCanceled, connect.CodeOf(<-pushed))
	<-ended // the server knows
	require.NoError(t, tx.Rollback(ctx))

	stored := func(query string) (hash string) {
		require.NoError(t, pool.QueryRow(ctx, query).Scan(&hash))
		return hash
	}
	require.Eventually(t, func() bool {
		return stored(`SELECT last_hash FROM sync_state WHERE session_id = 'one'`) == sha256Hex([]byte("new"))
	}, 5*time.Second, 10*time.Millisecond)
	require.Equal(t, sha256Hex([]byte("new")), stored(`SELECT raw_hash FROM sessions WHERE id = 'one'`))
	raw, found := fake.object(rawKey("device-a", "codex", "one", time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)))
	require.True(t, found)
	require.Equal(t, "new", string(raw))
}

func newPushClient(t *testing.T, pool *pgxpool.Pool, obj *storage.ObjectStore, adminToken string) prosav1connect.SessionsServiceClient {
	t.Helper()
	mux := http.NewServeMux()
	authSvc := auth.New(pool, adminToken, "http://panel.test")
	path, handler := prosav1connect.NewSessionsServiceHandler(
		NewSessionsHandler(pool, obj),
		connect.WithInterceptors(auth.Interceptor(authSvc)),
	)
	mux.Handle(path, handler)

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return prosav1connect.NewSessionsServiceClient(server.Client(), server.URL)
}

// deafConn loses the answers of the database once a commit is under way.
type deafConn struct {
	net.Conn
	armed *atomic.Bool
	deaf  atomic.Bool
}

func (c *deafConn) Write(b []byte) (int, error) {
	if c.armed.Load() && bytes.Contains(b, []byte("commit\x00")) {
		c.deaf.Store(true)
	}
	return c.Conn.Write(b)
}

func (c *deafConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if err == nil && c.deaf.Load() {
		return 0, io.ErrUnexpectedEOF
	}
	return n, err
}

// The transcript of a push stays when Postgres committed it and only the
// answer was lost.
func TestPushKeepsATranscriptThatMayBeCommitted(t *testing.T) {
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	obj, fake := newTestObjectStoreWithFake(t)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	var armed atomic.Bool
	cfg := pool.Config()
	dial := cfg.ConnConfig.DialFunc
	cfg.ConnConfig.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		return &deafConn{Conn: conn, armed: &armed}, err
	}
	deaf, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(deaf.Close)
	client := newPushClient(t, deaf, obj, "admin-token")

	armed.Store(true)
	_, err = client.Push(ctx, kindSessionPush("bearer-a", "one", "", "raw"))
	require.Equal(t, connect.CodeInternal, connect.CodeOf(err))
	armed.Store(false)
	var hash string
	require.NoError(t, pool.QueryRow(ctx, `SELECT last_hash FROM sync_state WHERE session_id = 'one'`).Scan(&hash))
	require.Equal(t, sha256Hex([]byte("raw")), hash)
	raw, found := fake.object(rawKey("device-a", "codex", "one", time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)))
	require.True(t, found)
	require.Equal(t, "raw", string(raw))
	again, err := client.Push(ctx, kindSessionPush("bearer-a", "one", "", "raw"))
	require.NoError(t, err)
	require.True(t, again.Msg.Skipped)
}

// A client that hangs up while its transcript is on the way to the store does
// not leave it under the row of the old one.
func TestPushStoresWithoutItsClient(t *testing.T) {
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	obj, fake := newTestObjectStoreWithFake(t)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	client := newPushClient(t, pool, obj, "admin-token")
	pushKindSession(t, ctx, client, "bearer-a", "one", "", "old")

	calling, hangUp := context.WithCancel(ctx)
	defer hangUp()
	answer := make(chan struct{})
	fake.stored = func() {
		hangUp()
		<-answer
	}
	_, err := client.Push(calling, kindSessionPush("bearer-a", "one", "", "new"))
	require.Equal(t, connect.CodeCanceled, connect.CodeOf(err))
	time.Sleep(50 * time.Millisecond) // for the server to know
	close(answer)
	require.Eventually(t, func() bool {
		var hash string
		require.NoError(t, pool.QueryRow(ctx, `SELECT last_hash FROM sync_state WHERE session_id = 'one'`).Scan(&hash))
		return hash == sha256Hex([]byte("new"))
	}, 5*time.Second, 10*time.Millisecond)
}

// Two first pushes of a session, of which one fails, leave the transcript of
// the other.
func TestPushesOfASessionDoNotTouchEachOther(t *testing.T) {
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	obj, fake := newTestObjectStoreWithFake(t)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	client := newPushClient(t, pool, obj, "admin-token")
	_, err := pool.Exec(ctx, `ALTER TABLE turns ADD CONSTRAINT polite CHECK (content <> 'bad')`)
	require.NoError(t, err)

	first, second := make(chan struct{}), make(chan struct{})
	var puts atomic.Int32
	fake.stored = func() {
		if puts.Add(1) == 1 {
			close(first)
			<-second
		}
	}
	failed, pushed := make(chan error, 1), make(chan error, 1)
	go func() {
		req := kindSessionPush("bearer-a", "one", "", "one")
		req.Msg.Turns[0].Content = "bad"
		_, err := client.Push(ctx, req)
		failed <- err
	}()
	<-first
	go func() {
		_, err := client.Push(ctx, kindSessionPush("bearer-a", "one", "", "two"))
		pushed <- err
	}()
	time.Sleep(50 * time.Millisecond) // for the other to get as far as it can
	close(second)
	require.Error(t, <-failed)
	require.NoError(t, <-pushed)
	raw, found := fake.object(rawKey("device-a", "codex", "one", time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)))
	require.True(t, found)
	require.Equal(t, "two", string(raw))
}

// A push that waits for another transaction does not hold up a server that
// stops.
func TestCloseEndsAPushThatWaits(t *testing.T) {
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	obj, fake := newTestObjectStoreWithFake(t)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	sessions := NewSessionsHandler(pool, obj)
	_, handler := prosav1connect.NewSessionsServiceHandler(
		sessions, connect.WithInterceptors(auth.Interceptor(auth.New(pool, "admin-token", "http://panel.test"))),
	)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := prosav1connect.NewSessionsServiceClient(server.Client(), server.URL)

	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	require.NoError(t, lockFamilies(ctx, tx, "one"))
	pushed := make(chan error, 1)
	go func() {
		_, err := client.Push(ctx, kindSessionPush("bearer-a", "one", "", "raw"))
		pushed <- err
	}()
	waitForOther(t, ctx, pool, tx, pushed)
	sessions.Close()
	select {
	case err := <-pushed:
		require.Error(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the push still waits")
	}
	_, found := fake.object(rawKey("device-a", "codex", "one", time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)))
	require.False(t, found)
}
