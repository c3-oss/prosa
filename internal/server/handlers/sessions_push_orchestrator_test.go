package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/server/auth"
	"github.com/c3-oss/prosa/internal/sessionkind"
	"github.com/c3-oss/prosa/pkg/session"
)

// TestPushReconcilesOrchestratorKind covers issue #249: the server-side
// orchestrator tag must be pruned when a child loses or changes its parent,
// not just added. A re-parented or de-parented child should never leave a
// stale orchestrator classification on its former parent.
func TestPushReconcilesOrchestratorKind(t *testing.T) {
	ctx := context.Background()
	pool := newHandlersPostgresPool(t, ctx)
	obj := newTestObjectStore(t)

	const (
		adminToken = "admin-token"
		bearer     = "device-bearer"
		deviceID   = "device-orch"
	)
	insertDeviceToken(t, ctx, pool, deviceID, bearer)

	mux := http.NewServeMux()
	authSvc := auth.New(pool, adminToken, "http://panel.test")
	path, handler := prosav1connect.NewSessionsServiceHandler(
		NewSessionsHandler(pool, obj),
		connect.WithInterceptors(auth.Interceptor(authSvc)),
	)
	mux.Handle(path, handler)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client := prosav1connect.NewSessionsServiceClient(server.Client(), server.URL)

	hasOrch := func(id string) bool {
		req := connect.NewRequest(&prosav1.GetRequest{Id: id})
		req.Header().Set("Authorization", "Bearer "+bearer)
		resp, err := client.Get(ctx, req)
		require.NoError(t, err)
		return slices.Contains(resp.Msg.Session.Kinds, sessionkind.KindOrchestrator)
	}
	push := func(id, parent, body string) {
		pushKindSession(t, ctx, client, bearer, id, parent, body)
	}

	// Parent on its own is not an orchestrator; its first child makes it one.
	push("p1", "", "p1 v1")
	require.False(t, hasOrch("p1"))
	push("c1", "p1", "c1 v1")
	require.True(t, hasOrch("p1"))

	// De-parent the child (fresh raw so the push is not idempotency-skipped):
	// p1 has no children left and must be pruned.
	push("c1", "", "c1 v2")
	require.False(t, hasOrch("p1"))

	// Reassign the child to a new parent: the old parent stays clear and the
	// new parent gains the tag.
	push("p2", "", "p2 v1")
	push("c1", "p2", "c1 v3")
	require.False(t, hasOrch("p1"))
	require.True(t, hasOrch("p2"))
}

// Two pushes at once see neither what the other changes nor that it does.
func TestPushesAtOnceKeepTheOrchestratorKind(t *testing.T) {
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	push := newPusher(t, ctx, pool)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	// during runs a push while another one, which does first, is about to commit.
	during := func(first func(pgx.Tx), push func()) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback(context.Background()) }()
		first(tx)
		done := make(chan error, 1)
		time.AfterFunc(200*time.Millisecond, func() { done <- tx.Commit(ctx) })
		push()
		require.NoError(t, <-done)
	}
	orchestrates := func(id string) (yes bool) {
		require.NoError(t, pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM session_kinds WHERE session_id = $1 AND kind = $2)`, id, sessionkind.KindOrchestrator).Scan(&yes))
		return yes
	}

	push("parent", "", "1")
	push("one", "parent", "1")
	push("two", "parent", "1")
	require.True(t, orchestrates("parent"))
	during(func(tx pgx.Tx) {
		require.NoError(t, lockFamilies(ctx, tx, "one", "parent"))
		_, err := tx.Exec(ctx, `UPDATE sessions SET parent_session_id = NULL WHERE id = 'one'`)
		require.NoError(t, err)
		require.NoError(t, reconcileOrchestratorKinds(ctx, tx, "one", "parent"))
	}, func() { push("two", "", "2") })
	require.False(t, orchestrates("parent"), "both subagents left")

	during(func(tx pgx.Tx) {
		require.NoError(t, lockFamilies(ctx, tx, "late"))
		pushRow(t, ctx, tx, "late")
	}, func() { push("one", "late", "3") })
	require.True(t, orchestrates("late"), "it arrived with its subagent")
}

// newPusher returns a push of a one-turn session. Another body is another raw
// transcript, which the server takes in.
func newPusher(t *testing.T, ctx context.Context, pool *pgxpool.Pool) func(id, parent, body string) {
	t.Helper()
	insertDeviceToken(t, ctx, pool, "device-push", "bearer-push")
	mux := http.NewServeMux()
	path, handler := prosav1connect.NewSessionsServiceHandler(
		NewSessionsHandler(pool, newTestObjectStore(t)),
		connect.WithInterceptors(auth.Interceptor(auth.New(pool, "admin-token", "http://panel.test"))),
	)
	mux.Handle(path, handler)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client := prosav1connect.NewSessionsServiceClient(server.Client(), server.URL)
	return func(id, parent, body string) {
		t.Helper()
		pushKindSession(t, ctx, client, "bearer-push", id, parent, id+body)
	}
}

// pushKindSession pushes a one-turn session with the given id and optional
// parent. Each call should use a distinct body so the raw hash changes and
// the server does not short-circuit the push as already-synced.
func pushKindSession(t *testing.T, ctx context.Context, client prosav1connect.SessionsServiceClient, bearer, id, parent, body string) {
	t.Helper()
	raw := []byte(body)
	started := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	req := connect.NewRequest(&prosav1.PushRequest{
		Session: &prosav1.Session{
			Id:              id,
			Agent:           "codex",
			DeviceId:        "spoofed",
			ProjectPath:     "/work/prosa",
			StartedAt:       timestamppb.New(started),
			LastActivityAt:  timestamppb.New(started.Add(time.Minute)),
			RawHash:         sha256Hex(raw),
			RawSize:         int64(len(raw)),
			ParentSessionId: parent,
			Usage:           &prosav1.TokenUsage{TotalTokens: 10, InputTokens: 8, OutputTokens: 2},
		},
		Turns: []*prosav1.Turn{
			{Role: "user", Kind: session.KindMessage, Content: "hi", Ts: timestamppb.New(started)},
		},
		Raw: raw,
	})
	req.Header().Set("Authorization", "Bearer "+bearer)
	resp, err := client.Push(ctx, req)
	require.NoError(t, err)
	require.False(t, resp.Msg.Skipped)
}
