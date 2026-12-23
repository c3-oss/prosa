package handlers

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/server/auth"
	"github.com/c3-oss/prosa/internal/server/storage"
)

// A row and the object it names change together, whatever becomes of a push.
type pushed struct {
	*testing.T
	pool   *pgxpool.Pool
	obj    *storage.ObjectStore
	fake   *fakeS3
	client prosav1connect.SessionsServiceClient
}

func newPushed(t *testing.T) *pushed {
	t.Helper()
	p := &pushed{T: t, pool: newHandlersPostgresPool(t, t.Context())}
	p.obj, p.fake = newTestObjectStoreWithFake(t)
	p.client = newPushClient(t, p.pool, p.obj, "admin-token")
	insertDeviceToken(t, t.Context(), p.pool, "device-a", "bearer-a")
	_, err := p.pool.Exec(t.Context(), `ALTER TABLE turns ADD CONSTRAINT polite CHECK (content <> 'bad')`)
	require.NoError(t, err)
	return p
}

func (p *pushed) push(body string) error {
	_, err := p.client.Push(p.Context(), kindSessionPush("bearer-a", "one", "", body))
	return err
}

// fail pushes a transcript whose metadata the database does not take.
func (p *pushed) fail(body string) error {
	req := kindSessionPush("bearer-a", "one", "", body)
	req.Msg.Turns[0].Content = "bad"
	_, err := p.client.Push(p.Context(), req)
	return err
}

func (p *pushed) raw() string {
	p.Helper()
	req := connect.NewRequest(&prosav1.GetRawRequest{Id: "one"})
	req.Header().Set("Authorization", "Bearer bearer-a")
	resp, err := p.client.GetRaw(p.Context(), req)
	require.NoError(p, err)
	return string(resp.Msg.Chunk)
}

// requireStored checks what the row says, what it leads to, and that there is
// nothing else.
func (p *pushed) requireStored(body string) {
	p.Helper()
	req := connect.NewRequest(&prosav1.ManifestRequest{})
	req.Header().Set("Authorization", "Bearer bearer-a")
	resp, err := p.client.Manifest(p.Context(), req)
	require.NoError(p, err)
	require.Len(p, resp.Msg.Entries, 1)
	require.Equal(p, sha256Hex([]byte(body)), resp.Msg.Entries[0].RawHash)
	require.Equal(p, body, p.raw())
	require.Equal(p, []string{body}, p.fake.bodies())
}

func TestPushLeavesNothingBehindWhenItFails(t *testing.T) {
	p := newPushed(t)
	require.Equal(t, connect.CodeInternal, connect.CodeOf(p.fail("raw")))
	require.Empty(t, p.fake.bodies())
	var rows int
	require.NoError(t, p.pool.QueryRow(t.Context(), `SELECT count(*) FROM sessions`).Scan(&rows))
	require.Zero(t, rows)
}

func TestPushReplacesARowAndItsObjectTogether(t *testing.T) {
	p := newPushed(t)
	require.NoError(t, p.push("old"))
	p.requireStored("old")
	require.Error(t, p.fail("new"))
	p.requireStored("old")
	require.NoError(t, p.push("new"))
	p.requireStored("new")
}

// Two pushes have both stored their transcript, perhaps on two servers, before
// either writes its metadata.
func TestPushesOfASessionDoNotTouchEachOther(t *testing.T) {
	p := newPushed(t)
	require.NoError(t, p.push("old"))
	var both sync.WaitGroup
	both.Add(2)
	p.fake.stored = func() {
		both.Done()
		both.Wait()
	}
	failed, done := make(chan error, 1), make(chan error, 1)
	go func() { failed <- p.fail("bad") }()
	go func() { done <- p.push("new") }()
	require.Error(t, <-failed)
	require.NoError(t, <-done)
	p.requireStored("new")

	both.Add(2)
	for range 2 {
		go func() { done <- p.push("newer") }()
	}
	require.NoError(t, <-done)
	require.NoError(t, <-done)
	p.requireStored("newer")
}

