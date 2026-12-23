package panel

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

func TestPlaceOf(t *testing.T) {
	t.Parallel()
	home := "/Users/someone"
	for _, tc := range []struct{ raw, region, name, slug, site string }{
		{"git@github.com:acme/rocket.git", "acme", "rocket", "acme/rocket", "acme/rocket"},
		{"github.com/acme/rocket", "acme", "rocket", "acme/rocket", "acme/rocket"},
		{"https://gitlab.com/acme/rocket.git", "acme", "rocket", "gitlab.com/acme/rocket", "gitlab.com/acme/rocket"},
		{home + "/Projects/alpha/web/src", "~/Projects", "alpha", "~/Projects/alpha", "~/Projects/alpha/web/src"},
		{home + "/Projects", "~/Projects", "Projects", "~/Projects", "~/Projects"},
		{home, "~", "~", "~", "~"},
		{home + "/Documents/notes", "~", "Documents", "~/Documents", "~/Documents/notes"},
		{"/private/tmp/run-1/deep", "/tmp", "run-1", "-/tmp/run-1", "-/tmp/run-1/deep"},
		{"/tmp", "/tmp", "tmp", "-/tmp", "-/tmp"},
		{"/private/var/folders/ab/T/x", "/tmp", "var/folders", "-/var/folders", "-/var/folders/ab/T/x"},
		{"/Volumes/disk/work/a", regionOther, "Volumes/disk", "-/Volumes/disk", "-/Volumes/disk/work/a"},
		{"/acme/rocket", regionOther, "acme/rocket", "-/acme/rocket", "-/acme/rocket"},
		{"/~", "~", "~", "~", "~"},
		{"/private/~", "~", "~", "~", "~"},
		{"git@gitlab.com:org/team/api.git", "org/team", "api", "gitlab.com/org/team/api", "gitlab.com/org/team/api"},
		{"gitlab.com/org/other/api", "org/other", "api", "gitlab.com/org/other/api", "gitlab.com/org/other/api"},
		{"ssh://git@github.com/acme/one.git", "acme", "one", "acme/one", "acme/one"},
		{"ssh://git@git.example.com:2222/acme/two.git", "acme", "two", "git.example.com/acme/two", "git.example.com/acme/two"},
		{"/", regionOther, "/", "root", "root"},
		{"", regionUnscoped, regionUnscoped, "no-project", "no-project"},
		{"(unscoped)", regionUnscoped, regionUnscoped, "no-project", "no-project"},
	} {
		p := placeOf(tc.raw)
		require.Equal(t, []string{tc.region, tc.name, tc.slug, tc.site}, []string{p.Region, p.Name, p.Slug, p.Site}, tc.raw)
		require.True(t, p.Holds(p.Slug), tc.raw)
	}
	deep := placeOf(home + "/Projects/alpha/web/src")
	require.True(t, deep.Holds("~/Projects/alpha/web"))
	require.False(t, deep.Holds("~/Projects/alp"))
	require.True(t, deep.Holds("~"))
	require.False(t, placeOf("git@github.com:acme/rocket.git").Holds("acme"))
	require.True(t, placeOf("/tmp/a/b").Holds("-/tmp"))
	require.Equal(t, "/tmp/a", slugLabel("-/tmp/a"))
	require.Equal(t, "/projects/~/Projects/a%20b", placeURL("~/Projects/a b"))
}

func TestFamiliesKeepTheirColors(t *testing.T) {
	t.Parallel()
	f := newFamilies()
	require.True(t, f.add([]string{"a", "b", "c"}))
	before := f.land(place{Region: "b", Slug: "b/x"})

	require.True(t, f.add([]string{"new", "b", "a"}))
	require.False(t, f.add([]string{"c", "new"}))
	require.Equal(t, before, f.land(place{Region: "b", Slug: "b/x"}))
	require.Equal(t, 4, f.regions["new"])
	require.True(t, strings.HasPrefix(f.land(place{Region: regionUnscoped}), "f0 "))

	many := make([]*placeSum, 20)
	for i := range many {
		many[i] = &placeSum{place: place{Region: "a", Slug: "a/" + string(rune('a'+i))}}
	}
	f.rankTones([]*regionSum{{Name: "a", Places: many}})
	for i := 1; i < toneCount; i++ {
		require.NotEqual(t, f.land(many[i-1].place), f.land(many[i].place), "neighbours share a tone")
	}

	back := parseFamilies(f.encode())
	require.Equal(t, f.regions, back.regions)
	require.Equal(t, f.tones, back.tones)
	require.Equal(t, f.order, back.order)
}

