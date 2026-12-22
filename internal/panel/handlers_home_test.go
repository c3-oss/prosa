package panel

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHomeListsDays(t *testing.T) {
	p := newAtlasPanel(t, nil)

	body := getPage(t, p, "/")
	require.Contains(t, body, `hx-get="/?year=1"`, "a cold index leaves the year for a second request")
	for _, want := range []string{
		"50% of your sessions were in rocket", "Yesterday", "prompt one", "prompt three", `place=acme%2Frocket`,
		`href="/projects/acme/rocket?last=30d"`, `href="/projects?last=30d"`, `href="/calendar?date=`,
	} {
		require.Contains(t, body, want)
	}

	body = getPage(t, p, "/?year=1&by=tokens")
	require.Contains(t, body, "of your tokens were in rocket")
	require.Contains(t, body, ": 366 tokens", "the strip follows the measure")
	require.NotContains(t, body, "year=1", "the marker stays out of links")

	yesterday := localDate(time.Now().Add(-26 * time.Hour))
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

func TestBuildDays(t *testing.T) {
	t.Parallel()
	noon := time.Date(2026, 5, 20, 12, 0, 0, 0, time.Local)
	var facts []*fact
	for i := range daysShown + 3 {
		facts = append(facts, testFact(strconv.Itoa(i), "github.com/a/x", noon.AddDate(0, 0, -i), time.Hour, 10))
	}
	o := dayOptions{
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
}

func TestYearStrip(t *testing.T) {
	t.Parallel()
	now := time.Now()
	from := yearStart(now)
	require.Equal(t, time.Monday, from.Weekday())
	facts := []*fact{
		testFact("a", "", now.Add(-time.Minute), 0, 0), testFact("b", "", now.Add(-24*time.Hour), 0, 0),
		testFact("c", "", now.Add(-24*time.Hour), 0, 0), testFact("d", "", now.Add(-96*time.Hour), 0, 0),
	}
	s := buildYearStrip(facts, from, now.AddDate(0, 0, -30), measureSessions, "", func(date string) string { return date })
	last := s.Days[len(s.Days)-1]
	require.Equal(t, localDate(now), last.Date)
	require.Equal(t, yearWeeks+1, last.Column)
	require.Equal(t, localDate(now.Add(-24*time.Hour)), s.Peak.Date)
	require.Contains(t, s.Peak.Title, "2 sessions")
	require.Equal(t, 2, s.Streak)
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
