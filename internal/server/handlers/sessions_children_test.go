package handlers

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

func TestListCountsDirectChildrenForPagedParents(t *testing.T) {
	ctx := context.Background()
	pool := newHandlersPostgresPool(t, ctx)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer")
	client := newPushClient(t, pool, newTestObjectStore(t), "admin-token")
	start := time.Date(2026, 5, 30, 12, 0, 0, 0, time.UTC)
	push := func(id, parent string, delta time.Duration) {
		t.Helper()
		ts := timestamppb.New(start.Add(delta))
		req := connect.NewRequest(&prosav1.PushRequest{
			Session: &prosav1.Session{
				Id: id, ParentSessionId: parent, Agent: "codex",
				StartedAt: ts, LastActivityAt: ts,
				RawHash: sha256Hex([]byte(id)), RawSize: int64(len(id)),
			},
			Raw: []byte(id),
		})
		req.Header().Set("Authorization", "Bearer bearer")
		_, err := client.Push(ctx, req)
		require.NoError(t, err)
	}
	push("parent", "", 0)
	push("solo", "", -time.Minute)
	push("child", "parent", time.Minute)
	push("later", "parent", 2*time.Hour)
	push("grandchild", "child", 2*time.Minute)

	list := func(grouped bool, offset, limit int32) *prosav1.ListResponse {
		t.Helper()
		req := connect.NewRequest(&prosav1.ListRequest{
			Since: timestamppb.New(start.Add(-time.Hour)), Until: timestamppb.New(start.Add(time.Hour)),
			TopLevelOnly: grouped, Offset: offset, Limit: limit,
		})
		req.Header().Set("Authorization", "Bearer bearer")
		resp, err := client.List(ctx, req)
		require.NoError(t, err)
		return resp.Msg
	}

	first := list(true, 0, 1)
	require.Equal(t, int64(2), first.TotalCount)
	require.Len(t, first.Sessions, 1)
	require.Equal(t, "parent", first.Sessions[0].Id)
	require.Equal(t, int64(2), first.Sessions[0].ChildCount)
	second := list(true, 1, 1)
	require.Len(t, second.Sessions, 1)
	require.Zero(t, second.Sessions[0].ChildCount)
	require.Empty(t, list(true, 2, 1).Sessions)
	flat := list(false, 0, 10)
	require.Len(t, flat.Sessions, 4)
	for _, s := range flat.Sessions {
		require.Zero(t, s.ChildCount)
	}
}