func TestParseFamiliesSkipsBadLines(t *testing.T) {
	t.Parallel()
	f := parseFamilies("ok\t2\nbad\nhigh\t99\nneg\t-1\n\tslug\t3\n\tzero\t0\n")
	require.Equal(t, map[string]int{regionUnscoped: 0, "ok": 2}, f.regions)
	require.Equal(t, map[string]int{"slug": 3}, f.tones)
}

func TestSquarifyFillsTheBox(t *testing.T) {
	t.Parallel()
	weights := []float64{60, 20, 10, 5, 3, 1, 1}
	outer := box{10, 20, 600, 400}
	boxes := squarify(weights, outer)
	require.Len(t, boxes, len(weights))
	for i, b := range boxes {
		require.InDelta(t, weights[i]/100*outer.W*outer.H, b.W*b.H, 1e-6)
		require.GreaterOrEqual(t, b.X, outer.X-1e-9)
		require.GreaterOrEqual(t, b.Y, outer.Y-1e-9)
		require.LessOrEqual(t, b.X+b.W, outer.X+outer.W+1e-6)
		require.LessOrEqual(t, b.Y+b.H, outer.Y+outer.H+1e-6)
		for _, c := range boxes[:i] {
			w := math.Min(b.X+b.W, c.X+c.W) - math.Max(b.X, c.X)
			h := math.Min(b.Y+b.H, c.Y+c.H) - math.Max(b.Y, c.Y)
			require.False(t, w > 1e-6 && h > 1e-6, "tiles overlap")
		}
	}
	require.Len(t, squarify([]float64{0, 0}, outer), 2)
}

func TestFitLabelNeverCutsAWord(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"mz", "data-annotation", "participants-api", "a_very_long_folder_name/with/parts"} {
		for _, w := range []float64{40, 90, 200, 500} {
			lines, size, ok := fitLabel(name, w, 80, labelMax)
			if !ok {
				continue
			}
			require.Equal(t, name, strings.Join(lines, ""))
			require.LessOrEqual(t, float64(len(lines))*size*labelLeading, 80.0)
			for _, line := range lines {
				require.LessOrEqual(t, textWidth(line, size), w)
			}
		}
	}
	_, _, ok := fitLabel("unbreakable", 20, 80, labelMax)
	require.False(t, ok)
}

func TestReliefSpreadsSkewedCounts(t *testing.T) {
	t.Parallel()
	r := newRelief(1079)
	require.Len(t, r, reliefSteps)
	require.Equal(t, 0, r.level(0))
	require.Equal(t, 1, r.level(1))
	require.Equal(t, reliefSteps, r.level(1079))
	require.Greater(t, r.level(40), r.level(4), "an ordinary day stays readable beside the peak")
	require.Equal(t, reliefSteps, newRelief(1).level(1))
	require.Equal(t, reliefSteps, newRelief(3).level(3))
	require.Nil(t, newRelief(0))
	require.Equal(t, 0, relief(nil).level(5))
}

