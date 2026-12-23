package panel

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/panel/render"
)

const testRocket, testAnvil = "git@github.com:acme/rocket.git", "git@github.com:acme/anvil.git"

// fakeServer lists sessions the way the server does, by when they were pushed.
type fakeServer struct {
	prosav1connect.UnimplementedSessionsServiceHandler
	mu      sync.Mutex
	pushed  map[string]time.Time
	byID    map[string]*prosav1.Session
	fail    func(*prosav1.ListRequest) error
	reading func(*prosav1.ListRequest) // called after a list is read
	old     bool                       // knows neither after_id nor synced_since
	aside   bool                       // does not say who has which subagents
}

func (s *fakeServer) push(id, parent, project string, start time.Time, tokens int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byID == nil {
		s.byID, s.pushed = map[string]*prosav1.Session{}, map[string]time.Time{}
	}
	one := pricedPanelSession(id, id+" prompt", tokens)
	one.ParentSessionId, one.ProjectRemote, one.Profile = parent, project, "work"
	one.StartedAt, one.LastActivityAt = timestamppb.New(start), timestamppb.New(start.Add(time.Minute))
	if old := s.byID[id]; old != nil && old.ParentSessionId != parent && s.byID[old.ParentSessionId] != nil {
		s.pushed[old.ParentSessionId] = time.Now()
	}
	s.byID[id], s.pushed[id] = one, time.Now()
}

func (s *fakeServer) List(_ context.Context, req *connect.Request[prosav1.ListRequest]) (*connect.Response[prosav1.ListResponse], error) {
	out, err := s.list(req.Msg)
	return connect.NewResponse(out), err
}

func (s *fakeServer) list(req *prosav1.ListRequest) (*prosav1.ListResponse, error) {
	s.mu.Lock()
	fail, reading := s.fail, s.reading
	s.mu.Unlock()
	if fail != nil {
		if err := fail(req); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	out := &prosav1.ListResponse{AsOf: timestamppb.New(time.Now().Add(-time.Minute))}
	if s.old {
		req = proto.Clone(req).(*prosav1.ListRequest)
		req.AfterId, req.SyncedSince, out.AsOf = "", nil, nil
	}
	changed := map[string]bool{}
	for id, at := range s.pushed {
		if req.SyncedSince == nil || !at.Before(req.SyncedSince.AsTime()) {
			changed[id] = true
			changed[s.byID[id].ParentSessionId] = true
		}
	}
	for id, one := range s.byID {
		at := one.StartedAt.AsTime()
		if changed[id] && !at.Before(req.Since.AsTime()) && !at.After(req.Until.AsTime()) && (req.AfterId == "" || at.Before(req.Until.AsTime()) || id > req.AfterId) && (req.Query == "" || strings.Contains(one.FirstPrompt, req.Query)) {
			copied := &prosav1.Session{
				Id: one.Id, Agent: one.Agent, DeviceId: one.DeviceId, FirstPrompt: one.FirstPrompt, Model: one.Model, Usage: one.Usage,
				Profile: one.Profile, ParentSessionId: one.ParentSessionId, ProjectRemote: one.ProjectRemote, StartedAt: one.StartedAt, LastActivityAt: one.LastActivityAt,
			}
			for _, child := range s.byID {
				if child.ParentSessionId == id {
					copied.Kinds = []string{"orchestrator"}
				}
			}
			if len(req.Kinds) > 0 && !slices.ContainsFunc(copied.Kinds, func(k string) bool { return slices.Contains(req.Kinds, k) }) {
				continue
			}
			out.Sessions = append(out.Sessions, copied)
		}
	}
	s.mu.Unlock()
	slices.SortFunc(out.Sessions, func(a, b *prosav1.Session) int {
		return cmp.Or(b.StartedAt.AsTime().Compare(a.StartedAt.AsTime()), strings.Compare(a.Id, b.Id))
	})
	out.TotalCount = int64(len(out.Sessions))
	out.Sessions = out.Sessions[min(int(req.Offset), len(out.Sessions)):]
	if req.Limit > 0 {
		out.Sessions = out.Sessions[:min(int(req.Limit), len(out.Sessions))]
	}
	if reading != nil {
		reading(req)
	}
	return out, nil
}

func (s *fakeServer) one(id string) *prosav1.Session {
	resp, _ := s.list(&prosav1.ListRequest{Since: timestamppb.New(indexFrom), Until: timestamppb.New(indexUntil)})
	for _, one := range resp.Sessions {
		if one.Id == id {
			return one
		}
	}
	return nil
}

func (s *fakeServer) Get(_ context.Context, req *connect.Request[prosav1.GetRequest]) (*connect.Response[prosav1.GetResponse], error) {
	return connect.NewResponse(&prosav1.GetResponse{Session: s.one(req.Msg.Id)}), nil
}

func (s *fakeServer) GetRaw(context.Context, *connect.Request[prosav1.GetRawRequest]) (*connect.Response[prosav1.GetRawResponse], error) {
	return connect.NewResponse(&prosav1.GetRawResponse{Eof: true}), nil
}

func (s *fakeServer) ListChildren(_ context.Context, req *connect.Request[prosav1.ListChildrenRequest]) (*connect.Response[prosav1.ListChildrenResponse], error) {
	resp, err := s.list(&prosav1.ListRequest{Since: timestamppb.New(indexFrom), Until: timestamppb.New(indexUntil)})
	if s.aside {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("later"))
	}
	out := slices.DeleteFunc(resp.Sessions, func(one *prosav1.Session) bool { return one.ParentSessionId != req.Msg.ParentId })
	return connect.NewResponse(&prosav1.ListChildrenResponse{Sessions: out}), err
}

