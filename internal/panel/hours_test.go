package panel

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/panel/charts"
)

// setNow stops the clock of the panel.
func setNow(t *testing.T, now time.Time) {
	t.Helper()
	prev := nowFn
	nowFn = func() time.Time { return now }
	t.Cleanup(func() { nowFn = prev })
}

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

// Around every change of the clock, a day holds the moments from its start to
// the start of the next one. Amman repeats midnight, St. John's went back
// from 00:01, and Apia skipped a whole day.
func TestEveryMomentBelongsToOneDay(t *testing.T) {
	for _, name := range []string{
		"America/Santiago", "America/Havana", "America/St_Johns", "Asia/Amman", "Asia/Beirut", "Africa/Cairo", "Australia/Lord_Howe", "Pacific/Apia", "UTC",
	} {
		loc := zone(t, name)
		changes := []time.Time{time.Date(2026, 6, 1, 0, 0, 0, 0, loc)}
		for at := time.Date(2005, 1, 1, 0, 0, 0, 0, loc); at.Year() < 2028; {
			_, end := at.ZoneBounds()
			if end.IsZero() {
				break
			}
			changes, at = append(changes, end), end
		}
		for _, change := range changes {
			for at := change.Add(-26 * time.Hour); at.Before(change.Add(26 * time.Hour)); at = at.Add(10 * time.Minute) {
				day, next := localDay(at), nextDay(at)
				require.False(t, day.After(at), "%s %s", name, at)
				require.True(t, next.After(at), "%s %s", name, at)
				require.Equal(t, day, localDay(day), "%s %s", name, at)
				require.Equal(t, day, localDay(next.Add(-1)), "%s %s", name, at)
				require.Equal(t, next, localDay(next), "%s %s", name, at)
				require.True(t, nextHour(at).After(at), "%s %s", name, at)
			}
		}
	}
}

// On 29 October 2021 Amman went from 01:00 back to midnight.
func TestDayLogReadsARepeatedMidnight(t *testing.T) {
	loc := zone(t, "Asia/Amman")
	first := time.Date(2021, 10, 28, 23, 0, 0, 0, loc).Add(time.Hour)
	require.Equal(t, first, localDay(first.Add(5*time.Hour)))
	facts := []*fact{testFact("night", "github.com/a/x", first.Add(15*time.Minute), 30*time.Minute, 1)}
	days, _ := buildDays(facts, first.AddDate(0, 0, -3), first.Add(20*time.Hour), testDayOptions(measureHours))
	require.Len(t, days, 1)
	require.Equal(t, "2021-10-29", days[0].Date)
	require.Equal(t, "30m", days[0].Places[0].Value)
}

func testDayOptions(measure string) dayOptions {
	return dayOptions{
		l:       en,
		Measure: measure, Families: newFamilies(), PlaceURL: placeURL,
		SessionURL: func(f *fact) string { return f.ID }, CalendarURL: func(date string) string { return date },
	}
}

func TestCalendarDrawsASessionThatStartsAtMidnight(t *testing.T) {
	midnight := calTime("2026-05-20", "00:00")
	session := func(id string, at time.Time, length time.Duration) *prosav1.Session {
		return &prosav1.Session{
			Id: id, Agent: "codex", ProjectRemote: "git@github.com:acme/rocket.git", FirstPrompt: id,
			StartedAt: timestamppb.New(at), LastActivityAt: timestamppb.New(at.Add(length)),
		}
	}
	p := newPanelWithFakeSessions(t, fakeSessionsService{listResponse: &prosav1.ListResponse{
		Sessions: []*prosav1.Session{session("moment", midnight, 0), session("evening", midnight.Add(-15*time.Minute), 10*time.Minute)}, TotalCount: 2,
	}})
	for _, view := range []string{"day", "week", "month", "year"} {
		body := getPage(t, p, "/?view="+view+"&date=2026-05-20")
		require.Contains(t, body, "rocket", view)
		if view == "day" {
			require.Contains(t, body, ">moment<")
			require.NotContains(t, body, "evening", "it ended the day before")
			require.NotContains(t, body, "from Tue")
		}
		if view == "month" || view == "year" {
			require.Contains(t, body, "Wednesday, May 20: 1 session", view)
		}
	}
}