func TestPromptTitle(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		raw, want string
		plain     bool
	}{
		{"", "(no prompt)", false},
		{"Arruma o `login`\n\npor favor", "Arruma o login por favor", true},
		{"<INSTRUCTIONS>\nBe nice", "Started from project instructions", false},
		{"# AGENTS.md instructions for /x", "Started from project instructions", false},
		{"<user_query> fix the build </user_query>", "fix the build", true},
		{"<task-notification> <task-id>a1</task-id>", "Background task report", false},
		{`<question_reply> [{"answer":"Sim, \"pode\" seguir","question":"Continuo?"}] </question_reply>`, `Sim, "pode" seguir`, true},
		{"[Image #1] [Image #2] Preciso disso", "Preciso disso", true},
		{"[Image #1]", "[Image #1]", true},
		{"see https://example.com/a", "see example.com/a", true},
		{"see https://www.example.com/one/two/three/four/five/last-part-of-it", "see example.com/…/last-part-of-it", true},
		{`[IMPORTANT: The user has invoked the "deploy" skill, so`, "Skill: deploy", false},
	} {
		title, plain := promptTitle(tc.raw)
		require.Equal(t, tc.want, title)
		require.Equal(t, tc.plain, plain, tc.raw)
	}
}

func testFact(id, project string, start time.Time, length time.Duration, tokens int64) *fact {
	return newFact(&prosav1.Session{
		Id: id, Agent: "codex", ProjectRemote: project, FirstPrompt: "prompt " + id,
		StartedAt: timestamppb.New(start), LastActivityAt: timestamppb.New(start.Add(length)),
		Usage: &prosav1.TokenUsage{TotalTokens: tokens},
	}, map[string]*place{})
}

func TestTallyCountsOverlappingTimeOnce(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(-48 * time.Hour).Truncate(time.Hour)
	facts := []*fact{ // newest first
		testFact("c", "github.com/a/x", at.Add(3*time.Hour), time.Hour, 5),
		testFact("b", "github.com/a/x", at.Add(30*time.Minute), time.Hour, 3),
		testFact("a", "github.com/a/x", at, time.Hour, 2),
	}
	total := sumFacts(facts)
	require.Equal(t, int64(3), total.Sessions)
	require.Equal(t, int64(10), total.Tokens)
	require.Equal(t, 150*time.Minute, total.Busy())
}

func TestTimelineFollowsTheWindow(t *testing.T) {
	t.Parallel()
	until := time.Date(2026, 5, 20, 15, 30, 0, 0, time.Local)
	f := testFact("a", "github.com/a/x", until.Add(-150*time.Minute), 2*time.Hour, 7)

	hours := newTimeline([]*fact{f}, until.Add(-12*time.Hour), until)
	require.Equal(t, "hour by hour", hours.trend().Step)
	require.Len(t, hours.labels, 13)
	require.Equal(t, 2.0, sum(hours.values([]*fact{f}, measureHours)))
	require.Equal(t, 7.0, hours.values([]*fact{f}, measureTokens)[10])

	days := newTimeline([]*fact{f}, until.AddDate(0, 0, -30), until)
	require.Equal(t, "per day", days.trend().Bucket)
	require.Equal(t, 1.0, days.values([]*fact{f}, measureSessions)[30])

	facts := []*fact{f, testFact("b", "github.com/a/x", until.AddDate(0, 0, -150), 0, 1)}
	weeks := newTimeline(facts, until.AddDate(-1, 0, 0), until)
	require.Equal(t, "per week", weeks.trend().Bucket)
	require.InDelta(t, 22, len(weeks.labels), 1, "a long window starts at the first session")
	require.Equal(t, 2.0, sum(weeks.values(facts, measureSessions)))
}

func TestSumPlacesAggregatesAcrossAgents(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(-time.Hour)
	facts := []*fact{
		testFact("1", "github.com/a/x", at, 0, 1), testFact("2", "git@github.com:a/x.git", at, 0, 1),
		testFact("3", "github.com/a/y", at, 0, 1), testFact("4", "github.com/b/z", at, 0, 1),
	}
	facts[1].Agent = "claude-code"
	places, regions := sumPlaces(facts, measureSessions)
	require.Len(t, places, 3)
	require.Equal(t, "a/x", places[0].Slug)
	require.Equal(t, int64(2), places[0].Sessions)
	require.Len(t, regions, 2)
	require.Equal(t, int64(3), regions[0].Sessions)
}

