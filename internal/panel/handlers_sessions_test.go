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
}

func TestSubagentsAddUpAtAnyDepth(t *testing.T) {
	made := func(id, parent string, tokens int64) *fact {
		s := pricedPanelSession(id, "", tokens)
		s.ParentSessionId = parent
		return newFact(s, map[string]*place{})
	}
	top, middle, leaf := made("top", "", 100), made("middle", "top", 20), made("leaf", "middle", 3)
	facts := foldSubagents([]*fact{leaf, middle, top})
	require.Equal(t, [][]string{nil, {"leaf"}, {"leaf", "middle"}}, [][]string{facts[0].Subs.IDs, facts[1].Subs.IDs, facts[2].Subs.IDs})
	require.Equal(t, []*fact{facts[2]}, standing(facts))
	tokens, cost := facts[2].whole()
	require.Equal(t, int64(123), tokens)
	require.InDelta(t, *top.Cost.USD+*middle.Cost.USD+*leaf.Cost.USD, *cost.USD, 1e-12)
	require.Empty(t, top.Subs.IDs, "other pages read the same facts")

	chain := []*fact{top}
	for i := range 40 {
		chain = append(chain, made(fmt.Sprint(i), chain[i].ID, 1))
	}
	tokens, _ = foldSubagents(chain)[0].whole()
	require.Equal(t, int64(140), tokens)

	// Sessions that name each other as parent have no first one.
	one, two, below := made("one", "two", 1), made("two", "one", 10), made("below", "one", 100)
	loop := foldSubagents([]*fact{below, two, one})
	require.Equal(t, []*fact{two}, standing(loop)[:1])
	require.Equal(t, []string{"below"}, loop[2].Subs.IDs)
}

func TestEmptyListOffersTheSubagents(t *testing.T) {
	child := atlasSessions()[1]
	p := newPanelWithFakeSessions(t, fakeSessionsService{listResponse: &prosav1.ListResponse{Sessions: []*prosav1.Session{child}, TotalCount: 1}})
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

func TestTypedSessionAddressOpensItsPage(t *testing.T) {
	p := newAtlasPanel(t, nil)
	req := httptest.NewRequest(http.MethodGet, "/sessions/one", nil)
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.AddCookie(cookieFor(t, p, "owner@example.com"))
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusFound, rec.Code)
	require.Equal(t, "/sessions?session=one", rec.Header().Get("Location"))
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
