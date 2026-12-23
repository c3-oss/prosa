package panel

import (
	"context"
	"fmt"
	"html"
	"html/template"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/pkg/session"
)

// newInsightsPanel serves atlasSessions, each with a model and a price, and
// records the reports the panel asks for.
func newInsightsPanel(t *testing.T) (*Panel, func() []*prosav1.GetReportRequest) {
	t.Helper()
	var (
		mu    sync.Mutex
		asked []*prosav1.GetReportRequest
	)
	usd := 2.5
	sessions := atlasSessions()
	for _, s := range sessions {
		s.Model = "claude-opus-4-5"
		s.Cost = &prosav1.CostSummary{Usd: &usd, Status: session.CostCalculated, PricedTokens: s.Usage.TotalTokens}
	}
	p := newPanelWithFakes(t, fakeSessionsService{
		listResponse: &prosav1.ListResponse{Sessions: sessions, TotalCount: int64(len(sessions))},
	}, fakeAnalyticsService{onReport: func(req *prosav1.GetReportRequest) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, req)
	}})
	return p, func() []*prosav1.GetReportRequest {
		mu.Lock()
		defer mu.Unlock()
		out := asked
		asked = nil
		return out
	}
}

// TestInsightsTopics opens every topic. A missing template key renders as
// nothing, so each figure and chart is named here.
func TestInsightsTopics(t *testing.T) {
	p, asked := newInsightsPanel(t)
	for _, tc := range []struct {
		path    string
		reports []string
		want    []string
	}{
		{"/insights", []string{"error_rates", "tools"}, []string{
			`class="topic topic-time" href="/insights/time?last=30d"`, `href="/insights/spend?last=30d"`,
			`href="/insights/models?last=30d"`, `href="/insights/tools?last=30d"`,
			`href="/insights/delegation?last=30d"`, `href="/insights/issues?last=30d"`,
			"About <b>$15.00</b>", "<b>Opus 4.5</b> ran every session.",
			"<b>Read</b> was the most used tool, with 10 calls.",
			"<b>50% of your sessions</b> mention an error, 3 in all.", `class="topic-picture mini-plot"`,
		}},
		{"/insights/time", nil, []string{
			">Punch card<", ">Hour of day<", `data-chart="hour-of-day"`, ">Busiest hour<", "punchcard-cell relief level-",
			">Outside 9 AM to 6 PM<", ">Weekend sessions<", ">Active days<", "1 of 31 days",
			">Session duration<", ">Median<", ">Average<", ">9 in 10 under<", ">Longest<",
		}},
		{"/insights/spend", nil, []string{
			">Estimated spend<", `data-chart="spend"`, "$15.00", ">Tokens<", `data-chart="tokens"`,
			">Read from cache<", ">Usage by agent<", ">Measured<", ">Cached<",
		}},
		{"/insights/models", []string{"usage_by_model"}, []string{
			">Model share<", "Share of sessions", `data-chart="model-share"`, ">Every model<",
			`class="table models-board"`, "models-row", ">Across the day<", `data-chart="day-models"`, "busiest model Opus 4.5",
		}},
		{"/insights/tools", []string{"session_kinds", "tools"}, []string{
			">Activity by agent<", `data-chart="activity-trend"`, ">Tools<", ">Session kinds<",
		}},
		{"/insights/delegation", nil, []string{
			">Share of tokens delegated<", `data-chart="delegation-trend"`, "in 1 session", ">Subagent spend<",
			">Sessions that used subagents<", ">Most in one session<", ">Fan-out<",
			">Top delegating sessions<", "/sessions?session=one\"", ">By parent agent<", "subagents-table",
		}},
		{"/insights/issues", []string{"error_rates"}, []string{
			"A guess from the text", ">Flagged by model<", "in all.", "flagged in the 30 days before",
			">Recent flagged sessions<", "/sessions?session=sess-1",
		}},
	} {
		asked()
		body := getPage(t, p, tc.path+"?last=30d")
		for _, want := range tc.want {
			require.Contains(t, body, want, tc.path)
		}
		require.Contains(t, body, `action="`+tc.path+`"`, "filters keep the topic")
		require.Equal(t, 1, strings.Count(body, `aria-current="page">`)-strings.Count(body, `aria-current="page">Insights`), tc.path)
		var names []string
		for _, req := range asked() {
			names = append(names, req.Report)
		}
		slices.Sort(names)
		require.Equal(t, tc.reports, names, "%s asks only for what it shows", tc.path)
	}
}