// agePushes makes the pushes so far older.
func (s *fakeServer) agePushes(by time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, at := range s.pushed {
		s.pushed[id] = at.Add(-by)
	}
}

// age makes the last look for changes, and the pushes before it, older.
func (s *fakeServer) age(x *sessionIndex, by time.Duration) {
	s.agePushes(by)
	x.mu.Lock()
	x.asOf, x.seenAt = x.asOf.Add(-by), x.seenAt.Add(-by)
	x.mu.Unlock()
}

func ids(facts []*fact) []string {
	out := make([]string, 0, len(facts))
	for _, f := range facts {
		out = append(out, f.ID)
	}
	return out
}

func TestIndexFollowsTheServer(t *testing.T) {
	t.Parallel()
	now := time.Now()
	server := &fakeServer{}
	x := newSessionIndex(server.client(t))
	since := now.AddDate(0, 0, -30)
	read := func() []*fact {
		t.Helper()
		server.age(x, 10*time.Minute)
		held, err := x.Read(t.Context(), since)
		require.NoError(t, err)
		require.True(t, slices.IsSortedFunc(held.facts, newer))
		return held.since(since)
	}
	server.push("parent", "", testRocket, now.AddDate(0, 0, -6), 100)
	server.push("old", "", testRocket, now.AddDate(0, 0, -20), 1)
	require.Equal(t, []string{"parent", "old"}, ids(read()))

	server.push("child", "parent", testRocket, now.AddDate(0, 0, -5), 7)
	server.push("late", "", testRocket, now.AddDate(0, 0, -12), 1)
	before := read()
	require.Equal(t, []string{"child", "parent", "late", "old"}, ids(before), "whenever they started")
	require.Equal(t, []string{"orchestrator"}, before[1].Kinds, "a parent changes with its subagents")

	server.push("child", "", testRocket, now.AddDate(0, 0, -5), 9)
	server.push("old", "", testRocket, now.AddDate(0, 0, -40), 1)
	after := read()
	require.Equal(t, []string{"child", "parent", "late"}, ids(after), "one left the window")
	require.Empty(t, after[1].Kinds, "a parent without subagents orchestrates nothing")
	require.Equal(t, int64(9), after[0].Tokens)
	require.Equal(t, []string{"child", "parent", "late", "old"}, ids(before), "a page keeps what it was given")

	server.push("late", "", testRocket, time.Date(1969, 7, 20, 20, 17, 0, 0, time.UTC), 1)
	require.Equal(t, []string{"child", "parent"}, ids(read()), "a change is found whenever it dates a session")
}

func (s *fakeServer) client(t *testing.T) prosav1connect.SessionsServiceClient {
	t.Helper()
	mux := http.NewServeMux()
	path, handler := prosav1connect.NewSessionsServiceHandler(s)
	mux.Handle(path, handler)
	upstream := httptest.NewServer(mux)
	t.Cleanup(upstream.Close)
	return prosav1connect.NewSessionsServiceClient(upstream.Client(), upstream.URL)
}

func TestIndexKeepsWhatChangedDuringAFullRead(t *testing.T) {
	t.Parallel()
	now := time.Now()
	server := &fakeServer{}
	x := newSessionIndex(server.client(t))
	since := now.AddDate(0, 0, -30)
	server.push("first", "", testRocket, now.Add(-2*time.Hour), 1)
	_, err := x.Read(t.Context(), since)
	require.NoError(t, err)

	x.mu.Lock()
	x.fullAt = now.Add(-2 * indexFullRefresh)
	x.mu.Unlock()
	server.age(x, time.Minute)
	var once sync.Once
	server.mu.Lock()
	server.reading = func(req *prosav1.ListRequest) {
		if req.SyncedSince == nil { // the full read has its rows by now
			once.Do(func() {
				server.push("second", "", testRocket, now.Add(-time.Hour), 1)
				x.mu.Lock()
				x.seenAt = x.seenAt.Add(-2 * indexCurrent)
				x.mu.Unlock()
				_, _ = x.Read(context.Background(), since)
			})
		}
	}
	server.mu.Unlock()
	require.NoError(t, x.reloadAll(t.Context()))
	require.False(t, x.fullDue())
	require.Equal(t, []string{"second", "first"}, ids(x.loaded().facts))
}

