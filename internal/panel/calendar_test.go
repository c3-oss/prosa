package panel

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

func calTime(day, clock string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", day+" "+clock, time.Local)
	if err != nil {
		panic(err)
	}
	return t
}

func TestCalPeriod(t *testing.T) {
	now := calTime("2026-05-20", "15:00")
	day := func(s string) time.Time { return calTime(s, "00:00") }
	for _, tc := range []struct {
		view, date, title    string
		start, end, prevFrom string
		current              bool
	}{
		{calDay, "", "Wednesday, May 20, 2026", "2026-05-20", "2026-05-21", "2026-05-19", true},
		{calWeek, "", "May 14 – 20, 2026", "2026-05-14", "2026-05-21", "2026-05-07", true},
		{calWeek, "2026-05-03", "Apr 27 – May 3, 2026", "2026-04-27", "2026-05-04", "2026-04-20", false},
		{calWeek, "2026-01-02", "Dec 27, 2025 – Jan 2, 2026", "2025-12-27", "2026-01-03", "2025-12-20", false},
		{calMonth, "2026-02-14", "February 2026", "2026-02-01", "2026-03-01", "2026-01-01", false},
		{calYear, "", "2026", "2026-01-01", "2027-01-01", "2025-01-01", true},
		{calDay, "2027-01-01", "Wednesday, May 20, 2026", "2026-05-20", "2026-05-21", "2026-05-19", true},
		{calDay, "nonsense", "Wednesday, May 20, 2026", "2026-05-20", "2026-05-21", "2026-05-19", true},
	} {
		t.Run(tc.view+" "+tc.date, func(t *testing.T) {
			p := newCalPeriod(tc.view, tc.date, now)
			require.Equal(t, tc.title, p.Title(en))
			require.Equal(t, day(tc.start), p.Start)
			require.Equal(t, day(tc.end), p.End)
			require.Equal(t, day(tc.prevFrom), p.PrevStart)
			require.Equal(t, tc.current, p.Current())
			if !tc.current {
				require.Equal(t, p.Start, p.PrevTo)
			}
		})
	}
	require.Equal(t, calTime("2026-05-19", "15:00"), newCalPeriod(calDay, "", now).PrevTo, "today is compared with yesterday until the same time")
}

func TestCalPhrase(t *testing.T) {
	now := calTime("2026-05-20", "15:00")
	for _, tc := range []struct{ view, date, want string }{
		{calDay, "", "Today"},
		{calDay, "2026-05-19", "Yesterday"},
		{calWeek, "", "In the last 7 days"},
		{calWeek, "2026-05-10", "From May 4 to May 10"},
		{calMonth, "", "This month"},
		{calMonth, "2026-03-02", "In March"},
		{calMonth, "2025-03-02", "In March 2025"},
		{calYear, "", "This year"},
		{calYear, "2025-03-02", "In 2025"},
	} {
		require.Equal(t, tc.want, newCalPeriod(tc.view, tc.date, now).Phrase(en), tc.view+" "+tc.date)
	}
}

func TestCalLinksRoundTrip(t *testing.T) {
	now := calTime("2026-05-20", "15:00")
	l := calLinks{q: url.Values{"agent": {"codex"}}, today: localDay(now)}
	for _, view := range []string{calDay, calWeek, calMonth, calYear} {
		here := newCalPeriod(view, "2025-03-10", now)
		next, err := url.Parse(l.nav(en, here).Next)
		require.NoError(t, err)
		require.Equal(t, "codex", next.Query().Get("agent"))
		after := newCalPeriod(view, next.Query().Get("date"), now)
		require.Equal(t, here.End, after.Start, view)
		prev, err := url.Parse(l.nav(en, after).Prev)
		require.NoError(t, err)
		require.Equal(t, here.Start, newCalPeriod(view, prev.Query().Get("date"), now).Start, view)
	}
	require.Empty(t, l.nav(en, newCalPeriod(calWeek, "", now)).Next, "nothing after today")
}

func newestFirst(facts ...*fact) []*fact {
	for i, j := 0, len(facts)-1; i < j; i, j = i+1, j-1 {
		facts[i], facts[j] = facts[j], facts[i]
	}
	return facts
}

