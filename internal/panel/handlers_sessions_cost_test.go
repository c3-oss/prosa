package panel

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/pricing"
	"github.com/c3-oss/prosa/pkg/session"
)

func TestSessionsGroupedFeedShowsParentsOnly(t *testing.T) {
	parent := pricedPanelSession("parent", "parent prompt", 1000)
	sessions := []*prosav1.Session{parent}
	for i := 1; i < 50; i++ {
		sessions = append(sessions, pricedPanelSession(fmt.Sprintf("other-%d", i), "another prompt", 100))
	}
	for _, id := range []string{"child-1", "child-2"} {
		child := pricedPanelSession(id, "child prompt", 100)
		child.ParentSessionId = "parent"
		sessions = append(sessions, child)
	}

	var childReqs []*prosav1.ListChildrenRequest
	p := newPanelWithFakeSessions(t, fakeSessionsService{
		listResponse: &prosav1.ListResponse{
			Sessions:   sessions,
			TotalCount: int64(len(sessions)),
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
	require.Empty(t, childReqs)

	body := rec.Body.String()
	require.Equal(t, 50, strings.Count(body, `class="feed-row`))
	require.Equal(t, 1, strings.Count(body, `class="subs"`))
	require.Contains(t, body, "parent prompt")
	require.NotContains(t, body, "child prompt")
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

func TestFeedRowsCountTheirSubagents(t *testing.T) {
	now := time.Now()
	parent, child, other := pricedPanelSession("parent", "parent prompt", 1000), pricedPanelSession("child", "child prompt", 9000), pricedPanelSession("other", "other prompt", 5000)
	child.ParentSessionId = "parent"
	for i, s := range []*prosav1.Session{parent, child, other} {
		s.ProjectRemote = "git@github.com:acme/rocket.git"
		s.StartedAt = timestamppb.New(now.Add(time.Duration(i-10) * time.Minute))
	}
	var childCalls int
	p := newPanelWithFakeSessions(t, fakeSessionsService{
		listResponse:   &prosav1.ListResponse{Sessions: []*prosav1.Session{other, child, parent}, TotalCount: 3},
		onListChildren: func(*prosav1.ListChildrenRequest) { childCalls++ },
	})
	with := spendLabel(pricing.CombineCosts(sessionCostSummary(parent), sessionCostSummary(child)))
	for _, query := range []string{"", "&sort=cost", "&sort=total_tokens", "&sort=agent", "&place=acme%2Frocket"} {
		body := getPage(t, p, "/sessions?last=7d"+query)
		require.Contains(t, body, `class="subs" title="1 subagent"`, query)
		require.Contains(t, body, `title="10,000 tokens, with its subagents"`, query)
		require.Contains(t, body, with+", with its subagents", query)
		require.NotContains(t, body, "child prompt", query)
		if query == "&sort=cost" || query == "&sort=total_tokens" {
			requireInOrder(t, body, "parent prompt", "other prompt")
		}
	}
	body := getPage(t, p, "/sessions?last=7d&group_subagents=off&sort=total_tokens")
	require.Contains(t, body, `title="1,000 tokens"`, "each session is a row of its own")
	require.NotContains(t, body, `title="10,000 tokens`)
	requireInOrder(t, body, "child prompt", "other prompt")
	require.Zero(t, childCalls)
}

func TestSortFacts(t *testing.T) {
	at := calTime("2026-05-20", "09:00")
	usd := func(v float64) session.CostSummary { return session.CostSummary{USD: &v} }
	row := func(id, agent, device, project string, minute int, tokens int64, cost session.CostSummary) *fact {
		f := testFact(id, project, at.Add(time.Duration(minute)*time.Minute), time.Minute, tokens)
		f.Agent, f.DeviceID, f.Cost = agent, device, cost
		if tokens == 0 {
			f.S.Usage = nil
		}
		return f
	}
	rows := []*fact{
		row("b", "codex", "2", "github.com/zeta/anvil", 1, 10, usd(3)),
		row("a", "codex", "2", "github.com/zeta/anvil", 1, 10, usd(3)),
		row("new", "codex", "1", "github.com/acme/rocket", 5, 0, session.CostSummary{}),
		row("old", "claude-code", "1", "", 0, 99, usd(1)),
	}
	rows[3].Subs = subagentSum{IDs: []string{"sub"}, Tokens: 1, Cost: usd(9)}
	devices := deviceNames{"1": "Workstation", "2": "Laptop"}
	for _, tc := range []struct {
		by, dir string
		grouped bool
		want    string
	}{
		{"started_at", "desc", true, "new a b old"},
		{"started_at", "asc", true, "old a b new"},
		{"total_tokens", "desc", true, "old a b new"},
		{"total_tokens", "asc", true, "a b old new"},
		{"cost", "desc", true, "old a b new"},
		{"cost", "desc", false, "a b old new"},
		{"cost", "asc", false, "old a b new"},
		{"agent", "asc", true, "old new a b"},
		{"agent", "desc", true, "new a b old"},
		{"device", "asc", true, "a b new old"},
		{"project", "asc", true, "a b new old"},
		{"project", "desc", true, "new a b old"},
	} {
		in := slices.Clone(rows)
		sortFacts(in, tc.by, tc.dir, devices, tc.grouped)
		var got []string
		for _, f := range in {
			got = append(got, f.ID)
		}
		require.Equal(t, tc.want, strings.Join(got, " "), "%s %s", tc.by, tc.dir)
	}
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

func newPanelWithFakes(t *testing.T, svc prosav1connect.SessionsServiceHandler, analytics prosav1connect.AnalyticsServiceHandler, devices ...*prosav1.Device) *Panel {
	t.Helper()

	mux := http.NewServeMux()
	sp, sh := prosav1connect.NewSessionsServiceHandler(svc)
	mux.Handle(sp, sh)
	dp, dh := prosav1connect.NewDevicesServiceHandler(fakeDevicesService{devices: devices})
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
		StartedAt: timestamppb.New(time.Now().Add(-time.Hour)),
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

// requireInOrder finds each row of a list once, one after the other.
func requireInOrder(t *testing.T, body string, titles ...string) {
	t.Helper()
	last := -1
	for _, title := range titles {
		row := `<span class="line-title">` + title + `</span>`
		require.Equal(t, 1, strings.Count(body, row), title)
		at := strings.Index(body, row)
		require.Greater(t, at, last, title)
		last = at
	}
}