func TestNewFactIgnoresFarFutureActivity(t *testing.T) {
	t.Parallel()
	f := testFact("a", "", time.Now().Add(-time.Hour), 22*365*24*time.Hour, 0)
	require.Equal(t, f.Start, f.End)
}

func TestBuildMapPlacesEverySession(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(-time.Hour)
	facts := []*fact{testFact("big", "github.com/a/big", at, time.Minute, 10_000_000)}
	for _, name := range []string{"one", "two", "three"} {
		facts = append(facts, testFact(name, "github.com/a/"+name, at, time.Minute, 500_000))
	}
	for i := range 60 {
		name := fmt.Sprintf("small-%d", i)
		facts = append(facts, testFact(name, "github.com/a/"+name, at, time.Minute, 1000))
	}
	_, regions := sumPlaces(facts, measureTokens)
	fam := newFamilies()
	fam.add([]string{"a"})
	view := buildMap(regions, mapOptions{
		Measure: measureTokens, Families: fam, Total: regions[0].amount(measureTokens),
		PlaceURL: placeURL, RegionURL: func(string) string { return "/" },
	})
	require.Len(t, view.Regions, 1)
	tiles := view.Regions[0].Tiles
	require.Equal(t, "big", tiles[0].Name)
	require.Len(t, tiles, 5)
	require.True(t, tiles[4].Tail, "the long tail shares one tile")
	for _, tile := range tiles {
		require.Positive(t, tile.W*tile.H)
		require.NotEmpty(t, tile.Title)
	}
}

func TestFileSize(t *testing.T) {
	t.Parallel()
	for n, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1536: "1.5 KB", 65536: "64 KB", 105 << 20: "105 MB"} {
		require.Equal(t, want, fileSize(n))
	}
}

func yesterdayNoon() time.Time {
	y, m, d := time.Now().Date()
	return time.Date(y, m, d-1, 12, 0, 0, 0, time.Local)
}

func atlasSessions() []*prosav1.Session {
	at := yesterdayNoon()
	mk := func(id, remote, path, agent, profile string, tokens int64) *prosav1.Session {
		return &prosav1.Session{
			Id: id, Agent: agent, Profile: profile, DeviceId: "dev-1", ProjectRemote: remote, ProjectPath: path,
			FirstPrompt: "prompt " + id, StartedAt: timestamppb.New(at), LastActivityAt: timestamppb.New(at.Add(time.Hour)),
			Usage: &prosav1.TokenUsage{TotalTokens: tokens},
		}
	}
	child := mk("one-child", "git@github.com:acme/rocket.git", "", "codex", "default", 10)
	child.ParentSessionId = "one"
	return []*prosav1.Session{
		mk("one", "git@github.com:acme/rocket.git", "", "codex", "work", 100),
		child,
		mk("two", "git@github.com:acme/rocket.git", "", "claude-code", "default", 200),
		mk("three", "git@github.com:acme/anvil.git", "", "codex", "default", 50),
		mk("four", "", "/Users/someone/Projects/alpha/web", "codex", "default", 5),
		mk("five", "", "", "codex", "default", 1),
	}
}

func getPage(t *testing.T, p *Panel, target string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.AddCookie(cookieFor(t, p, "owner@example.com"))
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	return rec.Body.String()
}

func newAtlasPanel(t *testing.T, onList func(*prosav1.ListRequest)) *Panel {
	t.Helper()
	sessions := atlasSessions()
	return newPanelWithFakeSessions(t, fakeSessionsService{
		listResponse: &prosav1.ListResponse{Sessions: sessions, TotalCount: int64(len(sessions))}, onList: onList,
	})
}