func TestChartsFollowTheShape(t *testing.T) {
	p, _ := newInsightsPanel(t)
	for shape, soft := range map[string]bool{shapeSharp: false, shapeRound: true} {
		p.cacheLook("owner@example.com", look{defaultLook.Theme, shape, ""})
		for _, page := range []string{"/insights", "/insights/spend"} {
			var paths strings.Builder
			for _, m := range regexp.MustCompile(`class="series [^"]*" d="([^"]*)"`).FindAllStringSubmatch(getPage(t, p, page), -1) {
				paths.WriteString(m[1])
			}
			require.NotEmpty(t, paths.String(), page)
			require.Equal(t, soft, strings.ContainsAny(paths.String(), "CA"), "%s in %s", page, shape)
		}
	}
}

func TestInsightsUnknownTopicIsNotFound(t *testing.T) {
	p, _ := newInsightsPanel(t)
	for path, want := range map[string]int{
		"/insights/": http.StatusOK, "/insights/nope": http.StatusNotFound, "/insights/time/more": http.StatusNotFound,
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(cookieFor(t, p, "owner@example.com"))
		rec := httptest.NewRecorder()
		p.mux.ServeHTTP(rec, req)
		require.Equal(t, want, rec.Code, path)
	}
}

func TestInsightsKeepsFilters(t *testing.T) {
	p, asked := newInsightsPanel(t)
	const query = "?last=7d&profile=default&agent=codex&agent=claude-code&project=acme%2Frocket&project=acme%2Fanvil"
	for _, path := range []string{"/insights", "/insights/tools", "/insights/models", "/insights/issues"} {
		asked()
		body := getPage(t, p, path+query)
		require.Contains(t, body, `name="profile" value="default" checked`, path)
		require.Contains(t, body, `name="project" value="acme/rocket" checked`, path)
		require.Contains(t, body, `href="/insights/spend?agent=codex&amp;agent=claude-code&amp;last=7d&amp;profile=default&amp;project=acme%2Frocket&amp;project=acme%2Fanvil"`, path)
		reports := asked()
		require.NotEmpty(t, reports, path)
		for _, req := range reports {
			require.Equal(t, []string{"codex", "claude-code"}, req.Agents, path)
			require.Equal(t, []string{"default"}, req.Profiles, path)
			if req.Report != "projects" {
				require.Equal(t, []string{"acme/rocket", "acme/anvil"}, req.ProjectMatches, path)
			}
		}
	}

	body := getPage(t, p, "/insights/spend?profile=missing")
	require.Contains(t, body, "No sessions match.")
	require.Contains(t, body, `name="profile" value="missing" checked`)
	require.Contains(t, getPage(t, p, "/insights/time?profile=missing"), "No sessions match.")
}

func TestWarmInsightsCoversEveryTopic(t *testing.T) {
	p, asked := newInsightsPanel(t)
	p.warmInsights(t.Context(), filterChoice{}, "30d")
	var names []string
	for _, req := range asked() {
		names = append(names, req.Report)
	}
	slices.Sort(names)
	require.Equal(t, []string{
		"error_rates", "session_kinds", "tools", "usage_by_model",
	}, names)
}

