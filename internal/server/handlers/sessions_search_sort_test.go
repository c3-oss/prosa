package handlers

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/c3-oss/prosa/internal/server/auth"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

// A search puts its best matches first until the caller asks for an order.
func TestListOrdersASearch(t *testing.T) {
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	insertDeviceToken(t, ctx, pool, "device-b", "bearer-b")
	_, err := pool.Exec(ctx, `UPDATE devices SET friendly_name = CASE id WHEN 'device-a' THEN 'Zed' ELSE 'Alpha' END WHERE id IN ('device-a', 'device-b')`)
	require.NoError(t, err)
	client := newPushClient(t, pool, newTestObjectStore(t), "admin-token")
	at := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)

	push := func(id, bearer, agent, project string, day int, tokens int64, mentions int) {
		raw, started := []byte("raw-"+id), timestamppb.New(at.AddDate(0, 0, day))
		req := connect.NewRequest(&prosav1.PushRequest{
			Session: &prosav1.Session{
				Id: id, Agent: agent, ProjectPath: project, StartedAt: started, LastActivityAt: started,
				RawHash: sha256Hex(raw), RawSize: int64(len(raw)), Usage: &prosav1.TokenUsage{TotalTokens: tokens},
			},
			Turns: []*prosav1.Turn{
				{Role: "user", Content: strings.Repeat("needle ", mentions) + "in some text", Ts: started},
				{Role: "assistant", Content: "a needle", Ts: started},
			},
			Raw: raw,
		})
		req.Header().Set("Authorization", "Bearer "+bearer)
		_, err := client.Push(ctx, req)
		require.NoError(t, err)
	}
	push("best", "bearer-a", "codex", "/work/m", 0, 20, 9)
	push("newest", "bearer-b", "gemini", "/work/a", 2, 10, 1)
	push("heavy", "bearer-a", "claude-code", "/work/z", 1, 900, 3)

	for name, tc := range map[string]struct {
		sort, dir string
		devices   []string
		want      []string
	}{
		"relevance": {want: []string{"best", "heavy", "newest"}},
		"time":      {sort: "started_at", want: []string{"newest", "heavy", "best"}},
		"oldest":    {sort: "started_at", dir: "asc", want: []string{"best", "heavy", "newest"}},
		"tokens":    {sort: "total_tokens", want: []string{"heavy", "best", "newest"}},
		"agent":     {sort: "agent", want: []string{"heavy", "best", "newest"}},
		"project":   {sort: "project", want: []string{"newest", "best", "heavy"}},
		"device":    {sort: "device", want: []string{"newest", "heavy", "best"}},
		"filtered":  {sort: "device", devices: []string{"Zed"}, want: []string{"heavy", "best"}},
	} {
		req := connect.NewRequest(&prosav1.ListRequest{
			Since: timestamppb.New(at.AddDate(0, 0, -1)), Until: timestamppb.New(at.AddDate(0, 0, 3)),
			Query: "needle", SortBy: tc.sort, SortDir: tc.dir, DeviceNames: tc.devices,
		})
		req.Header().Set("Authorization", "Bearer bearer-a")
		resp, err := client.List(ctx, req)
		require.NoError(t, err, name)
		var got []string
		for _, s := range resp.Msg.Sessions {
			got = append(got, s.Id)
		}
		require.Equal(t, tc.want, got, name)
		require.Equal(t, int64(len(tc.want)), resp.Msg.TotalCount, name)
	}
}

