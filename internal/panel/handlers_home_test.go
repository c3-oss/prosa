package panel

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

func TestHomeListsDays(t *testing.T) {
	p := newAtlasPanel(t, nil)

	body := getPage(t, p, "/")
	require.Contains(t, body, `hx-get="/?year=1"`, "a cold index leaves the year for a second request")
	for _, want := range []string{
		"50% of your sessions were in rocket", "Yesterday", "prompt one", "prompt three", `place=acme%2Frocket`,
		`href="/projects/acme/rocket?last=30d"`, `href="/?date=`,
		`<symbol id="mark-codex"`, `<use href="#mark-codex"/></svg><span>Codex</span></span>`,
	} {
		require.Contains(t, body, want)
	}

	body = getPage(t, p, "/?year=1&by=tokens")
	require.Contains(t, body, "of your tokens were in rocket")
	require.Contains(t, body, ": 366 tokens", "the strip follows the measure")
	require.NotContains(t, body, "year=1", "the marker stays out of links")

	yesterday := localDate(yesterdayNoon())
	body = getPage(t, p, "/?day="+yesterday)
	require.Contains(t, body, "Up to ")
	require.Contains(t, body, "prompt one")
	require.Contains(t, getPage(t, p, "/?day=2001-01-01"), "No sessions here")
}

func TestHomeFilters(t *testing.T) {
	p := newAtlasPanel(t, nil)

	body := getPage(t, p, "/?agent=codex&project=acme%2Frocket&profile=work")
	require.Contains(t, body, "you worked on rocket")
	require.Contains(t, body, "all started by you")
	require.Contains(t, body, `name="profile" value="work" checked`)
	require.Contains(t, body, `name="project" value="acme/rocket" checked`)
	require.NotContains(t, body, `/projects/acme/anvil`)

	body = getPage(t, p, "/?profile=missing")
	require.Contains(t, body, `name="profile" value="missing" checked`)
	require.Contains(t, body, "No work recorded in this window")

	require.Contains(t, getPage(t, p, "/?device=Laptop"), "were in rocket")
	require.Contains(t, getPage(t, p, "/?device=Elsewhere"), "No work recorded in this window")
}

func TestHomeRemembersHowItShowsTheWork(t *testing.T) {
	p, fake := newPanelWithWindowPreferences(t, map[string]string{})
	onCalendar := func(page string) bool {
		return strings.Contains(getPage(t, p, page), `<section class="calendar is-`)
	}
	require.False(t, onCalendar("/"))
	require.True(t, onCalendar("/?view=calendar"))
	require.False(t, onCalendar("/"), "only the control saves the choice")
	require.Equal(t, http.StatusNoContent, keepChoice(t, p, homeViewKey, homeCalendar).Code)
	require.True(t, onCalendar("/"))
	require.False(t, onCalendar("/?last=7d"), "a window is a question for the log")
	require.False(t, onCalendar("/?day=2026-01-05"))
	require.Equal(t, homeCalendar, fake.snapshotPrefs()[homeViewKey], "neither changes the choice")

	require.Equal(t, http.StatusNoContent, keepChoice(t, p, homeViewKey, homeLog).Code)
	require.True(t, onCalendar("/?view=day&date=2026-01-05"))
	require.False(t, onCalendar("/"), "nor does one day opened from the log")
}

func TestHomeRemembersWhatIsFolded(t *testing.T) {
	p, _ := newPanelWithWindowPreferences(t, map[string]string{})
	require.NotContains(t, getPage(t, p, "/"), "is-folded")
	require.Equal(t, http.StatusNoContent, keepChoice(t, p, homeTotalsKey, partFolded).Code)
	require.Equal(t, http.StatusNoContent, keepChoice(t, p, homeYearKey, partFolded).Code)
	body := getPage(t, p, "/")
	require.Contains(t, body, `class="aside is-folded" id="last-year"`)
	require.Equal(t, 2, strings.Count(body, "is-folded"))
	require.NotContains(t, body, `hx-trigger="load"`, "a folded year waits to be opened")
}

