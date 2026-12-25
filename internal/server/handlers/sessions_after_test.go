package handlers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/server/auth"
)

// A session that moves while a list is read page by page hides no other one,
// also among sessions that started at the same moment.
func TestListContinuesAfterASession(t *testing.T) {
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	at := time.Date(2026, 5, 20, 12, 0, 0, 123_456_000, time.UTC)
	for i := range 7 {
		start := at
		if i > 4 {
			start = at.Add(-time.Duration(i) * time.Second)
		}
		_, err := pool.Exec(ctx, `INSERT INTO sessions(id, agent, device_id, started_at, last_activity_at, raw_uri, raw_hash, raw_size, organization_id, person_id) VALUES ($1, 'codex', 'device-a', $2, $2, '', '', 0, 'org-1', 'person-1')`, fmt.Sprintf("s%d", i), start)
		require.NoError(t, err)
	}
	mux := http.NewServeMux()
	path, handler := prosav1connect.NewSessionsServiceHandler(
		NewSessionsHandler(pool, nil), connect.WithInterceptors(auth.Interceptor(auth.New(pool, "admin-token", "http://panel.test"))),
	)
	mux.Handle(path, handler)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client := prosav1connect.NewSessionsServiceClient(server.Client(), server.URL)
	list := func(msg *prosav1.ListRequest) (*prosav1.ListResponse, error) {
		req := connect.NewRequest(msg)
		req.Header().Set("Authorization", "Admin admin-token")
		req.Header().Set(auth.EmailHeader, testOwner)
		resp, err := client.List(ctx, req)
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}

	next := &prosav1.ListRequest{Since: timestamppb.New(time.Time{}), Until: timestamppb.New(at.Add(time.Hour)), Limit: 2}
	var read []string
	var totals []int64
	for {
		page, err := list(next)
		require.NoError(t, err)
		totals = append(totals, page.TotalCount)
		for _, s := range page.Sessions {
			read = append(read, s.Id)
		}
		if len(page.Sessions) < 2 {
			break
		}
		if len(totals) == 1 {
			_, err := pool.Exec(ctx, `UPDATE sessions SET started_at = $1 WHERE id = 's0'`, at.Add(time.Minute))
			require.NoError(t, err)
		}
		last := page.Sessions[1]
		next.Until, next.AfterId = last.StartedAt, last.Id
	}
	require.Equal(t, []string{"s0", "s1", "s2", "s3", "s4", "s5", "s6"}, read)
	require.Equal(t, []int64{7, 5, 3, 1}, totals)

	for _, other := range []*prosav1.ListRequest{{SortBy: "agent"}, {SortDir: "asc"}, {Query: "x"}} {
		other.Since, other.Until, other.AfterId = next.Since, next.Until, "s1"
		_, err := list(other)
		require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	}
}