// Pages are cut by offset, so sessions that tie need one order.
func TestListPagesThroughTies(t *testing.T) {
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	client := newPushClient(t, pool, newTestObjectStore(t), "admin-token")
	at := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)
	want := []string{"s1", "s2", "s3", "s4", "s5"}
	for _, id := range []string{"s4", "s1", "s5", "s3", "s2"} {
		raw := []byte("raw-" + id)
		req := connect.NewRequest(&prosav1.PushRequest{
			Session: &prosav1.Session{
				Id: id, Agent: "codex", ProjectPath: "/work/a", StartedAt: timestamppb.New(at), LastActivityAt: timestamppb.New(at),
				RawHash: sha256Hex(raw), RawSize: int64(len(raw)), Usage: &prosav1.TokenUsage{TotalTokens: 10},
			},
			Turns: []*prosav1.Turn{{Role: "user", Content: "a needle", Ts: timestamppb.New(at)}},
			Raw:   raw,
		})
		req.Header().Set("Authorization", "Bearer bearer-a")
		_, err := client.Push(ctx, req)
		require.NoError(t, err)
	}
	for _, query := range []string{"", "needle"} {
		for _, sort := range []string{"", "started_at", "total_tokens", "agent", "project", "device"} {
			for _, dir := range []string{"asc", "desc"} {
				var got []string
				for i := range want {
					req := connect.NewRequest(&prosav1.ListRequest{
						Since: timestamppb.New(at.AddDate(0, 0, -1)), Until: timestamppb.New(at.AddDate(0, 0, 1)),
						Query: query, SortBy: sort, SortDir: dir, Limit: 1, Offset: int32(i),
					})
					req.Header().Set("Authorization", "Bearer bearer-a")
					resp, err := client.List(ctx, req)
					require.NoError(t, err)
					for _, s := range resp.Msg.Sessions {
						got = append(got, s.Id)
					}
				}
				require.Equal(t, want, got, "query %q, sort %q %s", query, sort, dir)
			}
		}
	}
}

// A longer list is read page by page.
func TestListHasAMaximum(t *testing.T) {
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	at := time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC)
	for _, insert := range []string{
		`INSERT INTO sessions(id, agent, device_id, started_at, last_activity_at, raw_uri, raw_hash, raw_size, organization_id, person_id)
			SELECT 's' || to_char(n, 'FM0000'), 'codex', 'device-a', $1, $1, '', '', 0, 'org-1', 'person-1' FROM generate_series(1, 1200) n`,
		`INSERT INTO turns(session_id, role, content, ts) SELECT id, 'user', 'a needle', $1 FROM sessions`,
	} {
		_, err := pool.Exec(ctx, insert, at)
		require.NoError(t, err)
	}
	var all []string
	for n := range 1200 {
		all = append(all, fmt.Sprintf("s%04d", n+1))
	}
	client := newPushClient(t, pool, nil, "admin-token")
	list := func(msg *prosav1.ListRequest) ([]string, int64) {
		msg.Since = timestamppb.New(at.Add(-time.Hour))
		if msg.Until == nil {
			msg.Until = timestamppb.New(at.Add(time.Hour))
		}
		req := connect.NewRequest(msg)
		req.Header().Set("Authorization", "Admin admin-token")
		req.Header().Set(auth.EmailHeader, testOwner)
		resp, err := client.List(ctx, req)
		require.NoError(t, err)
		var got []string
		for _, s := range resp.Msg.Sessions {
			got = append(got, s.Id)
			require.NotNil(t, s.Cost)
		}
		return got, resp.Msg.TotalCount
	}
	for _, query := range []string{"", "needle"} {
		for limit, want := range map[int32]int{0: 200, 1000: 1000, 1001: 1000, math.MaxInt32: 1000} {
			got, total := list(&prosav1.ListRequest{Limit: limit, Query: query})
			require.Equal(t, all[:want], got)
			require.EqualValues(t, 1200, total)
		}
		got, total := list(&prosav1.ListRequest{Limit: math.MaxInt32, Query: query, Offset: 1000})
		require.Equal(t, all[1000:], got)
		require.EqualValues(t, 1200, total)
	}
	got, total := list(&prosav1.ListRequest{Limit: math.MaxInt32, Until: timestamppb.New(at), AfterId: all[999]})
	require.Equal(t, all[1000:], got)
	require.EqualValues(t, 200, total)

	for limit, want := range map[int32]int{0: 20, 200: 200, 500: 200} {
		req := connect.NewRequest(&prosav1.SearchRequest{Query: "needle", Limit: limit, Since: timestamppb.New(at.Add(-time.Hour)), Until: timestamppb.New(at.Add(time.Hour))})
		req.Header().Set("Authorization", "Admin admin-token")
		req.Header().Set(auth.EmailHeader, testOwner)
		resp, err := client.Search(ctx, req)
		require.NoError(t, err)
		require.Len(t, resp.Msg.Hits, want)
	}
}