func TestCalWorkMergesAProjectsSessions(t *testing.T) {
	const day = "2026-05-20"
	const rocket, anvil = "git@github.com:acme/rocket.git", "git@github.com:acme/anvil.git"
	child := testFact("child", rocket, calTime(day, "09:10"), time.Hour, 7)
	child.Parent = "a"
	facts := newestFirst(
		testFact("a", rocket, calTime(day, "09:00"), time.Hour, 100),
		child,
		testFact("other", anvil, calTime(day, "09:30"), 2*time.Hour, 1),
		testFact("b", rocket, calTime(day, "10:20"), 40*time.Minute, 50),
		testFact("later", rocket, calTime(day, "12:00"), time.Hour, 5),
		testFact("forgotten", rocket, calTime(day, "13:00"), 40*time.Hour, 9),
	)
	up := lineageOf(facts)
	w := newCalWork(foldSubagents(facts, up), up, time.Time{})
	from := calTime(day, "00:00")
	segs := w.segments(from, nextDay(from))[day]

	require.Len(t, w.Items, 5, "the subagent is folded into its session")
	require.Equal(t, int64(1), w.Items[0].Subs.Count)
	require.Len(t, w.Blocks, 3, "a pause of 20 minutes joins, one of an hour splits")
	require.Len(t, segs[0].Items, 2)
	require.True(t, w.Blocks[0].End.Equal(calTime(day, "11:00")))
	require.Len(t, w.Open, 1)
	require.InDelta(t, 3.5, w.hoursIn(from, from.AddDate(0, 0, 1)), 1e-9, "overlaps count once, the forgotten session not at all")
	require.Len(t, w.openIn(from.AddDate(0, 0, 1), from.AddDate(0, 0, 2)), 1, "still open the day after")
	require.Empty(t, w.openIn(from.AddDate(0, 0, 3), from.AddDate(0, 0, 4)))
}

func TestCalWorkKeepsSubagentsOfASessionLeftOpen(t *testing.T) {
	const day = "2026-05-20"
	const rocket, anvil = "git@github.com:acme/rocket.git", "git@github.com:acme/anvil.git"
	sub := func(id, parent, project, at string, length time.Duration) *fact {
		f := testFact(id, project, calTime(day, at), length, 3)
		f.Parent = parent
		return f
	}
	facts := newestFirst(
		testFact("forgotten", rocket, calTime(day, "08:00"), 40*time.Hour, 9),
		sub("helper", "forgotten", rocket, "10:00", time.Hour),
		testFact("short", rocket, calTime(day, "15:00"), 30*time.Minute, 9),
		sub("inside", "short", rocket, "15:00", time.Hour),
		sub("elsewhere", "short", anvil, "15:10", 20*time.Minute),
	)
	up := lineageOf(facts)
	w := newCalWork(foldSubagents(facts, up), up, time.Time{})
	from := calTime(day, "00:00")
	segs := w.segments(from, nextDay(from))[day]

	require.Len(t, w.Items, 2, "only sessions the owner started count as sessions")
	require.Len(t, w.Blocks, 3)
	require.Equal(t, "1 subagent", segs[0].Count.label(en))
	require.Equal(t, "helper", segs[0].Items[0].ID)
	require.Equal(t, "1 session, 1 subagent", segs[1].Count.label(en))
	require.True(t, w.Blocks[1].End.Equal(calTime(day, "16:00")), "a subagent that outlasts its session extends the block")
	require.Equal(t, "elsewhere", segs[2].Items[0].ID)
	require.Equal(t, "1 subagent", segs[2].Count.label(en), "it counts where it worked")

	require.InDelta(t, 2, w.hoursIn(from, from.AddDate(0, 0, 1)), 1e-9)
	require.InDelta(t, sumFacts(facts).Busy().Hours(), w.hoursIn(from, from.AddDate(0, 0, 1)), 1e-9, "the same hours as on the other pages")
	require.InDelta(t, 0.5, w.hoursIn(calTime(day, "10:30"), calTime(day, "15:00")), 1e-9)
	require.InDelta(t, 1.0/3, w.placeIn("acme/anvil", from, from.AddDate(0, 0, 1)), 1e-9)
}