func TestCalendarStartsADayAtItsFirstHour(t *testing.T) {
	loc := zone(t, "America/Santiago")
	sunday := time.Date(2026, 9, 6, 1, 0, 0, 0, loc)
	facts := []*fact{testFact("night", "github.com/a/x", sunday.Add(-30*time.Minute), 2*time.Hour, 1)}
	d := &calDrawing{l: en, period: newCalPeriod(calDay, "2026-09-06", sunday.AddDate(0, 0, 3)), work: newCalWork(facts, nil, time.Time{}), fam: newFamilies()}
	segs := d.work.segments(d.period.Start, d.period.End)["2026-09-06"]
	require.Len(t, segs, 1)
	require.Equal(t, []float64{1, 2.5}, []float64{segs[0].From, segs[0].To})
	require.Equal(t, "1:00 AM", d.entries(sunday, segs, nil, nil)[0].Clock)
}

// Lord Howe Island moves its clock by half an hour, from 02:00 to 02:30.
func TestHourlyTimelineKeepsUpWithHalfAnHour(t *testing.T) {
	loc := zone(t, "Australia/Lord_Howe")
	until := time.Date(2026, 10, 4, 13, 10, 0, 0, loc)
	f := testFact("late", "", until.Add(-5*time.Minute), 4*time.Minute, 0)
	tl := newTimeline(en, []*fact{f}, until.Add(-12*time.Hour), until)
	require.Equal(t, "1 PM", tl.labels[len(tl.labels)-1])
	require.Equal(t, 1.0, tl.values([]*fact{f}, measureSessions)[len(tl.labels)-1])
	require.InDelta(t, 4.0/60, tl.values([]*fact{f}, measureHours)[len(tl.labels)-1], 1e-9)
}

func TestHoursStopAtTheEndOfTheWindow(t *testing.T) {
	now := calTime("2026-05-20", "18:10")
	setNow(t, now)
	f := testFact("ahead", "github.com/a/x", now.Add(-10*time.Minute), 40*time.Minute, 1)
	sel := factFilter{Since: now.Add(-12 * time.Hour), Until: now}.pick([]*fact{f})
	_, regions := sel.places(measureHours)
	trend := buildRegionTrend(sel, regions, now.Add(-12*time.Hour), now, regionOptions(measureHours))
	require.InDelta(t, 1.0/6, sum(trend.Chart.Datasets[0].Values), 1e-9)

	year := buildYearStrip(en, []*fact{f}, yearStart(en, now), span{now, now}, now, measureHours, "", func(string) string { return "" })
	require.Contains(t, year.Days[len(year.Days)-1].Title, "10m")
	work := newCalWork([]*fact{f}, nil, now)
	require.Equal(t, now, work.Blocks[0].End)
}

func regionOptions(measure string) mapOptions {
	return mapOptions{l: en, Measure: measure, Families: newFamilies(), RegionURL: func(name string) string { return name }}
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
		require.Equal(t, en.Hours(sum(d.Values)), trend.Legend[i].Value, "the legend says what is drawn")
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
	days, _ := buildDays(facts, nine, nine.Add(8*time.Hour), testDayOptions(measureHours))
	require.Equal(t, []dayBar{{days[0].Bars[0].Land, "a: 1h 30m of 2h", 75}, {days[0].Bars[1].Land, "b: 30m of 2h", 25}}, days[0].Bars)
	require.Equal(t, "2h", days[0].Places[0].Value, "the project itself ran for two hours")
	require.Equal(t, "a: 1h 30m of 2h", days[0].Places[0].Part, "and has less of the bar")
	short, _ := buildDays([]*fact{testFact("c", "github.com/acme/c", nine, 0, 1)}, nine, nine.Add(8*time.Hour), testDayOptions(measureHours))
	require.Empty(t, short[0].Places[0].Part, "no time, no parts")

	shares := selection{Facts: facts, Until: nine.Add(8 * time.Hour)}.shares()
	require.InDelta(t, 1.5, shares["acme/a"], 1e-9)
	require.InDelta(t, 0.5, shares["acme/b"], 1e-9)
}

func TestADateReadsOutItsProjects(t *testing.T) {
	nine := calTime("2026-05-20", "09:00")
	var facts []*fact
	for i, name := range []string{"a", "b", "c", "d", "e"} {
		facts = append([]*fact{testFact(name, "github.com/acme/"+name, nine.Add(time.Duration(i)*time.Hour), time.Duration(50-i)*time.Minute, 1)}, facts...)
	}
	title := func(n int) string {
		some := facts[len(facts)-n:]
		d := &calDrawing{l: en, period: newCalPeriod(calMonth, "2026-05-20", nine.AddDate(0, 0, 3)), work: newCalWork(some, nil, time.Time{}), fam: newFamilies()}
		day := localDay(nine)
		return d.date(day, d.work.segments(day, nextDay(day))[day.Format(time.DateOnly)], 3).Title
	}
	require.Equal(t, "Wednesday, May 20: 4 sessions, 3h 14m. a 50m, b 49m, c 48m, d 47m", title(4))
	require.Equal(t, "Wednesday, May 20: 5 sessions, 4h. a 50m, b 49m, c 48m and 2 more", title(5))
}

