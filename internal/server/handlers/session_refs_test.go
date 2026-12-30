package handlers

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

func TestGitReferencesAcrossPushListSearchAndGet(t *testing.T) {
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	client := newPushClient(t, pool, newTestObjectStore(t), "admin-token")
	for _, repo := range []string{"prosa", "other"} {
		push := kindSessionPush("bearer-a", repo, "", "first")
		push.Msg.Session.Branches = []string{"feature/login", "main", "main"}
		push.Msg.Session.PullRequests = []string{"Owner/" + repo + "#42"}
		_, err := client.Push(ctx, push)
		require.NoError(t, err)
	}
	since := timestamppb.New(time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))
	until := timestamppb.New(since.AsTime().Add(24 * time.Hour))
	list := connect.NewRequest(&prosav1.ListRequest{
		Since: since, Until: until, Branch: "feature/login", PullRequest: "owner/prosa#42",
	})
	list.Header().Set("Authorization", "Bearer bearer-a")
	rows, err := client.List(ctx, list)
	require.NoError(t, err)
	require.EqualValues(t, 1, rows.Msg.TotalCount)
	require.Len(t, rows.Msg.Sessions, 1)
	require.Equal(t, "prosa", rows.Msg.Sessions[0].Id)
	require.Equal(t, []string{"feature/login", "main"}, rows.Msg.Sessions[0].Branches)
	require.Equal(t, []string{"owner/prosa#42"}, rows.Msg.Sessions[0].PullRequests)
	search := connect.NewRequest(&prosav1.SearchRequest{
		Since: since, Until: until, Branch: "feature/login", PullRequest: "owner/prosa#42", Query: "hi",
	})
	search.Header().Set("Authorization", "Bearer bearer-a")
	hits, err := client.Search(ctx, search)
	require.NoError(t, err)
	require.Len(t, hits.Msg.Hits, 1)
	require.Equal(t, rows.Msg.Sessions[0].PullRequests, hits.Msg.Hits[0].Session.PullRequests)
	list.Msg.Branch = "Feature/login"
	rows, err = client.List(ctx, list)
	require.NoError(t, err)
	require.Zero(t, rows.Msg.TotalCount)

	_, err = client.Push(ctx, kindSessionPush("bearer-a", "prosa", "", "second"))
	require.NoError(t, err)
	get := connect.NewRequest(&prosav1.GetRequest{Id: "prosa", TurnLimit: 1})
	get.Header().Set("Authorization", "Bearer bearer-a")
	replaced, err := client.Get(ctx, get)
	require.NoError(t, err)
	require.Empty(t, replaced.Msg.Session.Branches)
	require.Empty(t, replaced.Msg.Session.PullRequests)
}