// Sessions that move while a long list is read hide no other one, whether they
// were read already or not.
func TestIndexMissesNothingWhileSessionsMove(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(-time.Hour).Truncate(time.Second)
	for name, start := range map[string]func(i int) time.Time{
		"one after another": func(i int) time.Time { return at.Add(-time.Duration(i) * time.Second) },
		"at the same time":  func(int) time.Time { return at },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := &fakeServer{}
			const count = 6*sessionsListBatch + 7
			id := func(i int) string { return fmt.Sprintf("s%05d", i) }
			for i := range count {
				server.push(id(i), "", testRocket, start(i), 1)
			}
			server.agePushes(time.Hour) // so that only the read itself finds them
			var mu sync.Mutex
			lists := 0
			server.reading = func(*prosav1.ListRequest) {
				mu.Lock()
				defer mu.Unlock()
				if lists++; lists < 12 { // the first ones, the last ones, and out of the window
					server.push(id(lists), "", testRocket, at.Add(time.Minute), 2)
					server.push(id(count-lists), "", testRocket, at.Add(time.Minute), 2)
					server.push(id(count/2+lists), "", testRocket, at.AddDate(0, -1, 0), 2)
				}
			}
			x := newSessionIndex(server.client(t))
			held, err := x.Read(t.Context(), at.AddDate(0, 0, -1))
			require.NoError(t, err)
			facts := held.facts
			seen := map[string]bool{}
			for _, f := range facts {
				seen[f.ID] = true
			}
			require.Len(t, seen, len(facts))
			gone := min(lists, 11)
			require.Len(t, facts, count-gone)
			for i := range count {
				require.Equal(t, i <= count/2 || i > count/2+gone, seen[id(i)], id(i))
			}
			require.Equal(t, at.Add(time.Minute), facts[2*gone-1].Start.Local())
		})
	}
}

// A server that does not know after_id gives the same page again when all of it
// started at one moment and more sessions follow.
func TestIndexEndsWithAServerThatRepeatsAPage(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(-time.Hour).Truncate(time.Second)
	for _, tc := range []struct {
		name          string
		apart, atOnce int
		before        int
		repeats       bool
	}{
		{"one after another", 2*sessionsListBatch + 5, 0, 0, false},
		{"a page at once", 0, sessionsListBatch, 0, false},
		{"a page at once and one before", 0, sessionsListBatch, 1, true},
		{"less than a page at once and one before", 0, sessionsListBatch - 1, 1, false},
		{"more than a page at once", 0, sessionsListBatch + 1, 0, true},
		{"more than a page at once further on", 3 * sessionsListBatch, sessionsListBatch + 1, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := &fakeServer{old: true}
			var lists atomic.Int32
			server.fail = func(*prosav1.ListRequest) error {
				if lists.Add(1) > 60 {
					return errors.New("the index does not stop")
				}
				return nil
			}
			for i := range tc.apart {
				server.push(fmt.Sprintf("a%05d", i), "", testRocket, at.Add(time.Duration(i+1)*time.Millisecond), 1)
			}
			for i := range tc.atOnce {
				server.push(fmt.Sprintf("b%05d", i), "", testRocket, at, 1)
			}
			for i := range tc.before {
				server.push(fmt.Sprintf("c%05d", i), "", testRocket, at.Add(-time.Minute), 1)
			}
			held, err := newSessionIndex(server.client(t)).Read(t.Context(), at.AddDate(0, 0, -1))
			if tc.repeats {
				require.ErrorContains(t, err, "older than the panel")
				return
			}
			require.NoError(t, err)
			require.Len(t, held.facts, tc.apart+tc.atOnce+tc.before)
		})
	}
}