func TestCalSegmentsCrossMidnight(t *testing.T) {
	w := newCalWork([]*fact{testFact("night", "git@github.com:acme/rocket.git", calTime("2026-05-19", "22:00"), 5*time.Hour, 1)}, nil, time.Time{})
	segs := w.segments(calTime("2026-05-19", "00:00"), calTime("2026-05-21", "00:00"))
	first, second := segs["2026-05-19"], segs["2026-05-20"]
	require.Len(t, first, 1)
	require.Len(t, second, 1)
	require.Equal(t, []float64{22, 24}, []float64{first[0].From, first[0].To})
	require.Equal(t, []float64{0, 3}, []float64{second[0].From, second[0].To})
	require.True(t, first[0].Next)
	require.True(t, second[0].Before)
	require.Len(t, first[0].Started, 1)
	require.Empty(t, second[0].Started, "it counts on the day it started")
}

// A subagent may work on past midnight without the session that started it.
func TestCalSegmentNamesWhoWorkedThatDay(t *testing.T) {
	const rocket = "git@github.com:acme/rocket.git"
	child := testFact("child", rocket, calTime("2026-05-19", "23:00"), 3*time.Hour, 7)
	nested := testFact("nested", rocket, calTime("2026-05-20", "00:30"), time.Hour, 2)
	child.Parent, nested.Parent = "parent", "child"
	facts := newestFirst(testFact("parent", rocket, calTime("2026-05-19", "22:00"), 90*time.Minute, 100), child, nested)
	up := lineageOf(facts)
	segs := newCalWork(foldSubagents(facts, up), up, time.Time{}).segments(calTime("2026-05-19", "00:00"), calTime("2026-05-21", "00:00"))

	first, second := segs["2026-05-19"][0], segs["2026-05-20"][0]
	require.Len(t, first.Items, 1)
	require.Equal(t, "parent", first.Items[0].ID)
	require.Equal(t, "1 session, 1 subagent", first.Count.label(en), "the other one started on the day after")
	require.Len(t, second.Items, 1)
	require.Equal(t, "child", second.Items[0].ID)
	require.Equal(t, "2 subagents", second.Count.label(en))
	require.Equal(t, 2.0, second.To)
}

func calSegs(spans ...[2]float64) []*calSegment {
	out := make([]*calSegment, 0, len(spans))
	for _, s := range spans {
		out = append(out, &calSegment{Items: []*calItem{{}}, From: s[0], To: s[1]})
	}
	return out
}

func TestCalAxisSkipsQuietHours(t *testing.T) {
	a := newCalAxis(calSegs([2]float64{9.5, 10.5}, [2]float64{15, 16}), -1)
	require.Equal(t, 9, a.First)
	require.Equal(t, 16, a.Last)
	require.Equal(t, [][2]int{{11, 15}}, a.quiet)
	require.InDelta(t, 2+quietRow+1, a.rows(), 1e-9)
	require.InDelta(t, 0.5, a.row(9.5), 1e-9)
	require.InDelta(t, 2+quietRow, a.row(15), 1e-9)

	require.Equal(t, 21, newCalAxis(calSegs([2]float64{9, 10}), 20.5).Last, "the current hour stays in view")
	require.Equal(t, 0, newCalAxis(calSegs([2]float64{0, 24}), -1).First)
	require.InDelta(t, 24, newCalAxis(calSegs([2]float64{0, 24}), -1).rows(), 1e-9)
}

func TestLayoutLanesKeepsBlocksApart(t *testing.T) {
	segs := calSegs(
		[2]float64{8, 9}, // alone
		[2]float64{10, 14}, [2]float64{10.5, 13}, [2]float64{11, 11.5}, [2]float64{11.2, 12},
		[2]float64{16, 18}, [2]float64{17, 17.2},
	)
	a := newCalAxis(segs, -1)
	a.place(segs, 0.4)
	spots := layoutLanes(segs, 2, 0.9)

	drawn := 0
	for i, s := range spots {
		drawn += len(s.Segs)
		require.GreaterOrEqual(t, s.X, 0.0)
		require.LessOrEqual(t, s.X+s.W, 1+1e-9)
		top, bottom := s.bounds()
		for _, o := range spots[i+1:] {
			oTop, oBottom := o.bounds()
			apart := bottom <= oTop+1e-9 || oBottom <= top+1e-9 || s.X+s.W <= o.X+1e-9 || o.X+o.W <= s.X+1e-9
			require.True(t, apart, "blocks overlap: %v-%v and %v-%v", top, bottom, oTop, oBottom)
		}
	}
	require.Equal(t, len(segs), drawn, "every block is drawn once")
	require.InDelta(t, 1, spots[0].W, 1e-9, "a block with nothing beside it takes the whole width")
}