func TestReportsShareOneRequest(t *testing.T) {
	var asked atomic.Int32
	release := make(chan struct{})
	p := newPanelWithFakes(t, fakeSessionsService{}, fakeAnalyticsService{onReport: func(*prosav1.GetReportRequest) {
		asked.Add(1)
		<-release
	}})
	letGo := sync.OnceFunc(func() { close(release) })
	t.Cleanup(letGo)
	p.reports = &reportCache{}
	now := time.Now()
	req := dashboardReportRequest("tools", now.AddDate(-1, 0, 0), now, nil, nil, nil, nil)

	ctx, closePage := context.WithCancel(t.Context())
	errs := make(chan error, 3)
	ask := func(ctx context.Context) { _, err := p.report(ctx, req); errs <- err }
	go ask(ctx)
	require.Eventually(t, func() bool { return asked.Load() == 1 }, 5*time.Second, time.Millisecond)
	go ask(t.Context())
	go ask(t.Context())
	closePage()
	require.ErrorIs(t, <-errs, context.Canceled, "a closed page stops waiting")
	time.Sleep(50 * time.Millisecond) // the other two are waiting by now
	letGo()
	require.NoError(t, <-errs, "and leaves the request to the others")
	require.NoError(t, <-errs)
	_, err := p.report(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, int32(1), asked.Load())

	require.Equal(t, 12*time.Hour, staleAfter(req))
	req = dashboardReportRequest("tools", now.Add(-12*time.Hour), now, nil, nil, nil, nil)
	require.Equal(t, 15*time.Minute, staleAfter(req))
}

// A page that finds a stale report starts a new one. A page that finds it
// expired waits for the same request, so an older answer cannot come last.
func TestExpiredReportWaitsForTheRunningRefresh(t *testing.T) {
	var asked atomic.Int32
	release := make(chan struct{})
	p := newPanelWithFakes(t, fakeSessionsService{}, fakeAnalyticsService{onReport: func(*prosav1.GetReportRequest) {
		asked.Add(1)
		<-release
	}})
	letGo := sync.OnceFunc(func() { close(release) })
	t.Cleanup(letGo) // a failure below must not leave the server waiting
	now := time.Now()
	req := dashboardReportRequest("tools", now.Add(-12*time.Hour), now, nil, nil, nil, nil)
	old := &cachedReport{resp: &prosav1.GetReportResponse{Headers: []string{"old"}}, at: now.Add(-14 * time.Minute), stale: staleAfter(req)}
	p.reports = &reportCache{entries: map[string]*cachedReport{reportKey(req): old}}

	got, err := p.report(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, []string{"old"}, got.Headers)
	require.Eventually(t, func() bool { return asked.Load() == 1 }, 5*time.Second, time.Millisecond)

	p.reports.mu.Lock()
	p.reports.entries[reportKey(req)] = &cachedReport{resp: old.resp, at: now.Add(-16 * time.Minute), stale: old.stale}
	p.reports.mu.Unlock()
	// It takes no answer while the refresh is held.
	short, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err = p.report(short, req)
	require.ErrorIs(t, err, context.DeadlineExceeded)

	time.AfterFunc(20*time.Millisecond, letGo)
	got, err = p.report(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, []string{"TOOL", "USES", "SESSIONS"}, got.Headers)
	require.Equal(t, int32(1), asked.Load())
}

// The flagged counts of both windows are always of the same moment.
func TestComparedWindowsAreOneReport(t *testing.T) {
	t.Parallel()
	for last, compared := range map[string]bool{"12h": true, "30d": true, "all": false} {
		win, err := newInsightsWindow(last, time.Now())
		require.NoError(t, err)
		var out insightsReports
		specs := out.specs(filterChoice{}, win, topicIssues)
		require.Len(t, specs, 1)
		req := specs[0].req
		require.Equal(t, compared, req.CompareSince != nil, last)
		if compared {
			require.Equal(t, req.Until.AsTime().Sub(req.Since.AsTime()), req.Since.AsTime().Sub(req.CompareSince.AsTime()))
		}
		alone := proto.Clone(req).(*prosav1.GetReportRequest)
		alone.CompareSince = nil
		require.Equal(t, compared, reportKey(req) != reportKey(alone))
	}
}

func TestReportKeysTellWindowsApart(t *testing.T) {
	t.Parallel()
	now := time.Now()
	key := func(from, to time.Duration) string {
		return reportKey(dashboardReportRequest("error_rates", now.Add(-from), now.Add(-to), nil, nil, nil, nil))
	}
	day := 24 * time.Hour
	seen := map[string]bool{}
	for _, w := range [][2]time.Duration{{time.Hour, 0}, {2 * time.Hour, time.Hour}, {2 * time.Hour, 0}, {4 * time.Hour, 2 * time.Hour}, {30 * day, 0}, {60 * day, 30 * day}, {48 * time.Hour, 0}, {49 * time.Hour, 0}, {50 * time.Hour, 0}} {
		seen[key(w[0], w[1])] = true
	}
	require.Len(t, seen, 9)
	require.Equal(t, key(30*day, 0), key(30*day+time.Minute, time.Minute), "a long window keeps its key as the clock moves")
}