func TestIndexAnswersWhileOlderSessionsLoad(t *testing.T) {
	t.Parallel()
	now := time.Now()
	recent, older, everything := now.AddDate(0, 0, -30), now.AddDate(0, 0, -60), now.AddDate(-5, 0, 0)
	started, recentGo, allGo := make(chan struct{}, 2), make(chan struct{}), make(chan struct{})
	x := newSessionIndex(nil)
	x.list = func(_ context.Context, req *prosav1.ListRequest) (*prosav1.ListResponse, error) {
		if req.SyncedSince != nil {
			return &prosav1.ListResponse{}, nil
		}
		started <- struct{}{}
		if req.Since.AsTime().Before(older) {
			<-allGo
		} else {
			<-recentGo
		}
		return &prosav1.ListResponse{Sessions: atlasSessions()}, nil
	}

	warm := make(chan error, 1)
	go func() {
		_, err := x.Read(context.Background(), older)
		if err == nil {
			_, err = x.Read(context.Background(), everything)
		}
		warm <- err
	}()
	<-started

	page := make(chan int, 1)
	go func() {
		held, _ := x.Read(context.Background(), recent)
		page <- len(held.facts)
	}()
	time.Sleep(50 * time.Millisecond) // the page is waiting for the first load by now
	close(recentGo)
	select {
	case n := <-page:
		require.Positive(t, n)
	case <-time.After(5 * time.Second):
		t.Fatal("a page waited for sessions older than its window")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	<-started
	_, err := x.Read(ctx, everything)
	require.ErrorIs(t, err, context.Canceled, "a closed page stops waiting")
	close(allGo)
	require.NoError(t, <-warm)
}

// One visit every ten minutes always finds changes to look for.
// The panel may start before the server does.
func TestIndexWarmsUpOnceTheServerAnswers(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		x, asked := newSessionIndex(nil), 0
		x.list = func(ctx context.Context, _ *prosav1.ListRequest) (*prosav1.ListResponse, error) {
			if asked++; asked == 1 {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			if asked <= 3 {
				return nil, errors.New("not yet")
			}
			return &prosav1.ListResponse{AsOf: timestamppb.Now()}, nil
		}
		began := time.Now()
		require.NoError(t, x.warm(t.Context(), began.AddDate(0, 0, -65)))
		require.Equal(t, indexLoadLimit+3*indexWarmRetry, time.Since(began))
		require.True(t, x.covers(indexFrom))
	})
}

// A page that opens during the first load has the list as it is after a moment,
// and the load goes on.
func TestIndexSettlesInTime(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		x := newSessionIndex(nil)
		var asked atomic.Int32
		x.list = func(ctx context.Context, _ *prosav1.ListRequest) (*prosav1.ListResponse, error) {
			asked.Add(1)
			select {
			case <-time.After(5 * time.Second):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return &prosav1.ListResponse{AsOf: timestamppb.Now()}, nil
		}
		began := time.Now()
		var pages sync.WaitGroup
		for range 3 {
			pages.Go(func() { require.Empty(t, x.settled(t.Context()).facts) })
		}
		pages.Wait()
		require.Equal(t, indexSettles, time.Since(began))
		time.Sleep(time.Minute)
		require.EqualValues(t, 2, asked.Load(), "one load, and what changed meanwhile")
		require.True(t, x.covers(indexFrom))
	})
}

func TestIndexReadsEverythingAgainInTime(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var asked []*prosav1.ListRequest
	x := newSessionIndex(nil)
	x.list = func(_ context.Context, req *prosav1.ListRequest) (*prosav1.ListResponse, error) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, req)
		return &prosav1.ListResponse{Sessions: atlasSessions()}, nil
	}
	since := time.Now().AddDate(0, -6, 0)
	_, err := x.Read(t.Context(), since)
	require.NoError(t, err)

	x.mu.Lock()
	seen := time.Now().Add(-10 * time.Minute)
	x.asOf, x.seenAt, x.fullAt = seen, time.Now().Add(-10*time.Minute), time.Now().Add(-7*time.Hour)
	x.mu.Unlock()
	_, err = x.Read(t.Context(), since)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return !x.fullDue() }, 5*time.Second, time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, asked, 5, "everything, what changed, and everything again, each load with what changed meanwhile")
	require.WithinDuration(t, seen, asked[2].SyncedSince.AsTime(), 0)
	require.Nil(t, asked[3].SyncedSince)
	require.WithinDuration(t, asked[0].Since.AsTime(), asked[3].Since.AsTime(), 0)
}