// A client that hangs up after its transcript is stored takes nothing from the
// one before.
func TestPushWithoutItsClientLeavesTheOneBefore(t *testing.T) {
	p := newPushed(t)
	client, ended := newWatchedClient(t, p.pool, p.obj)
	require.NoError(t, p.push("old"))
	calling, hangUp := context.WithCancel(t.Context())
	defer hangUp()
	p.fake.stored = func() {
		hangUp()
		<-ended // the server knows
	}
	_, err := client.Push(calling, kindSessionPush("bearer-a", "one", "", "new"))
	require.Equal(t, connect.CodeCanceled, connect.CodeOf(err))
	require.Eventually(t, func() bool { return len(p.fake.bodies()) == 1 }, 5*time.Second, time.Millisecond)
	p.requireStored("old")
}

// beforeQuery runs on the way to the database.
type beforeQuery func(sql string)

func (f beforeQuery) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	f(q.SQL)
	return ctx
}

func (beforeQuery) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// tracedPool is another pool of the same database.
func tracedPool(t *testing.T, ctx context.Context, pool *pgxpool.Pool, before beforeQuery, change func(*pgxpool.Config)) *pgxpool.Pool {
	t.Helper()
	cfg := pool.Config()
	cfg.ConnConfig.Tracer = before
	if change != nil {
		change(cfg)
	}
	traced, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(traced.Close)
	return traced
}

// deafConn loses what the database answers.
type deafConn struct {
	net.Conn
	deaf *atomic.Bool
}

func (c deafConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if err == nil && c.deaf.Load() {
		return 0, io.ErrUnexpectedEOF
	}
	return n, err
}

// The transcript of a push stays when Postgres committed it and only the
// answer was lost.
func TestPushKeepsATranscriptThatMayBeCommitted(t *testing.T) {
	p := newPushed(t)
	var deaf atomic.Bool
	losing := tracedPool(t, t.Context(), p.pool, func(sql string) { deaf.Store(sql == "commit") }, func(cfg *pgxpool.Config) {
		dial := cfg.ConnConfig.DialFunc
		cfg.ConnConfig.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dial(ctx, network, addr)
			return deafConn{conn, &deaf}, err
		}
	})
	_, err := newPushClient(t, losing, p.obj, "admin-token").Push(t.Context(), kindSessionPush("bearer-a", "one", "", "raw"))
	require.Equal(t, connect.CodeInternal, connect.CodeOf(err))
	p.requireStored("raw")
	again, err := p.client.Push(t.Context(), kindSessionPush("bearer-a", "one", "", "raw"))
	require.NoError(t, err)
	require.True(t, again.Msg.Skipped)
}

// A push between the row and its object does not fail who reads them.
func TestGetRawFollowsAReplacedTranscript(t *testing.T) {
	p := newPushed(t)
	require.NoError(t, p.push("old"))
	var once sync.Once
	p.fake.asked = func() { once.Do(func() { assert.NoError(t, p.push("new")) }) }
	require.Equal(t, "new", p.raw())

	for _, key := range p.fake.keys() {
		require.NoError(t, p.obj.Remove(t.Context(), key))
	}
	req := connect.NewRequest(&prosav1.GetRawRequest{Id: "one"})
	req.Header().Set("Authorization", "Bearer bearer-a")
	_, err := p.client.GetRaw(t.Context(), req)
	require.Equal(t, connect.CodeInternal, connect.CodeOf(err))
}

// newWatchedClient also tells when the context of each request ends.
func newWatchedClient(t *testing.T, pool *pgxpool.Pool, obj *storage.ObjectStore) (prosav1connect.SessionsServiceClient, <-chan struct{}) {
	t.Helper()
	_, handler := prosav1connect.NewSessionsServiceHandler(
		NewSessionsHandler(pool, obj), connect.WithInterceptors(auth.Interceptor(auth.New(pool, "admin-token", "http://panel.test"))),
	)
	ended := make(chan struct{}, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		context.AfterFunc(r.Context(), func() { ended <- struct{}{} })
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return prosav1connect.NewSessionsServiceClient(server.Client(), server.URL), ended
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