// A client that keeps the list asks for what changed since its last read.
func TestListSyncedSince(t *testing.T) {
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	client := newPushClient(t, pool, newTestObjectStore(t), "admin-token")
	at := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)
	push := func(id, parent, text string) {
		t.Helper()
		raw := []byte("raw-" + text)
		req := connect.NewRequest(&prosav1.PushRequest{
			Session: &prosav1.Session{
				Id: id, Agent: "codex", ParentSessionId: parent, StartedAt: timestamppb.New(at), LastActivityAt: timestamppb.New(at),
				RawHash: sha256Hex(raw), RawSize: int64(len(raw)),
			},
			Turns: []*prosav1.Turn{{Role: "user", Content: text, Ts: timestamppb.New(at)}},
			Raw:   raw,
		})
		req.Header().Set("Authorization", "Bearer bearer-a")
		_, err := client.Push(ctx, req)
		require.NoError(t, err)
	}
	settle := func() { // what was pushed so far was pushed long ago
		t.Helper()
		_, err := pool.Exec(ctx, `UPDATE sync_state SET last_synced_at = last_synced_at - interval '1 hour'`)
		require.NoError(t, err)
	}
	list := func(since *timestamppb.Timestamp) (ids []string, asOf *timestamppb.Timestamp) {
		t.Helper()
		req := connect.NewRequest(&prosav1.ListRequest{
			Since: timestamppb.New(at.AddDate(0, 0, -1)), Until: timestamppb.New(at.AddDate(0, 0, 1)), SyncedSince: since,
		})
		req.Header().Set("Authorization", "Bearer bearer-a")
		resp, err := client.List(ctx, req)
		require.NoError(t, err)
		require.Len(t, resp.Msg.Sessions, int(resp.Msg.TotalCount))
		for _, s := range resp.Msg.Sessions {
			ids = append(ids, s.Id)
		}
		return ids, resp.Msg.AsOf
	}

	push("parent", "", "one")
	push("other", "", "two")
	all, first := list(nil)
	require.Equal(t, []string{"other", "parent"}, all)
	settle()
	changed, second := list(first)
	require.Empty(t, changed)

	push("child", "parent", "three")
	changed, third := list(second)
	require.Equal(t, []string{"child", "parent"}, changed, "a parent comes with its subagent")
	settle()
	push("other", "", "two, and more")
	changed, fourth := list(third)
	require.Equal(t, []string{"other"}, changed)
	settle()
	push("child", "other", "four")
	changed, _ = list(fourth)
	require.Equal(t, []string{"child", "other", "parent"}, changed, "and the parent it left")
}

// A push is dated before it commits, so a list may be read in between.
func TestListSyncedSinceReturnsAPushThatWasStillOpen(t *testing.T) {
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	client := newPushClient(t, pool, newTestObjectStore(t), "admin-token")
	at := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)
	list := func(since *timestamppb.Timestamp) *prosav1.ListResponse {
		t.Helper()
		req := connect.NewRequest(&prosav1.ListRequest{
			Since: timestamppb.New(at.AddDate(0, 0, -1)), Until: timestamppb.New(at.AddDate(0, 0, 1)), SyncedSince: since,
		})
		req.Header().Set("Authorization", "Bearer bearer-a")
		resp, err := client.List(ctx, req)
		require.NoError(t, err)
		return resp.Msg
	}

	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	require.NoError(t, upsertSession(ctx, tx, testCaller, &prosav1.Session{
		Id: "open", Agent: "codex", DeviceId: "device-a", StartedAt: timestamppb.New(at), LastActivityAt: timestamppb.New(at),
	}, 0))
	require.NoError(t, recordSync(ctx, tx, "open", "hash", 1))
	before := list(nil)
	require.Empty(t, before.Sessions)
	require.NoError(t, tx.Commit(ctx))
	require.Len(t, list(before.AsOf).Sessions, 1)
}
