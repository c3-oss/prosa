package panel

import (
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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

func TestAPlaceIsNamedForReaders(t *testing.T) {
	p := newAtlasPanel(t, nil)
	for slug, want := range map[string]string{"no-project": "without a project", "-/tmp/a": "in /tmp/a", "root": "in /", "acme/anvil": "in acme/anvil"} {
		require.Regexp(t, `<h1>[^<]* `+want+`</h1>`, getPage(t, p, "/sessions?last=all&place="+slug), slug)
	}
	req := httptest.NewRequest(http.MethodGet, "/sessions?last=all&place=no-project", nil)
	req.AddCookie(cookieFor(t, p, "owner@example.com"))
	req.Header.Set("Accept-Language", "pt-BR")
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	require.Contains(t, rec.Body.String(), `<span class="chip-value">Sem projeto</span>`)
	require.Regexp(t, `<h1>[^<]* sem projeto</h1>`, rec.Body.String())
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
	up := lineageOf([]*fact{leaf, middle, top})
	facts := foldSubagents([]*fact{leaf, middle, top}, up)
	require.Equal(t, []int64{0, 1, 2}, []int64{facts[0].Subs.Count, facts[1].Subs.Count, facts[2].Subs.Count})
	require.Equal(t, []*fact{facts[2]}, standing(facts, up))
	tokens, cost := facts[2].whole()
	require.Equal(t, int64(123), tokens)
	require.InDelta(t, *top.Cost.USD+*middle.Cost.USD+*leaf.Cost.USD, *cost.USD, 1e-12)
	require.Zero(t, top.Subs, "other pages read the same facts")

	// A filter may leave out a session between two others.
	facts = foldSubagents([]*fact{leaf, top}, up)
	require.Equal(t, int64(1), facts[1].Subs.Count)
	tokens, _ = facts[1].whole()
	require.Equal(t, int64(103), tokens)
	require.Equal(t, []*fact{facts[1]}, standing(facts, up))

	chain, every := []*fact{top}, []*fact{top}
	for i := range 20_000 {
		every = append(every, made(fmt.Sprint(i), every[i].ID, 1))
		if i%2 == 0 {
			chain = append(chain, every[i+1])
		}
	}
	began := time.Now()
	up = lineageOf(every)
	tokens, _ = foldSubagents(every, up)[0].whole()
	require.Equal(t, int64(20_100), tokens)
	tokens, _ = foldSubagents(chain, up)[0].whole()
	require.Equal(t, int64(10_100), tokens)
	require.Less(t, time.Since(began), 2*time.Second, "a long chain is added up once")

	// Sessions that name each other as parent have no first one.
	one, two, below := made("one", "two", 1), made("two", "one", 10), made("below", "one", 100)
	up = lineageOf([]*fact{below, two, one})
	loop := foldSubagents([]*fact{below, two, one}, up)
	require.Equal(t, []*fact{two, loop[2]}, standing(loop, up))
	require.Equal(t, int64(1), loop[2].Subs.Count)
	require.Equal(t, int64(100), loop[2].Subs.Tokens)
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