func TestHoursCountOverlapsOnce(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 5, 20, 9, 0, 0, 0, time.Local)
	// Newest first: a short session inside a long one, one apart, and one left open.
	facts := []*fact{
		testFact("apart", "", at.Add(6*time.Hour), time.Hour, 0),
		testFact("inside", "", at.Add(30*time.Minute), 10*time.Minute, 0),
		testFact("long", "", at, 3*time.Hour, 0),
		testFact("left open", "", at.Add(-time.Hour), 40*time.Hour, 0),
	}
	require.Equal(t, 4*time.Hour, sumFacts(facts).Busy())
	require.InDelta(t, 4, spansOf(facts, time.Time{}).split(time.DateOnly)["2026-05-20"], 1e-9)
}

func TestHoursStopAtTheWindow(t *testing.T) {
	t.Parallel()
	since := time.Date(2026, 5, 20, 6, 0, 0, 0, time.Local)
	facts := []*fact{
		testFact("inside", "github.com/a/x", since.Add(4*time.Hour), time.Hour, 7),
		testFact("early", "github.com/a/x", since.Add(-15*time.Minute), 45*time.Minute, 5),
		testFact("across", "github.com/b/y", since.Add(-30*time.Minute), time.Hour, 3),
		testFact("left open", "github.com/a/x", since.Add(-2*time.Hour), 30*time.Hour, 1),
	}
	win := factWindow{Since: since, Until: since.Add(12 * time.Hour), From: since.Add(-12 * time.Hour), To: since.Add(-1), Compare: true, Facts: facts, held: newSessionList(facts)}

	now, before := win.now(factFilter{}), win.before(factFilter{})
	require.Equal(t, int64(1), now.sum().Sessions, "a session belongs to the window it started in")
	require.Equal(t, int64(7), now.sum().Tokens)
	require.Equal(t, 90*time.Minute, now.sum().Busy())
	require.Equal(t, int64(3), before.sum().Sessions)
	require.Equal(t, 30*time.Minute, before.sum().Busy().Round(time.Second))

	places, _ := now.places(measureHours)
	require.Len(t, places, 2)
	places, _ = now.places(measureSessions)
	require.Len(t, places, 1, "a project where nothing started is listed by hours alone")
}

func TestSharedHoursAddUp(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 5, 20, 9, 0, 0, 0, time.Local)
	got := sharedHours(map[string]spans{
		"a": {{at, at.Add(2 * time.Hour)}},
		"b": {{at.Add(time.Hour), at.Add(3 * time.Hour)}},
		"c": nil,
	}, time.DateOnly)
	require.InDelta(t, 1.5, got["a"]["2026-05-20"], 1e-9)
	require.InDelta(t, 1.5, got["b"]["2026-05-20"], 1e-9)
}

func TestHourlyTimelineReachesTheLastHour(t *testing.T) {
	for _, zone := range []string{"Asia/Kolkata", "Asia/Kathmandu", "America/New_York"} {
		loc, err := time.LoadLocation(zone)
		require.NoError(t, err)
		inZone(t, loc)
		until := time.Date(2026, 5, 20, 18, 10, 0, 0, loc)
		f := testFact("late", "", until.Add(-5*time.Minute), 4*time.Minute, 0)
		tl := newTimeline([]*fact{f}, until.Add(-12*time.Hour), until)
		require.Equal(t, "18h", tl.labels[len(tl.labels)-1], zone)
		require.Equal(t, 1.0, tl.values([]*fact{f}, measureSessions)[len(tl.labels)-1], zone)
		require.InDelta(t, 4.0/60, tl.values([]*fact{f}, measureHours)[len(tl.labels)-1], 1e-9, zone)
	}
	ny, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	inZone(t, ny)
	until := time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC) // 01:30 for the second time
	tl := newTimeline(nil, until.Add(-4*time.Hour), until)
	require.Len(t, tl.labels, 5, "the hour that comes twice has two columns")
	require.Len(t, tl.index, 5)
}

func inZone(t *testing.T, loc *time.Location) {
	t.Helper()
	prev := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = prev })
}