func TestKeepTakesOnlyWhatItKnows(t *testing.T) {
	p, fake := newPanelWithWindowPreferences(t, map[string]string{})
	require.Equal(t, http.StatusBadRequest, keepChoice(t, p, homeViewKey, "elsewhere").Code)
	require.Equal(t, http.StatusBadRequest, keepChoice(t, p, "theme", "light").Code)
	req := httptest.NewRequest(http.MethodPost, "/settings/keep", strings.NewReader("name=home.view&value=log"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookieFor(t, p, "owner@example.com"))
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code, "without the token")
	require.Empty(t, fake.snapshotPrefs())
}

// keepChoice saves one choice the way its control does.
func keepChoice(t *testing.T, p *Panel, key, value string) *httptest.ResponseRecorder {
	t.Helper()
	cookie := cookieFor(t, p, "owner@example.com")
	_, token, _ := strings.Cut(getPageWith(t, p, "/settings", cookie), `name="csrf" value="`)
	token, _, _ = strings.Cut(token, `"`)
	form := url.Values{"csrf": {token}, "name": {key}, "value": {value}}
	req := httptest.NewRequest(http.MethodPost, "/settings/keep", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	return rec
}

func TestLogLinksStayOnTheLog(t *testing.T) {
	p, _ := newPanelWithWindowPreferences(t, map[string]string{homeViewKey: homeCalendar})
	_, page, ok := strings.Cut(getPage(t, p, "/?day=2026-01-05&agent=codex&by=tokens"), "<main")
	require.True(t, ok)
	links := regexp.MustCompile(`href="(/(?:\?[^"]*)?)"`).FindAllStringSubmatch(page, -1)
	require.Greater(t, len(links), 8)
	for _, link := range links {
		require.Contains(t, link[1], "view=")
	}
	require.Contains(t, page, `href="/?by=tokens&amp;day=2026-01-05&amp;view=log"`, "clearing the filters keeps the day and the measure")
}

func TestHomeSwitchKeepsTheDayAndTheFilters(t *testing.T) {
	p := newAtlasPanel(t, nil)
	date := yesterdayNoon().Format(time.DateOnly)
	require.Contains(t, getPage(t, p, "/?day="+date+"&agent=codex"), `href="/?agent=codex&amp;date=`+date+`&amp;view=calendar"`)
	require.Contains(t, getPage(t, p, "/?view=day&date="+date+"&agent=codex"), `href="/?agent=codex&amp;day=`+date+`&amp;view=log"`)
}

func TestCalendarLinksLeadHome(t *testing.T) {
	p := newAtlasPanel(t, nil)
	for from, to := range map[string]string{
		"/calendar": "/?view=calendar",
		"/calendar?view=week&date=2026-05-20&agent=codex": "/?agent=codex&date=2026-05-20&view=week",
	} {
		req := httptest.NewRequest(http.MethodGet, from, nil)
		req.AddCookie(cookieFor(t, p, "owner@example.com"))
		rec := httptest.NewRecorder()
		p.mux.ServeHTTP(rec, req)
		require.Equal(t, http.StatusFound, rec.Code)
		require.Equal(t, to, rec.Header().Get("Location"))
	}
}

func TestBuildDays(t *testing.T) {
	t.Parallel()
	noon := time.Date(2026, 5, 20, 12, 0, 0, 0, time.Local)
	var facts []*fact
	for i := range daysShown + 3 {
		facts = append(facts, testFact(strconv.Itoa(i), "github.com/a/x", noon.AddDate(0, 0, -i), time.Hour, 10))
	}
	o := dayOptions{
		l:       en,
		Measure: measureSessions, Families: newFamilies(), PlaceURL: placeURL,
		SessionURL: func(f *fact) string { return f.ID }, CalendarURL: func(date string) string { return date },
	}

	days, earlier := buildDays(facts, time.Time{}, noon, o)
	require.Len(t, days, daysShown)
	require.Equal(t, "2026-05-20", days[0].Date)
	require.Equal(t, "2026-05-13", earlier)

	days, earlier = buildDays(facts, noon.AddDate(0, 0, -2), noon, o)
	require.Len(t, days, 3, "the window ends the list")
	require.Equal(t, "2026-05-17", earlier, "and the next day stays reachable")

	days, _ = buildDays(facts, time.Time{}, noon.AddDate(0, 0, -4), o)
	require.Equal(t, "2026-05-16", days[0].Date)

	six := time.Date(2026, 5, 20, 6, 0, 0, 0, time.Local)
	facts = []*fact{testFact("late", "github.com/a/x", six.Add(4*time.Hour), time.Hour, 10), testFact("early", "github.com/a/x", six.Add(-3*time.Hour), time.Hour, 10)}
	days, earlier = buildDays(facts, six, six.Add(12*time.Hour), o)
	require.Len(t, days, 1)
	require.Equal(t, "1", days[0].Figures[0].Value, "a day cut by the window lists what is inside it")
	require.Empty(t, earlier)
}

func TestBuildDaysSplitsANight(t *testing.T) {
	t.Parallel()
	night := time.Date(2026, 5, 18, 23, 0, 0, 0, time.Local)
	o := dayOptions{
		l:       en,
		Measure: measureHours, Families: newFamilies(), PlaceURL: placeURL,
		SessionURL: func(f *fact) string { return f.ID }, CalendarURL: func(date string) string { return date },
	}
	facts := []*fact{testFact("night", "github.com/a/x", night, 2*time.Hour, 10)}
	days, _ := buildDays(facts, time.Time{}, night.AddDate(0, 0, 2), o)
	require.Len(t, days, 2)
	for i, date := range []string{"2026-05-19", "2026-05-18"} {
		require.Equal(t, date, days[i].Date)
		require.Equal(t, "1h", days[i].Figures[i].Value, "nothing is said of the sessions of a day without any")
		require.Equal(t, "1h", days[i].Places[0].Value, "a project has the hours of the day")
	}
	require.Equal(t, "Continued from the day before", days[0].Places[0].More)
	require.Len(t, days[1].Places[0].Works, 1)
}

func TestHomeListsWorkOlderThanAYear(t *testing.T) {
	old := atlasSessions()[0]
	at := yesterdayNoon().AddDate(-2, 0, 0)
	old.StartedAt, old.LastActivityAt = timestamppb.New(at), timestamppb.New(at)
	p := newPanelWithFakeSessions(t, fakeSessionsService{listResponse: &prosav1.ListResponse{Sessions: []*prosav1.Session{old}, TotalCount: 1}})
	body := getPage(t, p, "/?last=all&year=1")
	require.Contains(t, body, "prompt one")
	require.NotContains(t, body, "Choose a longer window")
}

func TestYearStrip(t *testing.T) {
	t.Parallel()
	now := time.Now()
	from := yearStart(en, now)
	require.Equal(t, time.Sunday, from.Weekday())
	facts := []*fact{
		testFact("a", "", now, 0, 0), testFact("b", "", now.AddDate(0, 0, -1), 0, 0),
		testFact("c", "", now.AddDate(0, 0, -1), 0, 0), testFact("d", "", now.AddDate(0, 0, -4), 0, 0),
		testFact("e", "", now.AddDate(0, 0, -5), 0, 0), testFact("f", "", now.AddDate(0, 0, -6), 0, 0),
	}
	s := buildYearStrip(en, facts, from, span{now.AddDate(0, 0, -30), now}, now, measureSessions, "", func(date string) string { return date })
	last := s.Days[len(s.Days)-1]
	require.Equal(t, localDate(now), last.Date)
	require.Equal(t, yearWeeks+1, last.Week)
	require.Equal(t, localDate(now.AddDate(0, 0, -1)), s.Peak.Date)
	require.Contains(t, s.Peak.Title, "2 sessions")
	require.Equal(t, 2, s.Streak)
	require.Equal(t, 3, s.Longest)
	require.Positive(t, s.WinFrom)
}

func TestHomeLeavesUnknownPathsAlone(t *testing.T) {
	p := newAtlasPanel(t, nil)
	req := httptest.NewRequest(http.MethodGet, "/nowhere", nil)
	req.AddCookie(cookieFor(t, p, "owner@example.com"))
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusNotFound, rec.Code)
}