func TestEveryListCountsFoldedSubagents(t *testing.T) {
	const rocket = "git@github.com:acme/rocket.git"
	nine := calTime("2026-05-20", "09:00")
	child := testFact("child", rocket, nine.Add(10*time.Minute), 10*time.Minute, 7)
	child.Parent = "parent"
	facts := []*fact{testFact("next", rocket, nine.Add(30*time.Minute), 10*time.Minute, 3), child, testFact("parent", rocket, nine, 30*time.Minute, 100)}
	up, o := lineageOf(facts), testDayOptions(measureSessions)
	o.Up = up
	days, _ := buildDays(facts, nine, nine.Add(8*time.Hour), o)
	facts = foldSubagents(facts, up)
	d := &calDrawing{l: en, period: newCalPeriod(calDay, "2026-05-20", nine.AddDate(0, 0, 3)), work: newCalWork(facts, up, time.Time{}), fam: newFamilies()}
	segs := d.work.segments(d.period.Start, d.period.End)["2026-05-20"]
	for name, rows := range map[string][]sessionLine{
		"popover": d.rows(d.work.Items, false), "agenda": d.entries(nine, segs, nil, nil)[0].Titles,
		"day log": days[0].Places[0].Works, "latest": latestSessions(en, facts[2:], newFamilies(), 5, nil),
	} {
		require.Equal(t, "parent", rows[0].ID, name)
		require.Equal(t, "107 tokens", rows[0].TokensFull, name)
		require.Equal(t, int64(1), rows[0].Subagents, name)
		for _, row := range rows {
			require.NotEqual(t, "child", row.ID, "%s: its parent stands for it", name)
		}
	}
}

// runningPanel has one session, which started before the last 12 hours and
// ended inside them, and more when given.
func runningPanel(t *testing.T, more ...*prosav1.Session) *Panel {
	t.Helper()
	at := nowFn().Add(-12*time.Hour - 30*time.Minute)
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
		if strings.HasPrefix(page, "/projects") {
			require.Regexp(t, `class="place-locator">\s*<div[^>]*>\s*<`, body, "the map is drawn by hours")
		} else if strings.HasPrefix(page, "/profiles") {
			require.Contains(t, body, `<span class="side-value">30m</span>`, page)
		}
	}
}

// The locator is drawn by what the project has, whatever the others did.
func TestAProjectIsOnItsOwnMap(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(-2 * time.Hour)
	p := runningPanel(t, &prosav1.Session{
		Id: "new", Agent: "codex", ProjectRemote: "git@github.com:acme/anvil.git", FirstPrompt: "new one",
		StartedAt: timestamppb.New(at), LastActivityAt: timestamppb.New(at.Add(time.Hour)), Usage: &prosav1.TokenUsage{TotalTokens: 7},
	})
	rocket := getPage(t, p, "/projects/acme/rocket?last=12h")
	require.Regexp(t, `class="mini [^"]*is-here"[^>]*aria-label="rocket[^"]*30m`, rocket)
	require.Contains(t, rocket, "2nd busiest of 2 projects")
	require.Contains(t, getPage(t, p, "/projects/acme/anvil?last=12h"), "Your busiest project of 1", "by sessions")
	require.Contains(t, getPage(t, runningPanel(t), "/projects/acme/rocket?last=12h"), "Your busiest project of 1", "by hours")
}

func TestOverviewsShowHoursWhenNothingStarted(t *testing.T) {
	setNow(t, calTime("2026-05-20", "18:00"))
	p := runningPanel(t)
	home := getPage(t, p, "/?last=12h")
	require.Contains(t, home, "In the last 12 hours you worked on rocket")
	require.Contains(t, home, "Started earlier that day")
	require.NotContains(t, home, "Continued from the day before")
	projects := getPage(t, p, "/projects?last=12h")
	require.Contains(t, projects, "1 project in 1 region")
	require.Contains(t, projects, `aria-label="Map of projects by hours"`)
	require.Contains(t, projects, "Codex", "the agents of its sessions")
	require.Contains(t, getPage(t, p, "/projects?last=12h&region=acme"), "acme: 30m with a session running, across 1 project")
	profiles := getPage(t, p, "/profiles?last=12h")
	require.Contains(t, profiles, "No session started with any profile in this window.")
	require.Regexp(t, `<dt>Hours</dt><dd class="stat-value">30m</dd>`, profiles)
	require.Regexp(t, `Codex / work</a>.*<span class="bars-value">30m</span>`, profiles)
	require.Regexp(t, `<span class="side-value">30m</span>`, profiles)
	require.NotContains(t, profiles, "Not used in this window")
}