// A subagent that moves between two pages of changes is not shown under the
// parent it left.
func TestIndexShowsChangesFromOneMoment(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(-time.Hour)
	server := &fakeServer{}
	x := newSessionIndex(server.client(t))
	since := at.AddDate(0, 0, -1)
	server.push("from", "", testRocket, at.Add(-2*time.Hour), 1)
	server.push("to", "", testRocket, at.Add(-2*time.Hour), 1)
	server.push("child", "from", testRocket, at.Add(time.Minute), 1)
	_, err := x.Read(t.Context(), since)
	require.NoError(t, err)

	for _, id := range []string{"from", "to"} {
		server.push(id, "", testRocket, at.Add(-2*time.Hour), 2)
	}
	server.push("child", "from", testRocket, at.Add(time.Minute), 2)
	for i := range sessionsListBatch {
		server.push(fmt.Sprintf("s%05d", i), "", testRocket, at.Add(-time.Duration(i)*time.Second), 1)
	}
	server.agePushes(5 * time.Minute)
	x.mu.Lock()
	x.asOf, x.seenAt = x.asOf.Add(-10*time.Minute), x.seenAt.Add(-10*time.Minute)
	x.mu.Unlock()
	var once sync.Once
	server.mu.Lock()
	server.reading = func(*prosav1.ListRequest) {
		once.Do(func() { server.push("child", "to", testRocket, at.Add(time.Minute), 3) })
	}
	server.mu.Unlock()
	held, err := x.Read(t.Context(), since)
	require.NoError(t, err)
	require.Len(t, held.facts, sessionsListBatch+3)
	require.Equal(t, "to", held.ids["child"].Parent)
	require.Empty(t, held.ids["from"].Kinds)
	require.Equal(t, []string{"orchestrator"}, held.ids["to"].Kinds)
}

// When more than a page of sessions is pushed in a minute, no look at the
// changes fits in one page. A subagent that moves between two pages of the last
// one is then in one family or the other, whole.
func TestFamiliesFitTogetherWhilePagesDoNot(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(-time.Hour)
	server := &fakeServer{}
	x := newSessionIndex(server.client(t))
	since := at.AddDate(0, 0, -1)
	server.push("one", "", testRocket, at, 1)
	_, err := x.Read(t.Context(), since)
	require.NoError(t, err)

	const families = sessionsListBatch/2 + 1
	parent := func(i int) string { return fmt.Sprintf("p%05d", i) }
	for i := range families {
		server.push(parent(i), "", testRocket, at.Add(-2*time.Hour), 1)
		server.push(fmt.Sprintf("c%05d", i), parent(i), testRocket, at.Add(time.Minute), 1)
	}
	x.mu.Lock()
	x.seenAt = x.seenAt.Add(-time.Minute)
	x.mu.Unlock()
	var looks atomic.Int32
	server.mu.Lock()
	server.reading = func(req *prosav1.ListRequest) {
		if req.AfterId == "" && req.Limit > 1 && looks.Add(1) == indexLooks {
			server.push(fmt.Sprintf("c%05d", families-2), parent(families-1), testRocket, at.Add(time.Minute), 1) // both parents are on the next page
		}
	}
	server.mu.Unlock()
	held, err := x.Read(t.Context(), since)
	require.NoError(t, err)
	require.EqualValues(t, indexLooks, looks.Load())
	leads := map[string]bool{}
	for _, f := range held.facts {
		leads[f.Parent] = true
	}
	for _, f := range held.facts {
		require.Equal(t, leads[f.ID], slices.Contains(f.Kinds, "orchestrator"), f.ID)
	}
}

// A push of any date takes the place of the earlier version.
func TestIndexFollowsASessionToTheLastYear(t *testing.T) {
	t.Parallel()
	server := &fakeServer{}
	x := newSessionIndex(server.client(t))
	since := time.Now().AddDate(0, 0, -1)
	server.push("one", "", testRocket, time.Now().Add(-time.Hour), 1)
	_, err := x.Read(t.Context(), since)
	require.NoError(t, err)
	server.age(x, 2*time.Minute)
	server.push("one", "", testRocket, time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC), 1)
	held, err := x.Read(t.Context(), since)
	require.NoError(t, err)
	require.Empty(t, held.started())
}

// Sessions that name each other as parent are the owner's on every page.
func TestSessionsInALoopStandAlone(t *testing.T) {
	noon := calTime("2026-05-20", "12:00")
	setNow(t, noon.Add(6*time.Hour))
	server := &fakeServer{}
	p := newPanelWithFakes(t, server, fakeAnalyticsService{})
	server.push("one", "two", testRocket, noon, 100)
	server.push("two", "one", testRocket, noon.Add(time.Minute), 7)
	server.push("child", "two", testRocket, noon.Add(2*time.Minute), 9)
	body := getPage(t, p, "/sessions?last=7d")
	require.Contains(t, body, "<h1>2 sessions</h1>")
	require.Contains(t, body, `title="16 tokens, with its subagents"`)
	require.Contains(t, getPage(t, p, "/?view=day"), "2 sessions, 1 subagent")
	require.NotContains(t, getPage(t, p, "/insights/delegation?last=7d"), "outside")

	server.age(p.index, 2*time.Minute)
	server.push("another", "one", testRocket, noon.Add(3*time.Minute), 9)
	require.Contains(t, getPage(t, p, "/sessions?last=7d"), "<h1>2 sessions</h1>", "the loop is still there")

	server.age(p.index, 2*time.Minute)
	server.push("one", "", testRocket, noon, 100)
	require.Contains(t, getPage(t, p, "/sessions?last=7d"), "<h1>1 session</h1>", "the loop is gone")
}

