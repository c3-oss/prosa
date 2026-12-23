package panel

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
)

func TestSessionsGroupedFeedShowsParentsOnly(t *testing.T) {
	parent := pricedPanelSession("parent", "parent prompt", 1000)
	parent.ChildCount = 2
	parents := []*prosav1.Session{parent}
	for i := 1; i < 50; i++ {
		parents = append(parents, pricedPanelSession(fmt.Sprintf("other-%d", i), "another prompt", 100))
	}

	var listReqs []*prosav1.ListRequest
	var childReqs []*prosav1.ListChildrenRequest
	p := newPanelWithFakeSessions(t, fakeSessionsService{
		listResponse: &prosav1.ListResponse{
			Sessions:   parents,
			TotalCount: int64(len(parents)),
		},
		onList: func(req *prosav1.ListRequest) {
			listReqs = append(listReqs, req)
		},
		onListChildren: func(req *prosav1.ListChildrenRequest) {
			childReqs = append(childReqs, req)
		},
	})

	req := httptest.NewRequest(http.MethodGet, "/sessions", nil)
	req.AddCookie(cookieFor(t, p, "owner@example.com"))
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotEmpty(t, listReqs)
	require.True(t, listReqs[0].TopLevelOnly)
	require.True(t, listReqs[0].IncludeChildCosts, "a row shows the cost with its subagents in every order")
	require.Empty(t, childReqs)

	body := rec.Body.String()
	require.Equal(t, 50, strings.Count(body, `class="feed-row`))
	require.Equal(t, 1, strings.Count(body, `class="subs"`))
	require.Contains(t, body, "parent prompt")
	require.Contains(t, body, `class="subs" title="2 subagents"`)
}

func TestSessionsUngroupedFeedShowsFlatRows(t *testing.T) {
	parent := pricedPanelSession("parent", "parent prompt", 1000)
	child := pricedPanelSession("child", "child prompt", 2000)

	var childCalls int
	p := newPanelWithFakeSessions(t, fakeSessionsService{
		listResponse: &prosav1.ListResponse{
			Sessions:   []*prosav1.Session{parent, child},
			TotalCount: 2,
		},
		children: map[string][]*prosav1.Session{
			"parent": {child},
		},
		onListChildren: func(*prosav1.ListChildrenRequest) {
			childCalls++
		},
	})

	req := httptest.NewRequest(http.MethodGet, "/sessions?group_subagents=off", nil)
	req.AddCookie(cookieFor(t, p, "owner@example.com"))
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, 0, childCalls)

	body := rec.Body.String()
	// Ungrouped (?group_subagents=off): parent and child are independent
	// feed rows; no children are fetched for a rollup.
	require.Contains(t, body, "parent prompt")
	require.Contains(t, body, "child prompt")
}

func TestSessionsGroupedCostFeedUsesListOnly(t *testing.T) {
	var childCalls int
	var requests []*prosav1.ListRequest
	parent := pricedPanelSession("parent", "parent prompt", 1000)
	parent.ChildCount = 1
	usd := 2.0
	parent.GroupedCost = &prosav1.CostSummary{Usd: &usd}
	p := newPanelWithFakeSessions(t, fakeSessionsService{
		listResponse:   &prosav1.ListResponse{Sessions: []*prosav1.Session{parent}, TotalCount: 1},
		onList:         func(req *prosav1.ListRequest) { requests = append(requests, req) },
		onListChildren: func(*prosav1.ListChildrenRequest) { childCalls++ },
	})
	req := httptest.NewRequest(http.MethodGet, "/sessions?sort=cost", nil)
	req.AddCookie(cookieFor(t, p, "owner@example.com"))
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `class="subs" title="1 subagent"`)
	// One list for the feed, one for the project index beside it.
	require.Len(t, requests, 2)
	require.True(t, requests[0].IncludeChildCosts)
	require.False(t, requests[1].IncludeChildCosts)
	require.Zero(t, childCalls)
}

func TestListSessionsSortedByCostUsesGroupedCost(t *testing.T) {
	lowParent := pricedPanelSession("low-parent", "low parent", 1000)
	midParent := pricedPanelSession("mid-parent", "mid parent", 5000)
	lowParent.ChildCount = 1
	usd := 100.0
	lowParent.GroupedCost = &prosav1.CostSummary{Usd: &usd}
	unknown := unpricedPanelSession("unknown", "unpriced")
	var childCalls int
	var requests []*prosav1.ListRequest
	p := newPanelWithFakeSessions(t, fakeSessionsService{
		listResponse:   &prosav1.ListResponse{Sessions: []*prosav1.Session{unknown, midParent, lowParent}, TotalCount: 3},
		onList:         func(req *prosav1.ListRequest) { requests = append(requests, req) },
		onListChildren: func(*prosav1.ListChildrenRequest) { childCalls++ },
	})

	for _, tc := range []struct {
		dir  string
		want []string
	}{
		{"desc", []string{"low-parent", "mid-parent", "unknown"}},
		{"asc", []string{"mid-parent", "low-parent", "unknown"}},
	} {
		got, total, pages, err := p.listSessionsSortedByCost(t.Context(), &prosav1.ListRequest{TopLevelOnly: true}, 1, 10, tc.dir)
		require.NoError(t, err)
		require.Equal(t, int64(3), total)
		require.Equal(t, 1, pages)
		require.Equal(t, tc.want, panelSessionIDs(got))
	}
	require.Len(t, requests, 2)
	for _, req := range requests {
		require.True(t, req.IncludeChildCosts)
	}
	require.Zero(t, childCalls)
}