func TestLegendsAddUpWhatIsDrawn(t *testing.T) {
	now := calTime("2026-05-20", "18:00")
	setNow(t, now)
	facts := []*fact{
		testFact("new", "github.com/a/x", now.AddDate(0, 0, -1), time.Hour, 1),
		testFact("old", "github.com/a/x", now.AddDate(0, 0, -400), time.Hour, 1),
	}
	since := now.AddDate(-3, 0, 0)
	sel := factFilter{Since: since, Until: now}.pick(facts)
	_, regions := sel.places(measureSessions)
	require.Equal(t, "1", buildRegionTrend(sel, regions, since, now, regionOptions(measureSessions)).Legend[0].Value)
	require.Equal(t, "1", fleetTrend(en, facts, since, now, []fleetSeries{{Name: "all", Facts: facts}}).Legend[0].Value)
	require.Equal(t, "1", buildModelShare(en, facts, newTimeline(en, facts, since, now)).Legend[0].Value)
	for i, agent := range []string{"claude-code", "gemini", "hermes", "opencode"} {
		for range 2 + i {
			f := testFact(agent, "github.com/a/x", now.AddDate(0, 0, -500), time.Hour, 1)
			f.Agent = agent
			facts = append(facts, f)
		}
	}
	_, legend, total := agentTrend(en, facts, newTimeline(en, facts, since, now), summaryAgents)
	require.Equal(t, int64(1), total)
	require.Equal(t, []legendRow{{Name: "Codex", Class: "s2", Value: "1"}}, legend, "agents that are not drawn have no entry")
}