const orchestratorBadge = `data-kind="orchestrator"`

// A search may find a session before the index does, and its answer is the newer
// one.
func TestSearchGivesTheKindsOfNow(t *testing.T) {
	noon := calTime("2026-05-20", "12:00")
	setNow(t, noon.Add(6*time.Hour))
	server := &fakeServer{}
	p := newPanelWithFakes(t, server, fakeAnalyticsService{})
	server.push("lead", "", testRocket, noon, 1)
	getPage(t, p, "/sessions?last=7d")
	server.push("child", "lead", testRocket, noon.Add(time.Minute), 1)

	for _, p := range []*Panel{p, newPanelWithFakes(t, server, fakeAnalyticsService{})} {
		found := getPage(t, p, "/sessions?last=7d&q=prompt&kind=orchestrator")
		require.Contains(t, found, "<h1>1 match for “prompt”</h1>")
		require.Contains(t, found, "lead prompt")
		require.Contains(t, found, orchestratorBadge)
		require.NotContains(t, found, "in this window", "the menus have what the list has by then")
	}
}

// A push between two pages of a search moves its matches.
func TestSearchListsEveryMatchOnce(t *testing.T) {
	noon := calTime("2026-05-20", "12:00")
	setNow(t, noon.Add(6*time.Hour))
	name := func(i int) string { return fmt.Sprintf("s%04d", i) }
	search := func(times int, between func(*fakeServer)) ([]string, string) {
		server := &fakeServer{}
		p := newPanelWithFakes(t, server, fakeAnalyticsService{})
		for i := range sessionsListBatch + 1 {
			server.push(name(i), "", testRocket, noon.Add(-time.Duration(i)*time.Second), 1)
		}
		server.reading = func(req *prosav1.ListRequest) {
			if req.Query != "" && req.Offset == 0 && times > 0 {
				times--
				between(server)
			}
		}
		found, whole, err := p.searchFacts(t.Context(), &prosav1.ListRequest{Since: timestamppb.New(noon.AddDate(0, 0, -1)), Until: timestamppb.New(noon.Add(time.Hour)), Query: "prompt"})
		require.NoError(t, err)
		page := ""
		if !whole {
			times = indexLooks
			page = getPage(t, p, "/sessions?last=7d&q=prompt&session=s0005")
		}
		return ids(found), page
	}
	var all []string
	for i := range sessionsListBatch + 1 {
		all = append(all, name(i))
	}
	last := name(sessionsListBatch)
	got, page := search(1, func(s *fakeServer) { s.push(last, "", testRocket, noon.Add(time.Minute), 1) })
	require.Equal(t, append([]string{last}, all[:sessionsListBatch]...), got, "the last one comes first")
	require.Empty(t, page)
	got, _ = search(1, func(s *fakeServer) { s.push(all[0], "", testRocket, noon.AddDate(0, 0, -2), 1) })
	require.Equal(t, all[1:], got, "the first one is no match any more")
	got, _ = search(1, func(s *fakeServer) {
		s.push(all[0], "", testRocket, noon.AddDate(0, 0, -2), 1)
		s.push("new", "", testRocket, noon.Add(-20*time.Hour), 1)
	})
	require.Equal(t, append(slices.Clone(all[1:]), "new"), got, "and there is another, so the number stays")

	got, _ = search(1, func(s *fakeServer) {
		s.push(all[0], "", testRocket, noon.AddDate(0, 0, -2), 1)
		s.push(last, "", testRocket, noon.Add(time.Minute), 1)
	})
	require.Equal(t, append([]string{last}, all[1:sessionsListBatch]...), got, "one leaves and another takes its place")

	moved := 0
	got, page = search(indexLooks, func(s *fakeServer) {
		moved++
		s.push(name(sessionsListBatch+1-moved), "", testRocket, noon.Add(time.Duration(moved)*time.Second), 1)
	})
	require.Len(t, got, sessionsListBatch)
	require.NotContains(t, got, name(sessionsListBatch+1-indexLooks))
	require.Contains(t, page, "a match may be missing")
	require.Contains(t, page, `<a href="/sessions?last=7d&amp;q=prompt">Search again</a>`)
}

// The list may be older than the family.
func TestAnOpenSubagentShowsItsParentOfNow(t *testing.T) {
	noon := calTime("2026-05-20", "12:00")
	setNow(t, noon.Add(6*time.Hour))
	server := &fakeServer{}
	p := newPanelWithFakes(t, server, fakeAnalyticsService{})
	server.push("lead", "", testRocket, noon, 1)
	server.push("one", "lead", testRocket, noon.Add(time.Minute), 1)
	server.push("two", "lead", testRocket, noon.Add(2*time.Minute), 1)
	getPage(t, p, "/sessions?last=7d")
	server.byID["lead"].LastActivityAt = timestamppb.New(noon.Add(3 * time.Hour))
	require.Contains(t, getPage(t, p, "/sessions/one"), render.HumanDuration(3*time.Hour))
}