func TestListSessionsSortedByCostUngroupedUsesOwnCost(t *testing.T) {
	lowParent := pricedPanelSession("low-parent", "low parent", 1000)
	highChild := pricedPanelSession("high-child", "high child", 10000)
	midParent := pricedPanelSession("mid-parent", "mid parent", 5000)

	var childCalls int
	p := newPanelWithFakeSessions(t, fakeSessionsService{
		listResponse: &prosav1.ListResponse{
			Sessions:   []*prosav1.Session{lowParent, midParent},
			TotalCount: 2,
		},
		children: map[string][]*prosav1.Session{
			"low-parent": {highChild},
		},
		onListChildren: func(*prosav1.ListChildrenRequest) {
			childCalls++
		},
	})

	got, total, pageCount, err := p.listSessionsSortedByCost(
		context.Background(),
		&prosav1.ListRequest{},
		1,
		10,
		"desc",
	)

	require.NoError(t, err)
	require.Equal(t, int64(2), total)
	require.Equal(t, 1, pageCount)
	require.Equal(t, []string{"mid-parent", "low-parent"}, panelSessionIDs(got))
	require.Equal(t, 0, childCalls)
}

func TestSessionCostPricesSonnet5ByStartedAt(t *testing.T) {
	introCost := sessionCostSummary(sonnet5PanelSession(time.Date(2026, 8, 31, 12, 0, 0, 0, time.UTC)))
	require.NotNil(t, introCost.USD)
	require.InDelta(t, 2.0, *introCost.USD, 0.00000001)

	standardCost := sessionCostSummary(sonnet5PanelSession(time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)))
	require.NotNil(t, standardCost.USD)
	require.InDelta(t, 2.0, *standardCost.USD, 0.00000001)
}

func newPanelWithFakeSessions(t *testing.T, svc prosav1connect.SessionsServiceHandler) *Panel {
	t.Helper()
	return newPanelWithFakes(t, svc, fakeAnalyticsService{})
}

func newPanelWithFakes(t *testing.T, svc prosav1connect.SessionsServiceHandler, analytics prosav1connect.AnalyticsServiceHandler) *Panel {
	t.Helper()

	mux := http.NewServeMux()
	sp, sh := prosav1connect.NewSessionsServiceHandler(svc)
	mux.Handle(sp, sh)
	dp, dh := prosav1connect.NewDevicesServiceHandler(fakeDevicesService{})
	mux.Handle(dp, dh)
	ap, ah := prosav1connect.NewAnalyticsServiceHandler(analytics)
	mux.Handle(ap, ah)
	upstream := httptest.NewServer(mux)
	t.Cleanup(upstream.Close)

	p, err := New(Config{
		ServerURL:     upstream.URL,
		AdminToken:    "secret",
		CookieKey:     "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		OwnerEmails:   []string{"owner@example.com"},
		ListenAddr:    ":0",
		PublicBaseURL: "http://panel.test",
	})
	require.NoError(t, err)
	return p
}

func pricedPanelSession(id, prompt string, inputTokens int64) *prosav1.Session {
	return &prosav1.Session{
		Id:          id,
		Agent:       "claude-code",
		DeviceId:    "dev-1",
		FirstPrompt: prompt,
		Model:       "claude-fable-5",
		Usage: &prosav1.TokenUsage{
			TotalTokens: inputTokens,
			InputTokens: inputTokens,
		},
	}
}

func unpricedPanelSession(id, prompt string) *prosav1.Session {
	return &prosav1.Session{
		Id:          id,
		Agent:       "claude-code",
		DeviceId:    "dev-1",
		FirstPrompt: prompt,
		Model:       "not-a-real-model-name",
		Usage:       &prosav1.TokenUsage{TotalTokens: 1000, InputTokens: 1000},
	}
}

func sonnet5PanelSession(started time.Time) *prosav1.Session {
	return &prosav1.Session{
		Id:        "sonnet-5",
		Agent:     "claude-code",
		Model:     "claude-sonnet-5",
		StartedAt: timestamppb.New(started),
		Usage: &prosav1.TokenUsage{
			TotalTokens: 1000000,
			InputTokens: 1000000,
		},
	}
}

func panelSessionIDs(in []*prosav1.Session) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, s.Id)
	}
	return out
}
