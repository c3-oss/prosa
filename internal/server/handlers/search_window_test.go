package handlers

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

func TestRankBeforeLimitAndOpenMatchingTurn(t *testing.T) {
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	client := newPushClient(t, pool, newTestObjectStore(t), "admin-token")
	at := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)
	since, until := timestamppb.New(at.Add(-time.Hour)), timestamppb.New(at.Add(time.Hour))
	for _, id := range []string{"a", "z"} {
		raw := []byte("raw-" + id)
		ts := timestamppb.New(at)
		req := connect.NewRequest(&prosav1.PushRequest{
			Session: &prosav1.Session{
				Id: id, Agent: "codex", StartedAt: ts, LastActivityAt: ts,
				RawHash: sha256Hex(raw), RawSize: int64(len(raw)),
			},
			Turns: []*prosav1.Turn{{Role: "user", Content: "needle", Ts: ts}},
			Raw:   raw,
		})
		if id == "z" {
			// Same timestamps force the ID tie breaker on both sides of the anchor.
			for _, body := range []string{"before", "needle needle needle", "after", "last"} {
				req.Msg.Turns = append(req.Msg.Turns, &prosav1.Turn{Role: "assistant", Content: body, Ts: ts})
			}
		}
		req.Header().Set("Authorization", "Bearer bearer-a")
		_, err := client.Push(ctx, req)
		require.NoError(t, err)
	}
	search := connect.NewRequest(&prosav1.SearchRequest{Since: since, Until: until, Query: "needle", Limit: 1})
	search.Header().Set("Authorization", "Bearer bearer-a")
	res, err := client.Search(ctx, search)
	require.NoError(t, err)
	require.Len(t, res.Msg.Hits, 1)
	hit := res.Msg.Hits[0]
	require.Equal(t, "z", hit.Session.Id)
	require.Positive(t, hit.TurnId)
	require.Contains(t, hit.Snippet, "«needle»")
	list := connect.NewRequest(&prosav1.ListRequest{Since: since, Until: until, Query: "needle", Limit: 1, IncludeMatches: true})
	list.Header().Set("Authorization", "Bearer bearer-a")
	page, err := client.List(ctx, list)
	require.NoError(t, err)
	require.Equal(t, int64(2), page.Msg.TotalCount)
	require.Len(t, page.Msg.Matches, 1)
	require.Equal(t, hit.TurnId, page.Msg.Matches["z"].GetTurnId())
	require.Equal(t, hit.Snippet, page.Msg.Matches["z"].GetSnippet())
	require.Nil(t, page.Msg.Matches["z"].Session)
	get := func(in *prosav1.GetRequest) (*prosav1.GetResponse, error) {
		req := connect.NewRequest(in)
		req.Header().Set("Authorization", "Bearer bearer-a")
		r, err := client.Get(ctx, req)
		if err != nil {
			return nil, err
		}
		return r.Msg, nil
	}
	window, err := get(&prosav1.GetRequest{Id: "z", TurnId: hit.TurnId, TurnLimit: 3})
	require.NoError(t, err)
	require.Equal(t, int64(1), window.TurnOffset)
	require.Equal(t, int64(5), window.MessageTurns)
	require.Len(t, window.Turns, 3)
	require.Equal(t, "before", window.Turns[0].Content)
	require.Equal(t, hit.TurnId, window.Turns[1].Id)
	require.Equal(t, "after", window.Turns[2].Content)
	tail, err := get(&prosav1.GetRequest{Id: "z", TurnTail: true, TurnLimit: 2})
	require.NoError(t, err)
	require.Equal(t, int64(3), tail.TurnOffset)
	require.Len(t, tail.Turns, 2)
	require.Equal(t, "after", tail.Turns[0].Content)
	require.Equal(t, "last", tail.Turns[1].Content)
	last, err := get(&prosav1.GetRequest{Id: "z", TurnId: tail.Turns[1].Id, TurnLimit: 3})
	require.NoError(t, err)
	require.Len(t, last.Turns, 2)
	require.Equal(t, tail.TurnOffset, last.TurnOffset)
	_, err = get(&prosav1.GetRequest{Id: "a", TurnId: hit.TurnId, TurnLimit: 3})
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	require.ErrorContains(t, err, "not found in session a")
	_, err = get(&prosav1.GetRequest{Id: "z", TurnId: hit.TurnId, TurnLimit: 3, TurnTail: true})
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}