func TestReportKeysTellFiltersApart(t *testing.T) {
	t.Parallel()
	now := time.Now()
	key := func(agent, project string) string {
		return reportKey(dashboardReportRequest("tools", now.Add(-time.Hour), now, []string{agent}, []string{project}, nil, nil))
	}
	require.NotEqual(t, key("codex", "team|repo"), key("codex|team", "repo"))
	require.NotEqual(t, key("codex", `team" "repo`), key(`codex" "team`, "repo"))
}

func TestReportCacheKeepsTheLatest(t *testing.T) {
	t.Parallel()
	c := &reportCache{}
	now := time.Now()
	for i := range reportsKept + 10 {
		c.put(strconv.Itoa(i), &cachedReport{at: now.Add(time.Duration(i) * time.Second)})
	}
	require.Len(t, c.entries, reportsKept)
	require.NotContains(t, c.entries, "9")
	require.Contains(t, c.entries, "10")
}

// Sessions without a project have their tools counted too.
func TestNoProjectPageAsksForItsTools(t *testing.T) {
	var asked []*prosav1.GetReportRequest
	var mu sync.Mutex
	at := timestamppb.New(time.Now().Add(-time.Hour))
	p := newPanelWithFakes(t, fakeSessionsService{listResponse: &prosav1.ListResponse{
		Sessions: []*prosav1.Session{{Id: "loose", Agent: "codex", FirstPrompt: "loose", StartedAt: at, LastActivityAt: at}}, TotalCount: 1,
	}}, fakeAnalyticsService{onReport: func(req *prosav1.GetReportRequest) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, req)
	}})
	require.Contains(t, getPage(t, p, "/projects/no-project"), ">Read<")
	require.Len(t, asked, 1)
	require.Equal(t, []string{""}, asked[0].Projects)
}

// The report and the index are read at different moments, so the report brings
// the counts its rates divide by.
func TestErrorRateComesFromOneReport(t *testing.T) {
	facts := []*fact{modelFact("known", "m", time.Now().Add(-time.Hour))}
	s := &insightsScope{l: en, insightsWindow: insightsWindow{last: "12h"}, facts: facts, total: sumFacts(facts), pick: func(_, _ time.Time) []*fact { return nil }}
	s.reports.errors = &prosav1.GetReportResponse{Rows: []*prosav1.AnalyticsRow{
		aRow("m", "2", "3", "8", `[["2026-05-20T10:00:00Z", "codex", "acme/rocket", "a"], ["2026-05-18T10:00:00Z", "codex", "acme/rocket", "c"]]`),
		aRow("n", "1", "1", "8", `[["2026-05-19T10:00:00Z", "codex", "acme/rocket", "b"]]`), aRow("clean", "0", "4", "8", "[]"),
	}}
	v := s.issuesTopic()
	require.Equal(t, []string{"38%", "67%"}, []string{v.Rate, v.Models[0].Rate})
	require.Len(t, v.Models, 2)
	require.Equal(t, []string{"a", "b", "c"}, []string{v.Recent[0].ID, v.Recent[1].ID, v.Recent[2].ID}, "the latest of every model")

	s.facts = append(facts, modelFact("later", "m", time.Now()))
	s.reports.errors = &prosav1.GetReportResponse{Rows: []*prosav1.AnalyticsRow{aRow("m", "0", "1", "1", "[]")}}
	v = s.issuesTopic()
	require.Equal(t, "0%", v.Rate)
	require.Empty(t, v.Models)
}

