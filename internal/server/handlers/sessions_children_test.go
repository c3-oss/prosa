package handlers

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/pkg/session"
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
		req.Msg.Session.Usage = &prosav1.TokenUsage{TotalTokens: 1000, InputTokens: 1000}
		req.Msg.Session.Model = "claude-fable-5"
		if id == "later" {
			req.Msg.Session.Model = "unpriced"
		}
		if id == "child" {
			req.Msg.Session.Model = "unpriced"
			req.Msg.Session.ProjectionVersion = session.RequestProjectionVersion
			req.Msg.Session.RequestCoverage = session.RequestCoverageComplete
			req.Msg.Requests = []*prosav1.RequestUsage{{Id: "one", Model: "claude-fable-5", Usage: req.Msg.Session.Usage}}
		}
		req.Header().Set("Authorization", "Bearer bearer")
		_, err := client.Push(ctx, req)
		require.NoError(t, err)
	}
	push("parent", "", 0)
	push("solo", "", -time.Minute)
	push("second", "", 0)
	push("other-child", "second", time.Minute)
	push("child", "parent", time.Minute)
	push("later", "parent", 2*time.Hour)
	push("grandchild", "child", 2*time.Minute)

	list := func(grouped, costs bool, offset, limit int32) *prosav1.ListResponse {
		t.Helper()
		req := connect.NewRequest(&prosav1.ListRequest{
			Since: timestamppb.New(start.Add(-time.Hour)), Until: timestamppb.New(start.Add(time.Hour)),
			TopLevelOnly: grouped, IncludeChildCosts: costs, Offset: offset, Limit: limit,
		})
		req.Header().Set("Authorization", "Bearer bearer")
		resp, err := client.List(ctx, req)
		require.NoError(t, err)
		return resp.Msg
	}

	first := list(true, false, 0, 1)
	require.Equal(t, int64(3), first.TotalCount)
	require.Len(t, first.Sessions, 1)
	require.Equal(t, "parent", first.Sessions[0].Id)
	require.Equal(t, int64(2), first.Sessions[0].ChildCount)
	require.Nil(t, first.Sessions[0].GroupedCost)
	priced := list(true, true, 0, 3)
	require.Len(t, priced.Sessions, 3)
	parent := priced.Sessions[0]
	require.Equal(t, int64(1000), parent.Cost.PricedTokens)
	require.Equal(t, int64(2000), parent.GroupedCost.PricedTokens)
	require.Equal(t, int64(1000), parent.GroupedCost.UnpricedTokens)
	require.Equal(t, session.CostPartial, parent.GroupedCost.Status)
	require.InDelta(t, 2*parent.Cost.GetUsd(), parent.GroupedCost.GetUsd(), 1e-10)
	require.Equal(t, int64(2000), priced.Sessions[1].GroupedCost.PricedTokens)
	require.Zero(t, priced.Sessions[1].GroupedCost.UnpricedTokens)
	require.Nil(t, priced.Sessions[2].GroupedCost)
	second := list(true, false, 1, 1)
	require.Len(t, second.Sessions, 1)
	require.Equal(t, "second", second.Sessions[0].Id)
	require.Equal(t, int64(1), second.Sessions[0].ChildCount)
	require.Zero(t, priced.Sessions[2].ChildCount)
	require.Empty(t, list(true, false, 3, 1).Sessions)
	flat := list(false, true, 0, 10)
	require.Len(t, flat.Sessions, 6)
	for _, s := range flat.Sessions {
		require.Zero(t, s.ChildCount)
		require.Nil(t, s.GroupedCost)
	}
}