func TestCalHours(t *testing.T) {
	for in, want := range map[float64]string{0: "<1m", 0.5: "30m", 2: "2h", 26.5: "26h 30m", 150.2: "150h"} {
		require.Equal(t, want, calHours(en, in), fmt.Sprint(in))
	}
}

func TestCalendarPages(t *testing.T) {
	p := newAtlasPanel(t, nil)
	started := yesterdayNoon()
	date := started.Format(time.DateOnly)

	week := getPage(t, p, "/?view=week")
	require.Contains(t, week, "Codex")
	require.Contains(t, week, ">rocket<")
	require.NotContains(t, week, `class="aside`, "the calendar has the whole width")
	require.Contains(t, week, "popovertarget=", "two sessions of one project open a list")
	require.Contains(t, week, "session=two")
	require.NotContains(t, week, "session=one-child", "subagents stay behind their session")

	day := getPage(t, p, "/?view=day&date="+date)
	require.Contains(t, day, started.Format("Monday, January 2, 2006"))
	require.Contains(t, day, "prompt three")

	require.Contains(t, getPage(t, p, "/?view=month&date="+date), "/?date="+date+"&amp;view=day")
	require.Contains(t, getPage(t, p, "/?view=year&date="+date), "/?date="+date+"&amp;view=day")

	filtered := getPage(t, p, "/?view=week&agent=claude-code")
	require.Contains(t, filtered, "prompt two")
	require.NotContains(t, filtered, "prompt three")
	require.Contains(t, filtered, "agent=claude-code&amp;view=month", "filters survive a change of view")

	empty := getPage(t, p, "/?view=day&date=2020-01-01")
	require.Contains(t, empty, "No sessions here")
	require.Contains(t, empty, "Go to the day before", "nothing ran before it")
	empty = getPage(t, p, "/?view=day&date="+started.AddDate(0, 0, 1).Format(time.DateOnly)+"&agent=claude-code&project=acme/anvil")
	require.Contains(t, empty, "No sessions here")
	require.Contains(t, empty, "Clear the filters")
}

func TestOnlyAMonthWithWorkHasHours(t *testing.T) {
	now := time.Date(2026, 6, 15, 15, 0, 0, 0, time.Local)
	setNow(t, now)
	s := atlasSessions()[0]
	s.StartedAt, s.LastActivityAt = timestamppb.New(now.Add(-26*time.Hour)), timestamppb.New(now.Add(-25*time.Hour))
	p := newPanelWithFakeSessions(t, fakeSessionsService{listResponse: &prosav1.ListResponse{Sessions: []*prosav1.Session{s}, TotalCount: 1}})

	months := strings.Split(getPage(t, p, "/?view=year&date=2026-06-15"), `<section class="cal-mini`)[1:]
	require.Len(t, months, 12)
	for i, month := range months {
		month, _, _ = strings.Cut(month, "</section>")
		head, dates, _ := strings.Cut(month, "</h2>")
		require.Equal(t, i == 5, strings.Contains(dates, "is-level-"), "month %d", i+1)
		require.Equal(t, i == 5, regexp.MustCompile(`<span>[^<]+</span>`).MatchString(head), "month %d: %s", i+1, head)
	}
}

func TestCalendarFindsTheLastDayWithWork(t *testing.T) {
	loc := zone(t, "America/Sao_Paulo")
	setNow(t, time.Date(2026, 6, 23, 15, 0, 0, 0, loc))
	pageWith := func(from, to time.Time) string {
		s := atlasSessions()[0]
		s.StartedAt, s.LastActivityAt = timestamppb.New(from), timestamppb.New(to)
		p := newPanelWithFakeSessions(t, fakeSessionsService{listResponse: &prosav1.ListResponse{Sessions: []*prosav1.Session{s}, TotalCount: 1}})
		return getPage(t, p, "/?view=day&date=2026-06-23")
	}
	late := pageWith(time.Date(2026, 6, 22, 22, 0, 0, 0, loc), time.Date(2026, 6, 22, 22, 30, 0, 0, loc))
	require.Contains(t, late, `href="/?date=2026-06-22&amp;view=day#days">Go to the last day with work`, "it is the next day in UTC")
	overnight := pageWith(time.Date(2026, 6, 20, 23, 0, 0, 0, loc), time.Date(2026, 6, 21, 1, 0, 0, 0, loc))
	require.Contains(t, overnight, `href="/?date=2026-06-21&amp;view=day#days">Go to the last day with work`)
}