// A session may leave the selection while its report is kept.
func TestFlaggedSessionsStayAsCounted(t *testing.T) {
	setNow(t, calTime("2026-05-20", "18:00"))
	server := &fakeServer{}
	p := newPanelWithFakes(t, server, fakeAnalyticsService{reports: map[string]*prosav1.GetReportResponse{
		"error_rates": {Rows: []*prosav1.AnalyticsRow{
			aRow("m", "2", "2", "2", `[["2026-05-20T10:00:00Z", "codex", "acme/rocket", "moved"], ["2026-05-20T09:00:00Z", "codex", "acme/rocket", "stays"]]`),
		}},
	}})
	server.push("stays", "", testRocket, calTime("2026-05-20", "09:00"), 1)
	server.push("moved", "", testAnvil, calTime("2026-05-20", "10:00"), 1)
	body := getPage(t, p, "/insights/issues?last=7d&project=rocket")
	require.Contains(t, body, "session=moved")
	require.Contains(t, body, "stays prompt")
	require.NotContains(t, body, "moved prompt")
	require.Contains(t, getPage(t, p, "/insights/issues?last=7d"), "moved prompt")
}

// Pushes after the report do not change which sessions are the latest there, nor
// their order.
func TestFlaggedSessionsKeepTheOrderOfTheReport(t *testing.T) {
	setNow(t, calTime("2026-05-20", "18:00"))
	server := &fakeServer{}
	var latest []string
	for i := range 10 {
		id, at := fmt.Sprintf("s%d", i), calTime("2026-05-20", "12:00").Add(-time.Duration(i)*time.Hour)
		latest = append(latest, fmt.Sprintf(`[%q, "codex", "acme/rocket", %q]`, at.Format(time.RFC3339), id))
		if i == 0 {
			at = at.AddDate(0, 0, -2) // now the oldest
		}
		if i == 9 {
			at = calTime("2026-05-20", "17:00") // now the latest
		}
		server.push(id, "", testRocket, at, 1)
	}
	p := newPanelWithFakes(t, server, fakeAnalyticsService{reports: map[string]*prosav1.GetReportResponse{
		"error_rates": {Rows: []*prosav1.AnalyticsRow{aRow("m", "11", "20", "20", "["+strings.Join(latest, ",")+"]")}},
	}})
	body := getPage(t, p, "/insights/issues?last=7d")
	var listed []string
	for _, m := range regexp.MustCompile(`href="/sessions\?session=(s\d)"`).FindAllStringSubmatch(body, -1) {
		listed = append(listed, m[1])
	}
	require.Equal(t, []string{"s0", "s1", "s2", "s3", "s4", "s5", "s6", "s7"}, listed)
	require.Contains(t, body, "s0 prompt")
	require.Contains(t, body, dayTime(en, calTime("2026-05-20", "12:00")))
	require.NotContains(t, body, dayTime(en, calTime("2026-05-18", "12:00")))
}

// A session without a main model is part of every share.
func TestSessionsWithoutAModelStayInTheShares(t *testing.T) {
	at := time.Now().Add(-time.Hour)
	facts := []*fact{modelFact("a", "gpt-5.5", at), modelFact("b", "", at), modelFact("c", "gpt-5.5", at), modelFact("d", "gpt-5.5", at)}
	text, bars := summaryModels(en, facts)
	require.Equal(t, "GPT-5.5 ran 75% of your sessions, ahead of Unknown model with 25%.", plain(text))
	require.Equal(t, "25%", bars[1].Value)
	board := buildModelBoard(en, facts, []*prosav1.AnalyticsRow{aRow("(none)", "1", "9", "", "", "", ""), aRow("gpt-5.5", "3", "90", "", "", "", "")})
	require.Len(t, board, 2)
	require.Equal(t, []string{"Unknown model", "1", "9"}, []string{board[1].Model, board[1].Sessions, board[1].Tokens})
}

func plain(text template.HTML) string {
	return html.UnescapeString(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(string(text), ""))
}

