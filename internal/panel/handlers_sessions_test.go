package panel

import (
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

func TestSessionsNarrowToAPlace(t *testing.T) {
	p := newAtlasPanel(t, nil)
	body := getPage(t, p, "/sessions?place=acme%2Frocket")
	require.Contains(t, body, "prompt one")
	require.Contains(t, body, "prompt two")
	require.NotContains(t, body, `hx-get="/sessions/three"`)
	require.NotContains(t, body, `hx-get="/sessions/one-child"`)
	require.Contains(t, body, `name="place" value="acme/rocket"`)
}

func TestProjectRowsCountTheirSubagents(t *testing.T) {
	p := newAtlasPanel(t, nil)
	body := html.UnescapeString(getPage(t, p, "/sessions?place=acme%2Frocket&agent=codex"))
	require.Contains(t, body, `class="subs" title="1 subagent"`)
	require.Contains(t, body, "1 subagent not listed.")
	require.Contains(t, body, "group_subagents=off")
	require.Regexp(t, `href="/projects/acme/rocket\?agent=codex&last=`, body)

	body = getPage(t, p, "/sessions?place=acme%2Frocket&group_subagents=off")
	require.Contains(t, body, "prompt one-child")
	require.Contains(t, body, "Only sessions you started")

	parent := pricedPanelSession("parent", "", 1_000_000)
	child := pricedPanelSession("child", "", 2_000_000)
	child.ParentSessionId = "parent"
	x := &sessionIndex{facts: []*fact{newFact(parent, map[string]*place{}), newFact(child, map[string]*place{})}}
	got := x.group([]*prosav1.Session{parent, child})
	require.Equal(t, int64(1), got[0].ChildCount)
	require.InDelta(t, *sessionCostSummary(parent).USD+*sessionCostSummary(child).USD, got[0].GroupedCost.GetUsd(), 1e-9)
	require.Same(t, child, got[1])
	require.Zero(t, parent.ChildCount, "the index keeps its own copy")
}

func TestEmptyListOffersTheSubagents(t *testing.T) {
	child := atlasSessions()[1]
	p := newPanelWithFakeSessions(t, fakeSessionsService{listPage: func(req *prosav1.ListRequest) *prosav1.ListResponse {
		if req.TopLevelOnly {
			return &prosav1.ListResponse{}
		}
		return &prosav1.ListResponse{Sessions: []*prosav1.Session{child}, TotalCount: 1}
	}})
	body := getPage(t, p, "/sessions")
	require.Contains(t, body, "You started no sessions with these filters.")
	require.Contains(t, body, "See 1 subagent")
}

func TestSearchInAProjectReadsEveryMatch(t *testing.T) {
	const matches = sessionsListBatch + 3
	last := atlasSessions()[0]
	p := newPanelWithFakeSessions(t, fakeSessionsService{listPage: func(req *prosav1.ListRequest) *prosav1.ListResponse {
		out := &prosav1.ListResponse{TotalCount: matches}
		for i := int(req.Offset); i < min(matches, int(req.Offset+req.Limit)); i++ {
			s := &prosav1.Session{Id: fmt.Sprintf("other-%d", i), Agent: "codex", StartedAt: last.StartedAt, LastActivityAt: last.LastActivityAt}
			if i == matches-1 {
				s = last
			}
			out.Sessions = append(out.Sessions, s)
		}
		return out
	}})
	require.Contains(t, getPage(t, p, "/sessions?q=prompt&place=acme%2Frocket"), "prompt one")
}

func TestProjectListsSortByWhatTheyShow(t *testing.T) {
	list := []*prosav1.Session{
		{Id: "1", DeviceId: "a", ProjectPath: "/z", ProjectMarker: "alpha"},
		{Id: "2", DeviceId: "b", ProjectPath: "/a", ProjectMarker: "beta"},
	}
	p := &Panel{}
	p.sortSessions(list, "device", "asc", map[string]string{"a": "Workstation", "b": "Laptop"})
	require.Equal(t, "2", list[0].Id)
	p.sortSessions(list, "project", "asc", nil)
	require.Equal(t, "1", list[0].Id)
}

func TestTypedSessionAddressOpensItsPage(t *testing.T) {
	p := newAtlasPanel(t, nil)
	req := httptest.NewRequest(http.MethodGet, "/sessions/one", nil)
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.AddCookie(cookieFor(t, p, "owner@example.com"))
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusFound, rec.Code)
	require.Equal(t, "/sessions?last=all&session=one", rec.Header().Get("Location"))
}

func TestTrimSharedKeepsWhatDiffers(t *testing.T) {
	t.Parallel()
	branches := []branch{
		{Title: "You are a subagent of another session. Front one, check login"},
		{Title: "You are a subagent of another session. Front two, check tokens"},
		{Title: "Rewrite the plan"},
	}
	trimShared(branches)
	require.Equal(t, "…one, check login", branches[0].Title)
	require.Equal(t, "…two, check tokens", branches[1].Title)
	require.Equal(t, "Rewrite the plan", branches[2].Title)

	same := []branch{{Title: "do the very same thing"}, {Title: "do the very same thing"}}
	trimShared(same)
	require.Equal(t, "do the very same thing", same[0].Title)
}