func TestMenusCountWhatWasAlreadyRunning(t *testing.T) {
	loc := zone(t, "America/Sao_Paulo")
	setNow(t, time.Date(2026, 6, 23, 15, 0, 0, 0, loc))
	night, morning := atlasSessions()[2], atlasSessions()[3] // Claude Code and Codex
	night.StartedAt, night.LastActivityAt = timestamppb.New(time.Date(2026, 6, 22, 23, 50, 0, 0, loc)), timestamppb.New(time.Date(2026, 6, 23, 0, 30, 0, 0, loc))
	morning.StartedAt, morning.LastActivityAt = timestamppb.New(time.Date(2026, 6, 23, 9, 0, 0, 0, loc)), timestamppb.New(time.Date(2026, 6, 23, 10, 0, 0, 0, loc))
	p := newPanelWithFakeSessions(t, fakeSessionsService{listResponse: &prosav1.ListResponse{Sessions: []*prosav1.Session{morning, night}, TotalCount: 2}})
	require.Contains(t, getPage(t, p, "/?view=day&date=2026-06-23"), `name="agent" value="claude-code"`)

	setNow(t, time.Date(2026, 6, 23, 12, 10, 0, 0, loc))
	for _, page := range []string{"/?view=log&last=12h", "/projects?last=12h", "/profiles?last=12h"} {
		require.Contains(t, getPage(t, p, page), `name="agent" value="claude-code"`, page)
	}
	require.NotContains(t, getPage(t, p, "/sessions?last=12h"), `name="agent" value="claude-code"`, "that list has the sessions that started")
}

func TestCalendarShowsSessionsLeftOpen(t *testing.T) {
	at := time.Now().AddDate(0, 0, -20)
	old := atlasSessions()[3]
	old.StartedAt, old.LastActivityAt = timestamppb.New(at), timestamppb.New(at.AddDate(0, 0, 15))
	p := newPanelWithFakeSessions(t, fakeSessionsService{listResponse: &prosav1.ListResponse{Sessions: []*prosav1.Session{old}, TotalCount: 1}})
	page := getPage(t, p, "/?view=day&date="+at.AddDate(0, 0, 10).Format(time.DateOnly))
	require.Contains(t, page, "1 open")
	require.Contains(t, page, "No other work this day")
	require.NotContains(t, page, "No sessions here")
}

func TestCalendarRemembersTheView(t *testing.T) {
	p, fake := newPanelWithWindowPreferences(t, map[string]string{})
	current := func(page string) string {
		_, rest, ok := strings.Cut(page, `<section class="calendar is-`)
		require.True(t, ok)
		name, _, _ := strings.Cut(rest, `"`)
		return name
	}
	require.Equal(t, calWeek, current(getPage(t, p, "/?view=calendar")))
	require.Contains(t, getPage(t, p, "/?view=month"), `data-keep="calendar.view=month"`)
	require.Equal(t, calWeek, current(getPage(t, p, "/?view=calendar")), "an address changes nothing by itself")
	require.Equal(t, http.StatusNoContent, keepChoice(t, p, calendarViewKey, calMonth).Code)
	require.Equal(t, calMonth, current(getPage(t, p, "/?view=calendar")))
	getPage(t, p, "/?view=day&date=2026-01-05")
	require.Equal(t, calMonth, current(getPage(t, p, "/?view=calendar")), "opening one day keeps the chosen view")
	require.Equal(t, calMonth, fake.snapshotPrefs()[calendarViewKey])
}

func TestDayWithoutNewSessionsSaysWhy(t *testing.T) {
	t.Parallel()
	day := time.Date(2026, 5, 19, 0, 0, 0, 0, time.Local)
	night := testFact("night", "github.com/a/x", day.Add(-time.Hour), 2*time.Hour, 0)
	w := newCalWork([]*fact{night}, nil, time.Time{})
	segs := w.segments(day, day.AddDate(0, 0, 1))["2026-05-19"]
	require.Equal(t, "overnight", startedLabel(en, nil, day, segs))

	child := testFact("child", "github.com/a/x", day.Add(time.Hour), time.Hour, 0)
	child.Parent = "elsewhere"
	segs = newCalWork([]*fact{child}, nil, time.Time{}).segments(day, day.AddDate(0, 0, 1))["2026-05-19"]
	require.Equal(t, "subagents only", startedLabel(en, nil, day, segs))
}
