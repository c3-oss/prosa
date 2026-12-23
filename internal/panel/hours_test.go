package panel

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/panel/charts"
)

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	require.NoError(t, err)
	inZone(t, loc)
	return loc
}

// In Santiago the clock goes from 23:59 on 5 September 2026 to 01:00.
func TestADayCanStartAtOne(t *testing.T) {
	loc := zone(t, "America/Santiago")
	late := time.Date(2026, 9, 5, 23, 30, 0, 0, loc)
	sunday := time.Date(2026, 9, 6, 1, 0, 0, 0, loc)
	require.Equal(t, sunday, nextDay(late))
	require.Equal(t, sunday, localDay(sunday.Add(5*time.Hour)))
	require.Equal(t, sunday, addDays(late, 1))
	day, ok := parseDay("2026-09-06")
	require.True(t, ok)
	require.Equal(t, sunday, day)

	facts := []*fact{testFact("night", "github.com/a/x", late, 2*time.Hour, 1)}
	require.Equal(t, map[string]float64{"2026-09-05": 0.5, "2026-09-06": 1.5}, spansOf(facts, time.Time{}).split(time.DateOnly))

	var days []string
	for _, d := range newCalPeriod(calWeek, "2026-09-08", sunday.AddDate(0, 0, 10)).Days() {
		days = append(days, d.Format("02"))
	}
	require.Equal(t, []string{"02", "03", "04", "05", "06", "07", "08"}, days)
	month := newCalPeriod(calMonth, "2026-09-08", sunday.AddDate(0, 0, 10))
	require.Len(t, month.Days(), 30)
}

func TestDaysMoveForwardInEveryZone(t *testing.T) {
	for _, name := range []string{"America/Santiago", "America/Havana", "America/St_Johns", "Asia/Beirut", "Africa/Cairo", "Australia/Lord_Howe", "UTC"} {
		loc := zone(t, name)
		for at := time.Date(2010, 1, 1, 0, 0, 0, 0, loc); at.Year() < 2028; at = at.Add(37 * time.Hour) {
			require.True(t, nextDay(at).After(at), "%s %s", name, at)
			require.True(t, nextHour(at).After(at), "%s %s", name, at)
			require.False(t, localDay(at).After(at), "%s %s", name, at)
		}
	}
}

// Lord Howe Island moves its clock by half an hour, from 02:00 to 02:30.
func TestHourlyTimelineKeepsUpWithHalfAnHour(t *testing.T) {
	loc := zone(t, "Australia/Lord_Howe")
	until := time.Date(2026, 10, 4, 13, 10, 0, 0, loc)
	f := testFact("late", "", until.Add(-5*time.Minute), 4*time.Minute, 0)
	tl := newTimeline([]*fact{f}, until.Add(-12*time.Hour), until)
	require.Equal(t, "13h", tl.labels[len(tl.labels)-1])
	require.Equal(t, 1.0, tl.values([]*fact{f}, measureSessions)[len(tl.labels)-1])
	require.InDelta(t, 4.0/60, tl.values([]*fact{f}, measureHours)[len(tl.labels)-1], 1e-9)
}

func TestHoursStopAtTheEndOfTheWindow(t *testing.T) {
	now := time.Now().Truncate(time.Hour).Add(10 * time.Minute)
	f := testFact("ahead", "github.com/a/x", now.Add(-10*time.Minute), 40*time.Minute, 1)
	sel := factFilter{Since: now.Add(-12 * time.Hour), Until: now}.pick([]*fact{f})
	_, regions := sel.places(measureHours)
	trend := buildRegionTrend(sel, regions, now.Add(-12*time.Hour), now, regionOptions(measureHours))
	require.InDelta(t, 1.0/6, sum(trend.Chart.Datasets[0].Values), 1e-9)

	year := buildYearStrip([]*fact{f}, yearStart(now), now, now, measureHours, "", func(string) string { return "" })
	require.Contains(t, year.Days[len(year.Days)-1].Title, "10m")
	work := newCalWork([]*fact{f}, now)
	require.Equal(t, now, work.Blocks[0].End)
}

func regionOptions(measure string) mapOptions {
	return mapOptions{Measure: measure, Families: newFamilies(), RegionURL: func(name string) string { return name }}
}

func TestRegionTrendDividesSharedHours(t *testing.T) {
	t.Parallel()
	nine := time.Date(2026, 5, 20, 9, 0, 0, 0, time.Local)
	// Eight regions at once, one of them named as a group could be.
	var facts []*fact
	for _, owner := range []string{"Other", "a", "b", "c", "d", "e", "f", "g"} {
		facts = append(facts, testFact(owner, "git@github.com:"+owner+"/app.git", nine, time.Hour, 1))
	}
	sel := factFilter{Since: nine.Add(-time.Hour), Until: nine.Add(2 * time.Hour)}.pick(facts)
	_, regions := sel.places(measureHours)
	trend := buildRegionTrend(sel, regions, nine.Add(-time.Hour), nine.Add(2*time.Hour), regionOptions(measureHours))
	require.Len(t, trend.Chart.Datasets, trendRegions+1)
	seen := map[string]charts.Dataset{}
	for i, d := range trend.Chart.Datasets {
		require.NotContains(t, seen, d.Name)
		seen[d.Name] = d
		require.Equal(t, formatHours(sum(d.Values)), trend.Legend[i].Value, "the legend says what is drawn")
	}
	require.InDelta(t, 1.0/8, sum(seen["Other"].Values), 1e-9)
	require.InDelta(t, 2.0/8, sum(seen["2 other regions"].Values), 1e-9)
}