// Work that went on into the window is drawn although nothing started then.
func TestRegionTrendDrawsHoursFromBeforeTheWindow(t *testing.T) {
	now := calTime("2026-05-20", "18:00")
	setNow(t, now)
	since := now.AddDate(0, 0, -365)
	facts := []*fact{
		testFact("new", "github.com/a/x", now.AddDate(0, 0, -30), time.Hour, 1),
		testFact("before", "github.com/a/x", since.Add(-time.Hour), 2*time.Hour, 1),
	}
	sel := factFilter{Since: since, Until: now}.pick(facts)
	_, regions := sel.places(measureHours)
	trend := buildRegionTrend(sel, regions, since, now, regionOptions(measureHours))
	require.InDelta(t, 2, sum(trend.Chart.Datasets[0].Values), 1e-9)
	require.Equal(t, "2h", trend.Legend[0].Value)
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

func TestAChosenDayStopsNow(t *testing.T) {
	now := calTime("2026-05-20", "18:10")
	setNow(t, now)
	p := newPanelWithFakeSessions(t, fakeSessionsService{listResponse: &prosav1.ListResponse{Sessions: []*prosav1.Session{{
		Id: "ahead", Agent: "codex", ProjectRemote: "git@github.com:acme/rocket.git", FirstPrompt: "ahead",
		StartedAt: timestamppb.New(now.Add(-10 * time.Minute)), LastActivityAt: timestamppb.New(now.Add(30 * time.Minute)),
	}}, TotalCount: 1}})
	for _, page := range []string{"/?last=7d&by=hours", "/?last=7d&by=hours&day=2026-05-20"} {
		body := getPage(t, p, page)
		require.Contains(t, body, "rocket: 10m", page)
		require.NotContains(t, body, "rocket: 40m", page)
	}
}

// On 1 November 2026 New York goes from 01:59 back to 01:00.
func TestCalendarTellsTheRepeatedHourApart(t *testing.T) {
	zone(t, "America/New_York")
	at := time.Date(2026, 11, 1, 5, 50, 0, 0, time.UTC)
	facts := []*fact{testFact("night", "github.com/a/x", at, 20*time.Minute, 1)}
	w := newCalWork(facts, nil, time.Time{})
	s := w.segments(localDay(at), nextDay(at))["2026-11-01"][0]
	require.InDelta(t, 1.0/3, s.To-s.From, 1e-9, "as long as it ran")
	for _, tc := range []struct{ start, length, want time.Duration }{
		{-40 * time.Minute, 90 * time.Minute, 90 * time.Minute}, // 01:10 to 01:40
		{-20 * time.Minute, time.Hour, time.Hour},               // 01:30 to 01:30
		{-110 * time.Minute, 5 * time.Hour, 4 * time.Hour},      // 00:00 to 04:00, which the axis has
	} {
		from := at.Add(tc.start)
		s := newCalWork([]*fact{testFact("night", "github.com/a/x", from, tc.length, 1)}, nil, time.Time{}).segments(localDay(at), nextDay(at))["2026-11-01"][0]
		require.InDelta(t, tc.want.Hours(), s.To-s.From, 1e-9, from)
	}
	require.Equal(t, "1:50 AM EDT to 1:10 AM EST", calRange(en, s.Start, s.End))
	require.Equal(t, "12:50 AM to 2:10 AM", calRange(en, at.Add(-time.Hour), at.Add(80*time.Minute)))
}

// The two hours that read 01 are told apart in lists and charts too.
func TestRepeatedTimesNameTheirZone(t *testing.T) {
	zone(t, "America/New_York")
	first := time.Date(2026, 11, 1, 5, 15, 0, 0, time.UTC)
	second := first.Add(time.Hour)
	setNow(t, first.Add(6*time.Hour))
	facts := []*fact{testFact("two", "github.com/a/x", second, time.Minute, 1), testFact("one", "github.com/a/y", first, time.Minute, 1)}
	d := &calDrawing{l: en, period: newCalPeriod(calDay, "", nowFn()), work: newCalWork(facts, nil, time.Time{}), fam: newFamilies()}
	column := d.grid().Columns[0]
	require.Equal(t, []string{"1:15 AM EDT", "1:15 AM EST"}, []string{column.Entries[0].Clock, column.Entries[1].Clock})
	require.Equal(t, []string{"1:15 AM EDT", "1:15 AM EST"}, []string{column.Tiles[0].Note, column.Tiles[1].Note})
	require.Equal(t, "1:15 AM EST", newSessionLine(en, facts[0], "").When)
	require.Equal(t, "Today 1:15 AM EDT", dayTime(en, first))
	require.Equal(t, "Nov 1, 2026, 1:15 AM EST", stamp(en, second))
	require.Equal(t, []string{"1:15:00 AM EDT", "1:15:00 AM EST"}, []string{clockSeconds(en, first), clockSeconds(en, second)})
	require.Equal(t, []string{"12 AM", "1 AM EDT", "1 AM EST", "2 AM"}, newTimeline(en, facts, first.Add(-time.Hour), first.Add(2*time.Hour)).labels)
}

func TestAgendaListsADayInOrder(t *testing.T) {
	at := func(day, clock string) time.Time { return calTime("2026-05-"+day, clock) }
	facts := []*fact{
		testFact("again", "github.com/acme/rocket", at("20", "00:15"), 5*time.Minute, 1),
		testFact("between", "github.com/acme/anvil", at("20", "00:02"), time.Minute, 1),
		testFact("open", "github.com/acme/forgotten", at("20", "00:01"), 20*time.Hour, 1),
		testFact("late", "github.com/acme/rocket", at("19", "23:40"), 15*time.Minute, 1),
		testFact("over", "github.com/acme/night", at("19", "23:30"), 31*time.Minute, 1),
	}
	d := &calDrawing{l: en, period: newCalPeriod(calDay, "2026-05-20", at("23", "12:00")), work: newCalWork(facts, nil, time.Time{}), fam: newFamilies()}
	var got []string
	for _, e := range d.grid().Columns[0].Entries {
		got = append(got, e.Clock+" "+e.Name)
	}
	require.Equal(t, []string{"12:00 AM night", "12:01 AM forgotten", "12:02 AM anvil", "12:15 AM rocket"}, got)
}

func TestDaysGoBackOverASkippedDate(t *testing.T) {
	loc := zone(t, "Pacific/Apia") // without 30 December 2011
	last := dayOf(2011, 12, 31)
	require.Equal(t, dayOf(2011, 12, 29), addDays(last, -1))
	require.Equal(t, last, addDays(last, 0))
	period := newCalPeriod(calDay, "2011-12-31", time.Date(2012, 2, 1, 0, 0, 0, 0, loc))
	require.Equal(t, dayOf(2011, 12, 29), period.PrevStart)
	require.Contains(t, calLinks{today: period.Today}.nav(en, period).Prev, "date=2011-12-29")

	now := time.Date(2012, 2, 1, 0, 0, 0, 0, loc)
	week := newCalPeriod(calWeek, "2011-12-31", now)
	require.Len(t, week.Days(), 7)
	require.Equal(t, dayOf(2011, 12, 24), week.Start)
	before := newCalPeriod(calWeek, "2011-12-29", now)
	require.Contains(t, calLinks{today: before.Today}.nav(en, before).Next, "date=2012-01-06", "seven days on, without the skipped one")

	d := &calDrawing{l: es, period: newCalPeriod(calMonth, "2011-12-31", now), work: newCalWork(nil, nil, time.Time{}), fam: newFamilies()}
	weeks := d.month(d.period.Start, nil, 3).Weeks
	require.Equal(t, []string{"26", "27", "28", "29", "", "31", "1"}, dateNumbers(weeks[len(weeks)-1]))
	d.period = newCalPeriod(calMonth, "2012-01-31", now)
	require.Equal(t, []string{"26", "27", "28", "29", "", "31", "1"}, dateNumbers(d.month(d.period.Start, nil, 3).Weeks[0]))

	setNow(t, now)
	year := buildYearStrip(en, nil, yearStart(en, now), span{now, now}, now, measureSessions, "", func(string) string { return "" })
	for _, day := range year.Days {
		at, err := time.Parse(time.DateOnly, day.Date)
		require.NoError(t, err)
		require.Equal(t, en.Into(at.Weekday())+2, day.Weekday, day.Date)
	}
}

func dateNumbers(week []calDate) []string {
	out := make([]string, 0, len(week))
	for _, day := range week {
		out = append(out, day.Num)
	}
	return out
}

// St. John's went from 00:01 on 7 November 2010 back to 23:01.
func TestChartsAndHoursAgreeOnTheDay(t *testing.T) {
	zone(t, "America/St_Johns")
	at := time.Date(2010, 11, 7, 3, 0, 0, 0, time.UTC)
	setNow(t, at.Add(12*time.Hour))
	f := testFact("night", "github.com/a/x", at, time.Hour, 7)
	tl := newTimeline(en, []*fact{f}, at.AddDate(0, 0, -3), at.AddDate(0, 0, 1))
	for _, measure := range []string{measureSessions, measureHours, measureTokens} {
		require.Equal(t, tl.values([]*fact{f}, measureSessions)[3] > 0, tl.values([]*fact{f}, measure)[3] > 0, measure)
		require.Positive(t, tl.values([]*fact{f}, measure)[3], measure)
	}
	require.Equal(t, "Today", dayBucket(en, at))
	require.Equal(t, []string{"2010-11-07", "codex", "1"}, dayRows([]*fact{f}, at, at)[0].Values)
	require.Equal(t, [][]string{{"0", "23", "1"}}, [][]string{slotRows([]*fact{f})[0].Values}, "Sunday, at the hour that the clock shows")
	require.Equal(t, "Today 11:30 PM NST", dayTime(en, at))
	drawn := newCalWork([]*fact{f}, nil, time.Time{}).segments(localDay(at), nextDay(at))["2010-11-07"][0]
	require.Equal(t, []float64{23.5, 24}, []float64{drawn.From, drawn.To}, "up to the end of the axis")
	midnight := at.Add(-30 * time.Minute) // the first one
	for start, length := range map[time.Time]time.Duration{midnight: 30 * time.Minute, midnight.Add(-20 * time.Minute): 50 * time.Minute} {
		f := testFact("over", "github.com/a/x", start, length, 1)
		drawn := newCalWork([]*fact{f}, nil, time.Time{}).segments(localDay(at), nextDay(at))["2010-11-07"][0]
		require.Equal(t, []float64{0, 0.5}, []float64{drawn.From, drawn.To}, "from midnight to 23:30, as long as it ran")
	}
	morning := newCalWork([]*fact{testFact("long", "github.com/a/x", midnight, 6*time.Hour, 1)}, nil, time.Time{}).segments(localDay(at), nextDay(at))["2010-11-07"][0]
	require.Equal(t, []float64{0, 5}, []float64{morning.From, morning.To}, "to 05:00, which the axis has")
	setNow(t, at.AddDate(0, 0, 5))
	require.Equal(t, "Nov 7, 11:30 PM NST", dayTime(en, at))
	setNow(t, at.AddDate(2, 0, 0))
	require.Equal(t, "Nov 7, 2010", dayTime(en, at))
}