// The head and the time axis of an open session show the same length.
func TestAnOpenSubagentIsFromOneRead(t *testing.T) {
	noon := calTime("2026-05-20", "12:00")
	setNow(t, noon.Add(6*time.Hour))
	server := &fakeServer{}
	p := newPanelWithFakes(t, server, fakeAnalyticsService{})
	server.push("lead", "", testRocket, noon, 1)
	server.push("one", "lead", testRocket, noon.Add(time.Minute), 1)
	server.push("two", "lead", testRocket, noon.Add(2*time.Minute), 1)
	before := server.one("one")
	server.byID["one"].LastActivityAt = timestamppb.New(noon.Add(3 * time.Hour))
	rel := p.relativesOf(t.Context(), before)
	require.Len(t, rel.siblings, 2)
	require.Same(t, before, rel.siblings[slices.IndexFunc(rel.siblings, func(s *prosav1.Session) bool { return s.Id == "one" })])
}

func TestOrchestratorKeepsItsKindWhenItsSubagentsDoNotLoad(t *testing.T) {
	noon := calTime("2026-05-20", "12:00")
	setNow(t, noon.Add(6*time.Hour))
	server := &fakeServer{aside: true}
	p := newPanelWithFakes(t, server, fakeAnalyticsService{})
	server.push("lead", "", testRocket, noon, 1)
	server.push("child", "lead", testRocket, noon.Add(time.Minute), 1)
	require.Contains(t, getPage(t, p, "/sessions/lead"), orchestratorBadge)
}

// The server dates a session that came without a time to the year 1.
func TestSubagentWithoutADateIsInTheFamily(t *testing.T) {
	noon := calTime("2026-05-20", "12:00")
	setNow(t, noon.Add(6*time.Hour))
	server := &fakeServer{}
	p := newPanelWithFakes(t, server, fakeAnalyticsService{})
	server.push("lead", "", testRocket, noon, 1)
	server.push("child", "lead", testRocket, time.Time{}, 1)
	require.NoError(t, p.index.warm(t.Context(), noon))
	require.Contains(t, getPage(t, p, "/sessions?last=7d"), orchestratorBadge)
	require.Contains(t, getPage(t, p, "/sessions?last=all"), "<h1>1 session</h1>")
}

// The clock of a device may be ahead. Its session comes up when that time has
// come, also without another push.
func TestSessionFromAClockAheadShowsUpInTime(t *testing.T) {
	now := time.Now()
	setNow(t, now)
	server := &fakeServer{}
	x := newSessionIndex(server.client(t))
	server.push("ahead", "", testRocket, now.Add(30*time.Minute), 1)
	server.push("one", "", testRocket, now.Add(-time.Hour), 1)
	read := func() []string {
		t.Helper()
		server.age(x, 2*time.Minute)
		held, err := x.Read(t.Context(), now.AddDate(0, 0, -1))
		require.NoError(t, err)
		return ids(held.started())
	}
	require.Equal(t, []string{"one"}, read())
	setNow(t, now.Add(31*time.Minute))
	require.Equal(t, []string{"ahead", "one"}, read())
}

func TestIndexStandsInForAFailingServer(t *testing.T) {
	t.Parallel()
	server := &fakeServer{}
	x := newSessionIndex(server.client(t))
	since := time.Now().AddDate(0, 0, -30)
	server.push("one", "", testRocket, time.Now().Add(-time.Hour), 1)
	_, err := x.Read(t.Context(), since)
	require.NoError(t, err)
	server.mu.Lock()
	server.fail = func(*prosav1.ListRequest) error { return errors.New("down") }
	server.mu.Unlock()

	server.age(x, 2*time.Minute)
	held, err := x.Read(t.Context(), since)
	require.NoError(t, err)
	require.Len(t, held.facts, 1)
	server.age(x, indexServeStale)
	_, err = x.Read(t.Context(), since)
	require.Error(t, err)
}

// Every order lists the same sessions, those synced a moment ago included.
func TestFeedOrdersListTheSameSessions(t *testing.T) {
	now := time.Now()
	server := &fakeServer{}
	p := newPanelWithFakes(t, server, fakeAnalyticsService{})
	server.push("first", "", testRocket, now.Add(-3*time.Hour), 50)
	getPage(t, p, "/sessions?last=30d")

	server.push("late", "", testRocket, now.AddDate(0, 0, -9), 100)
	server.push("helper", "late", testRocket, now.AddDate(0, 0, -9).Add(time.Minute), 7)
	for _, sort := range []string{"", "total_tokens", "cost", "agent", "project", "device"} {
		server.age(p.index, 2*indexCurrent)
		body := getPage(t, p, "/sessions?last=30d&sort="+sort)
		require.Contains(t, body, "<h1>2 sessions</h1>", sort)
		require.Contains(t, body, "late prompt", sort)
		require.Contains(t, body, `title="107 tokens, with its subagents"`, sort)
	}
}