func TestProjectPartsAddUpToTheDay(t *testing.T) {
	nine := calTime("2026-05-20", "09:00")
	facts := []*fact{
		testFact("b", "github.com/acme/b", nine.Add(time.Hour), time.Hour, 1),
		testFact("a", "github.com/acme/a", nine, 2*time.Hour, 1),
	}
	o := dayOptions{
		Measure: measureHours, Families: newFamilies(), PlaceURL: placeURL,
		SessionURL: func(f *fact) string { return f.ID }, CalendarURL: func(date string) string { return date },
	}
	days, _ := buildDays(facts, nine, nine.Add(8*time.Hour), o)
	require.Equal(t, []dayBar{{days[0].Bars[0].Land, "a: 1h 30m of 2h", 75}, {days[0].Bars[1].Land, "b: 30m of 2h", 25}}, days[0].Bars)
	require.Equal(t, "2h", days[0].Places[0].Value, "the project itself ran for two hours")

	d := &calDrawing{period: newCalPeriod(calDay, "2026-05-20", nine.AddDate(0, 0, 3)), work: newCalWork(facts, time.Time{}), fam: newFamilies()}
	shares := d.shares(d.work.segments(d.period.Start, d.period.End))
	require.Equal(t, []string{"1h 30m", "30m"}, []string{shares[0].Value, shares[1].Value})
	require.InDelta(t, d.work.hoursIn(d.period.Start, d.period.End), shares[0].Grow+shares[1].Grow, 1e-3)
}

func TestCalendarListsCountFoldedSubagents(t *testing.T) {
	const rocket = "git@github.com:acme/rocket.git"
	nine := calTime("2026-05-20", "09:00")
	child := testFact("child", rocket, nine.Add(10*time.Minute), 10*time.Minute, 7)
	child.Parent = "parent"
	facts := []*fact{testFact("next", rocket, nine.Add(30*time.Minute), 10*time.Minute, 3), child, testFact("parent", rocket, nine, 30*time.Minute, 100)}
	d := &calDrawing{period: newCalPeriod(calDay, "2026-05-20", nine.AddDate(0, 0, 3)), work: newCalWork(facts, time.Time{}), fam: newFamilies()}
	rows := d.rows(d.work.Items, false)
	require.Equal(t, "parent", rows[0].ID)
	require.Equal(t, "107", rows[0].TokensFull)
	require.Equal(t, int64(1), rows[0].Subagents)
}

// runningPanel has one session, which started before the last 12 hours and
// ended inside them, and more when given.
func runningPanel(t *testing.T, more ...*prosav1.Session) *Panel {
	t.Helper()
	at := time.Now().Add(-12*time.Hour - 30*time.Minute)
	s := &prosav1.Session{
		Id: "earlier", Agent: "codex", Profile: "work", DeviceId: "dev-1", ProjectRemote: "git@github.com:acme/rocket.git", FirstPrompt: "earlier one",
		StartedAt: timestamppb.New(at), LastActivityAt: timestamppb.New(at.Add(time.Hour)), Usage: &prosav1.TokenUsage{TotalTokens: 5},
	}
	sessions := append(more, s)
	return newPanelWithFakeSessions(t, fakeSessionsService{listPage: func(req *prosav1.ListRequest) *prosav1.ListResponse {
		out := &prosav1.ListResponse{}
		for _, s := range sessions {
			if !s.StartedAt.AsTime().Before(req.Since.AsTime()) {
				out.Sessions = append(out.Sessions, s)
			}
		}
		out.TotalCount = int64(len(out.Sessions))
		return out
	}})
}

func TestPagesShowHoursWhenNothingStarted(t *testing.T) {
	t.Parallel()
	for _, page := range []string{"/projects/acme/rocket?last=12h", "/devices?last=12h", "/profiles?last=12h&agent=codex&profile=work"} {
		body := getPage(t, runningPanel(t), page)
		require.Contains(t, body, "The hours are from earlier ones that were still running.", page)
		require.Contains(t, body, "30m", page)
	}
}

func TestDayLogKeepsTheRealStartWhileTheYearLoads(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(-2 * time.Hour)
	p := runningPanel(t, &prosav1.Session{
		Id: "new", Agent: "codex", ProjectRemote: "git@github.com:acme/rocket.git", FirstPrompt: "new one",
		StartedAt: timestamppb.New(at), LastActivityAt: timestamppb.New(at.Add(time.Minute)), Usage: &prosav1.TokenUsage{TotalTokens: 7},
	})
	cold := getPage(t, p, "/?last=12h")
	require.Contains(t, cold, "Loading the year")
	for i, body := range []string{cold, getPage(t, p, "/?last=12h&year=1")} {
		require.Contains(t, body, "new one", i)
		require.NotContains(t, body, "earlier one", fmt.Sprint(i, ": it started before the window"))
	}
}
