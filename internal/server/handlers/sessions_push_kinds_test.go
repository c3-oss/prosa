package handlers

import (
	"strings"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/sessionkind"
)

func TestPushBatchesRepeatedKindsAndKeepsUnknownKinds(t *testing.T) {
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")

	var kindInserts atomic.Int64
	traced := tracedPool(t, ctx, pool, func(_ *pgx.Conn, sql string) {
		if strings.HasPrefix(strings.TrimSpace(sql), "INSERT INTO session_kinds") {
			kindInserts.Add(1)
		}
	}, nil)
	client := newPushClient(t, traced, newTestObjectStore(t), "admin-token")

	kinds := make([]string, 0, 4*2000)
	for range 2000 {
		kinds = append(kinds, sessionkind.KindGoal, "future kind", "future\x00kind", sessionkind.KindOrchestrator)
	}
	first := kindSessionPush("bearer-a", "one", "", "first")
	first.Msg.Session.Kinds = kinds
	_, err := client.Push(ctx, first)
	require.NoError(t, err)
	// At most one batch insert plus the server-owned orchestrator reconciliation.
	require.LessOrEqual(t, kindInserts.Load(), int64(2))

	get := connect.NewRequest(&prosav1.GetRequest{Id: "one", TurnLimit: 1})
	get.Header().Set("Authorization", "Bearer bearer-a")
	response, err := client.Get(ctx, get)
	require.NoError(t, err)
	require.Equal(t, []string{"future kind", sessionkind.KindGoal}, response.Msg.Session.Kinds)

	second := kindSessionPush("bearer-a", "one", "", "second")
	second.Msg.Session.Kinds = []string{sessionkind.KindOrchestrator}
	_, err = client.Push(ctx, second)
	require.NoError(t, err)
	require.LessOrEqual(t, kindInserts.Load(), int64(3))
	response, err = client.Get(ctx, get)
	require.NoError(t, err)
	require.Empty(t, response.Msg.Session.Kinds)
}