func TestRowsCountTheSubagentsThatThePageCounts(t *testing.T) {
	noon := calTime("2026-05-20", "12:00")
	setNow(t, noon.Add(6*time.Hour))
	server := &fakeServer{}
	p := newPanelWithFakes(t, server, fakeAnalyticsService{})
	server.push("parent", "", testRocket, noon, 100)
	server.push("near", "parent", testRocket, noon.Add(time.Minute), 7)
	server.push("away", "parent", testAnvil, noon.Add(2*time.Minute), 9)

	for _, page := range []string{"/?view=day", "/sessions?last=7d", "/?last=7d", "/profiles?last=7d&agent=claude-code&profile=work"} {
		want := `title="116 tokens, with its subagents"`
		if page == "/?last=7d" { // a project's day has its own share
			want = `title="107 tokens, with its subagents in this project that day"`
		}
		require.Contains(t, getPage(t, p, page), want, page)
		if strings.HasPrefix(page, "/profiles") {
			continue
		}
		body := getPage(t, p, page+"&project=rocket")
		require.Contains(t, body, `title="107 tokens, with its subagents`, page)
		require.Contains(t, body, `class="subs" title="1 subagent"`, page)
		require.NotContains(t, body, `title="116 tokens`, page)
	}
	for _, page := range []string{"/projects/acme/rocket?last=7d", "/sessions?last=7d&place=acme%2Frocket"} {
		require.Contains(t, getPage(t, p, page), `title="107 tokens, with its subagents"`, page)
	}
	require.Contains(t, getPage(t, p, "/sessions?last=7d&kind=orchestrator"), `title="116 tokens, with its subagents"`, "a kind picks sessions, not their subagents")
}

// An older day needs more sessions than the window, and their subagents too.
func TestAnOlderDayCountsItsSubagents(t *testing.T) {
	setNow(t, calTime("2026-07-20", "18:00"))
	noon := calTime("2026-05-20", "12:00")
	server := &fakeServer{}
	p := newPanelWithFakes(t, server, fakeAnalyticsService{})
	server.push("recent", "", testRocket, calTime("2026-07-19", "12:00"), 1)
	server.push("parent", "", testRocket, noon, 100)
	server.push("child", "parent", testRocket, noon.Add(time.Minute), 7)
	getPage(t, p, "/?last=7d")
	require.Len(t, p.index.loaded().facts, 1)
	body := getPage(t, p, "/?last=7d&day=2026-05-20")
	require.Contains(t, body, `title="107 tokens, with its subagents in this project that day"`)
	require.NotContains(t, body, "child prompt")
}

// A subagent counts for the session at the top also when a filter leaves out
// the one between them.
func TestRowsCountASubagentPastTheFilter(t *testing.T) {
	noon := calTime("2026-05-20", "12:00")
	setNow(t, noon.Add(6*time.Hour))
	server := &fakeServer{}
	p := newPanelWithFakes(t, server, fakeAnalyticsService{})
	server.push("top", "", testRocket, noon, 100)
	server.push("between", "top", testAnvil, noon.Add(time.Minute), 7)
	server.push("last", "between", testRocket, noon.Add(2*time.Minute), 9)
	for _, page := range []string{
		"/?view=day&project=rocket", "/sessions?last=7d&project=rocket", "/?last=7d&project=rocket", "/projects/acme/rocket?last=7d", "/insights/delegation?last=7d&project=rocket",
	} {
		require.Contains(t, getPage(t, p, page), `title="109 tokens, with its subagents`, page)
	}
}

// The day log names each session of a project once, alone or by its parent.
func TestDayLogShowsASubagentOnce(t *testing.T) {
	noon := calTime("2026-05-20", "12:00")
	setNow(t, noon.Add(6*time.Hour))
	made := func(id, parent, project string, tokens int64) *fact {
		f := testFact(id, project, noon, time.Minute, tokens)
		f.Parent = parent
		return f
	}
	facts := []*fact{
		made("parent", "", testRocket, 100), made("child", "parent", testRocket, 7), made("away", "child", testAnvil, 9), made("nested", "away", testRocket, 2),
	}
	o := testDayOptions(measureTokens)
	o.Up = lineageOf(facts)
	days, _ := buildDays(facts, noon.Add(-time.Hour), noon.Add(time.Hour), o)
	shown := map[string][]string{}
	for _, place := range days[0].Places {
		for _, line := range place.Works {
			shown[place.Name] = append(shown[place.Name], line.ID+" "+line.TokensFull)
		}
		require.Empty(t, place.More)
	}
	require.Equal(t, map[string][]string{"rocket": {"parent 109"}, "anvil": {"away 9"}}, shown, "the rows add up to the day")
}