func TestSentencesNameTheFinding(t *testing.T) {
	t.Parallel()
	var grid punchcardGrid
	require.Equal(t, "No sessions in this window.", plain(timeSentence(en, grid)))
	grid[time.Tuesday][23] = 2
	require.Equal(t, "2 sessions in this window, on Tuesday.", plain(timeSentence(en, grid)))
	grid[time.Tuesday][1], grid[time.Friday][12] = 30, 28
	require.Equal(t, "More than half of your sessions start between 10 PM and 2 AM. The busiest weekday is Tuesday.", plain(timeSentence(en, grid)))

	usd := 700.0
	total := &tally{Sessions: 9, Tokens: 2_500_000_000}
	require.Equal(t, "2.5 billion tokens, with no known price.", plain(spendSentence(en, total, nil)))
	total.Cost.USD = &usd
	days := map[string]float64{"2026-03-01": 50, "2026-03-02": 50, "2026-03-03": 50, "2026-03-04": 500}
	require.Equal(t, "About $700 for 2.5 billion tokens.", plain(spendSentence(en, total, days)), "four days are too few")
	days["2026-03-05"] = 50
	require.Contains(t, plain(spendSentence(en, total, days)), "March 4")
	require.Contains(t, plain(spendSentence(en, total, days)), "cost the most, $500, 10 times a typical day.")

	days["2026-03-04"] = 5000
	require.True(t, strings.HasSuffix(plain(spendSentence(en, total, days)), "cost the most, $5,000."))

	models := []modelUse{{"A", 60, 1}, {"B", 40, 9}}
	require.Equal(t, "A ran 60% of your sessions. B cost the most, 90% of the spend.", plain(modelSentence(en, models)))
	models[0].Spend = 31
	require.Equal(t, "A ran 60% of your sessions and took 78% of the spend.", plain(modelSentence(en, models)))
	models[0].Spend, models[1].Spend = 0, 0
	require.Equal(t, "A and B each ran 50% of your sessions.", plain(modelSentence(en, []modelUse{{"A", 1, 0}, {"B", 1, 0}})))
	require.Equal(t, "A ran 60% of your sessions, ahead of B with 40%.", plain(modelSentence(en, models)))

	same := []*fact{{Model: "claude-haiku-4-5"}, {Model: "claude-haiku-4-5"}, {Model: "claude-haiku-4-5-20251001"}}
	require.Equal(t, []modelUse{{"Haiku 4.5", 3, 10}}, modelUses(en, same, map[string]float64{"claude-haiku-4-5": 1, "claude-haiku-4-5-20251001": 9}))
	require.Equal(t, "Nearly all of your sessions", shareWords(en, .999))
	require.Equal(t, "All of your sessions", shareWords(en, 1))

	require.Equal(t, "Subagents used 68% of your tokens in 9 sessions, up from 40% in the 30 days before.", plain(delegationSentence(en, 9, .68, .4, "30d")))
	require.Equal(t, "Subagents used 68% of your tokens in 9 sessions.", plain(delegationSentence(en, 9, .68, .66, "30d")))
	require.Equal(t, "Subagents used 68% of your tokens in 1 session.", plain(delegationSentence(en, 1, .68, -1, "all")))
	require.Equal(t, "Subagents ran 9 sessions.", plain(delegationSentence(en, 9, 0, 0, "30d")))
}

func insightsFacts(now time.Time) []*fact {
	priced, unpriced := 1.25, session.CostSummary{Status: session.CostUnavailable, UnpricedTokens: 100}
	mk := func(id string, daysAgo int, tokens int64, parent string, cost session.CostSummary) *fact {
		f := testFact(id, "github.com/a/x", now.AddDate(0, 0, -daysAgo), time.Hour, tokens)
		f.Parent, f.Cost, f.Model = parent, cost, "model-"+id[:1]
		return f
	}
	return []*fact{ // newest first
		mk("b2", 1, 100, "b1", unpriced),
		mk("b1", 1, 900, "", session.CostSummary{USD: &priced, Status: session.CostCalculated, PricedTokens: 900}),
		mk("a1", 3, 500, "a0", session.CostSummary{USD: &priced, Status: session.CostCalculated, PricedTokens: 500}),
	}
}