func TestSearchDoesWithoutTheIndex(t *testing.T) {
	server := &fakeServer{}
	p := newPanelWithFakes(t, server, fakeAnalyticsService{})
	server.push("retry", "", testRocket, time.Now().Add(-time.Hour), 1)
	server.fail = func(req *prosav1.ListRequest) error {
		if req.Query == "" {
			return connect.NewError(connect.CodeDeadlineExceeded, errors.New("too slow"))
		}
		return nil
	}
	body := getPage(t, p, "/sessions?q=retry")
	require.Contains(t, body, "retry prompt")
	require.Contains(t, body, "1 match for")
	require.Contains(t, body, "acme", "its project is listed beside it")

	req := httptest.NewRequest(http.MethodGet, "/sessions", nil)
	req.AddCookie(cookieFor(t, p, "owner@example.com"))
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadGateway, rec.Code)

	release := make(chan struct{})
	defer close(release)
	server.mu.Lock()
	server.fail = func(req *prosav1.ListRequest) error {
		if req.Query == "" {
			<-release
		}
		return nil
	}
	server.mu.Unlock()
	req = httptest.NewRequest(http.MethodGet, "/sessions?q=retry", nil)
	req.AddCookie(cookieFor(t, p, "owner@example.com"))
	rec = httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.mux.ServeHTTP(rec, req)
	}()
	select {
	case <-done:
		require.Contains(t, rec.Body.String(), "retry prompt")
	case <-time.After(5 * time.Second):
		t.Fatal("a search waited for the index")
	}
}

// A name in an address means the same devices in the menus, in the list and in
// what the server is asked.
func TestDeviceNamesBecomeIDs(t *testing.T) {
	server := &fakeServer{}
	var mu sync.Mutex
	var searched, reported [][]string
	server.fail = func(req *prosav1.ListRequest) error {
		mu.Lock()
		defer mu.Unlock()
		if req.Query != "" {
			searched = append(searched, req.DeviceNames)
		}
		return nil
	}
	analytics := fakeAnalyticsService{onReport: func(req *prosav1.GetReportRequest) {
		mu.Lock()
		defer mu.Unlock()
		reported = append(reported, req.DeviceNames)
	}}
	p := newPanelWithFakes(t, server, analytics, &prosav1.Device{Id: "aaaa1111", Hostname: "Laptop"}, &prosav1.Device{Id: "bbbb2222", FriendlyName: "aaaa1111"})
	server.push("one", "", testRocket, time.Now().Add(-time.Hour), 1)

	want := []string{"aaaa1111", "dev-1"}
	require.Contains(t, follow(t, p, "/sessions?device=Laptop"), "one prompt")
	follow(t, p, "/sessions?device=Laptop&q=prompt")
	follow(t, p, "/insights/tools?device=Laptop")
	require.Equal(t, [][]string{want}, searched)
	require.NotEmpty(t, reported)
	for _, asked := range reported {
		require.Equal(t, want, asked)
	}
	for _, page := range []string{"/?", "/projects?", "/?view=calendar&", "/sessions?", "/insights?", "/profiles?", "/projects/acme/rocket?"} {
		body := follow(t, p, page+"device=Laptop")
		require.NotContains(t, body, "device=Laptop", page)
		require.Contains(t, body, "device=aaaa1111&amp;device=dev-1", page)
		require.NotContains(t, body, "device=bbbb2222", page)
	}
}

func TestADeviceIDGoesBeforeAName(t *testing.T) {
	t.Parallel()
	names := deviceNames{"aaaa1111": "Laptop", "bbbb2222": "aaaa1111", "cccc3333": "Laptop"}
	require.Equal(t, []string{"aaaa1111", "cccc3333"}, names.ids([]string{"Laptop"}))
	require.Equal(t, []string{"aaaa1111"}, names.ids([]string{"aaaa1111"}))
	require.Equal(t, []string{"gone"}, names.ids([]string{"gone"}))
}

func TestNoProjectIsWorkToo(t *testing.T) {
	server := &fakeServer{}
	var mu sync.Mutex
	var asked [][]string
	p := newPanelWithFakes(t, server, fakeAnalyticsService{onReport: func(req *prosav1.GetReportRequest) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, req.Projects)
	}})
	server.push("loose", "", "", time.Now().Add(-time.Hour), 1)
	server.push("marked", "", "(unscoped)", time.Now().Add(-time.Hour), 1)
	home := getPage(t, p, "/?last=7d")
	require.Contains(t, home, "In the last 7 days you worked outside of any project")
	require.NotContains(t, home, "No work recorded")
	getPage(t, p, "/projects/no-project?last=7d")
	require.Equal(t, []string{"", "(unscoped)"}, slices.Sorted(slices.Values(asked[len(asked)-1])))
}