func TestTopicsKeepCostCoverage(t *testing.T) {
	t.Parallel()
	now := time.Now()
	w, err := newInsightsWindow("7d", now)
	require.NoError(t, err)
	facts := insightsFacts(now)
	s := &insightsScope{l: en, insightsWindow: w, facts: facts, total: sumFacts(facts), before: &tally{}, held: newSessionList(facts)}

	spend := s.spendTopic()
	require.Equal(t, []string{"$2.50", "$2.50 (partial)"}, []string{spend.SpendTotal, spend.SpendFull})
	require.Equal(t, "100", spend.Unpriced)
	require.Equal(t, 1500.0, sum(spend.Tokens.Datasets[0].Values))
	require.InDelta(t, 2.5, sum(spend.Spend.Datasets[0].Values), 1e-9)
	require.Len(t, spend.Agents, 1)
	require.Equal(t, "$2.50 (partial)", spend.Agents[0].CostFull)
	require.Nil(t, spend.SpendDelta)

	delegation := s.delegationTopic()
	require.Equal(t, []string{"$1.25", "$1.25 (partial)"}, []string{delegation.Spend, delegation.SpendFull})
	require.Equal(t, "40%", delegation.Share) // 600 of 1500 tokens
	require.Equal(t, int64(2), delegation.Children)
	require.Equal(t, []float64{0, 0, 0, 0, 100, 0, 10, 0}, delegation.Trend.Datasets[0].Values)
}

func TestIndexRowsMatchTheReports(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 5, 20, 15, 0, 0, 0, time.Local) // a Wednesday
	facts := insightsFacts(now)
	facts[2].Agent = "claude-code"

	rows := dayRows(facts, now.AddDate(0, 0, -4), now)
	var got [][]string
	for _, r := range rows {
		got = append(got, r.Values)
	}
	require.Equal(t, [][]string{
		{"2026-05-16", "", "0"},
		{"2026-05-17", "claude-code", "1"},
		{"2026-05-18", "", "0"},
		{"2026-05-19", "codex", "2"},
		{"2026-05-20", "", "0"},
	}, got)

	_, grid := buildPunchcardTZ(en, slotRows(facts), 0)
	require.Equal(t, int64(2), grid[time.Tuesday][15])
	require.Equal(t, []string{"15", "3"}, hourRows(grid)[15].Values)
}

func TestFlaggedModelsShowTheirRate(t *testing.T) {
	t.Parallel()
	rows := []*prosav1.AnalyticsRow{aRow("model-b", "1", "2", "4802"), aRow("busy", "1200", "4800", "4802")}
	got := flaggedModels(en, rows, 8)
	require.Equal(t, []string{"1,200", "25%"}, []string{got[0].Value, got[0].Rate})
	require.Equal(t, []string{"1", "50%"}, []string{got[1].Value, got[1].Rate})
}

func TestALegendNamesTheSeriesOfItsChart(t *testing.T) {
	p := newAtlasPanel(t, nil)
	item := regexp.MustCompile(`<li data-series="(\d+)"><(?:button[^>]*><)?span class="swatch ([^"]*)"`)
	path := regexp.MustCompile(`<path data-series="(\d+)" class="series ([^"]*)"`)
	for _, page := range []string{"/insights/models?last=30d", "/insights/tools?last=30d", "/projects?last=30d", "/profiles?last=30d"} {
		body := getPage(t, p, page)
		drawn := map[string]string{}
		for _, m := range path.FindAllStringSubmatch(body, -1) {
			if _, ok := drawn[m[1]]; !ok {
				drawn[m[1]] = m[2]
			}
		}
		items := item.FindAllStringSubmatch(body, -1)
		require.NotEmpty(t, items, page)
		for _, m := range items {
			require.Equal(t, drawn[m[1]], m[2], page)
		}
	}
}

func TestTablesSortByTheExactAmount(t *testing.T) {
	sessions := atlasSessions()
	sessions[0].Usage.TotalTokens, sessions[2].Usage.TotalTokens = 1_000_001, 1_000_004
	body := getPage(t, newPanelWithFakeSessions(t, fakeSessionsService{
		listResponse: &prosav1.ListResponse{Sessions: sessions, TotalCount: int64(len(sessions))},
	}), "/profiles?last=30d")
	rows := regexp.MustCompile(`data-worth="(100000\d)"><i[^>]*></i><span>([^<]*)</span>`).FindAllStringSubmatch(body, -1)
	require.Len(t, rows, 2)
	require.Equal(t, rows[0][2], rows[1][2], "they read the same")
	require.Equal(t, []string{"1000004", "1000001"}, []string{rows[0][1], rows[1][1]})
	require.Contains(t, body, `data-worth="" title="n/a"`, "no price is not zero")
}
