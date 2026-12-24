package panel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestProjectsDrawsTheMapAndTheList(t *testing.T) {
	var requests []*prosav1.ListRequest
	p := newAtlasPanel(t, func(req *prosav1.ListRequest) { requests = append(requests, req) })

	body := getPage(t, p, "/projects")
	for _, want := range []string{
		"3 projects in 3 regions", `href="/projects/acme/rocket?last=30d"`, `href="/projects/~/Projects/alpha?last=30d"`,
		`>acme<`, `>~/Projects<`, `>No project<`, `data-chart="regions"`, "5 started by you, 1 subagent",
		"Show true areas", "?by=tokens", "region=acme", `<html lang="en-US" data-theme="atlas" data-shape="sharp">`,
		`href="/sessions?last=30d&amp;place=acme%2Frocket"`, `href="https://github.com/acme/rocket"`,
	} {
		require.Contains(t, body, want)
	}
	require.Len(t, requests, 2, "the list, and what changed meanwhile")
	require.Equal(t, int32(sessionsListBatch), requests[0].Limit)

	require.Contains(t, getPage(t, p, "/projects?by=tokens"), `data-by="tokens"`)
	require.Contains(t, getPage(t, p, "/projects?sort=hours"), `data-by="hours"`, "an old sort link still works")

	body = getPage(t, p, "/projects?region=acme&sort=name")
	require.Contains(t, body, "acme holds 67% of your sessions, in 2 projects")
	require.NotContains(t, body, `href="/projects/~/Projects/alpha`)
	require.Less(t, strings.Index(body, `data-find="acme anvil"`), strings.Index(body, `data-find="acme rocket"`))
	require.Len(t, requests, 2, "zooming and switching the measure reuse the loaded index")
}

// The head says which column sorts the list, and which way.
func TestProjectHeadsPointTheWayTheyAreSorted(t *testing.T) {
	p := newAtlasPanel(t, nil)
	down, up := `<path d="M6 2v7.5`, `<path d="M6 10V2.5`
	for query, want := range map[string]struct{ label, sorted, arrow string }{
		"":           {"Sessions", "descending", down},
		"?by=hours":  {"Hours", "descending", down},
		"?sort=last": {"Last active", "descending", down},
		"?sort=name": {"Project", "ascending", up},
	} {
		heads := regexp.MustCompile(`<span class="[^"]*" role="columnheader" aria-sort="(\w+)"><a [^>]*>([^<]*)(<svg.*?</svg>)?</a>`).FindAllStringSubmatch(getPage(t, p, "/projects"+query), -1)
		require.Len(t, heads, 1, query)
		require.Equal(t, want.sorted, heads[0][1], query)
		require.Equal(t, want.label, heads[0][2], query)
		require.Contains(t, heads[0][3], want.arrow, query)
	}
}

func TestPlacePage(t *testing.T) {
	p := newAtlasPanel(t, nil)

	body := getPage(t, p, "/projects/acme/rocket")
	for _, want := range []string{
		"<h1>rocket</h1>", `href="https://github.com/acme/rocket"`, "prompt one", "prompt two",
		`place=acme%2Frocket`, "Claude Code", "Codex", `data-chart="place-activity"`, `action="/projects/acme/rocket"`,
	} {
		require.Contains(t, body, want)
	}
	require.NotContains(t, body, "prompt three")

	body = getPage(t, p, "/projects/acme/rocket?agent=claude-code")
	require.Contains(t, body, "prompt two")
	require.NotContains(t, body, "prompt one<")

	require.Contains(t, getPage(t, p, "/projects/~/Projects/alpha/web"), "prompt four")
	require.Contains(t, getPage(t, p, "/projects/acme/unseen"), "unseen")

	req := httptest.NewRequest(http.MethodGet, "/projects/", nil)
	req.AddCookie(cookieFor(t, p, "owner@example.com"))
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	require.Equal(t, "/projects", rec.Header().Get("Location"))
}

func TestOddPlacesHaveTheirOwnPage(t *testing.T) {
	at := timestamppb.New(yesterdayNoon())
	mk := func(id, remote, path string) *prosav1.Session {
		return &prosav1.Session{Id: id, Agent: "codex", ProjectRemote: remote, ProjectPath: path, FirstPrompt: "prompt " + id, StartedAt: at, LastActivityAt: at}
	}
	sessions := []*prosav1.Session{
		mk("repo", "git@github.com:acme/rocket.git", ""), mk("folder", "", "/acme/rocket"),
		mk("tilde", "", "/~"), mk("web", "", "/Users/someone/Projects/alpha/web"), mk("api", "", "/Users/someone/Projects/alpha/api"),
	}
	p := newPanelWithFakeSessions(t, fakeSessionsService{listResponse: &prosav1.ListResponse{Sessions: sessions, TotalCount: int64(len(sessions))}})

	body := getPage(t, p, "/projects?sort=last")
	require.Contains(t, body, `href="/projects/acme/rocket?`)
	require.Contains(t, body, `href="/projects/-/acme/rocket?`)

	for target, want := range map[string][2]string{
		"/projects/acme/rocket":          {"prompt repo", "prompt folder"},
		"/projects/-/acme/rocket":        {"prompt folder", "prompt repo"},
		"/projects/-/acme":               {"prompt folder", "prompt repo"},
		"/projects/~":                    {"prompt tilde", "prompt repo"},
		"/projects/acme":                 {"acme", "prompt repo"},
		"/projects/-":                    {"prompt folder", "prompt repo"},
		"/projects/~/Projects/alpha/web": {"prompt web", "prompt api"},
	} {
		body := getPage(t, p, target)
		require.Contains(t, body, want[0], target)
		require.NotContains(t, body, want[1], target)
	}
	body = getPage(t, p, "/projects/~/Projects/alpha/web?agent=codex")
	require.Contains(t, body, `href="/projects/~/Projects/alpha/web" title="Remove this filter"`, "dropping a filter stays in the folder")
}

func TestFolderToolsLeaveRepositoriesOut(t *testing.T) {
	at := timestamppb.New(yesterdayNoon())
	path := "/Users/someone/Projects/demo"
	sessions := []*prosav1.Session{
		{Id: "before", Agent: "codex", ProjectPath: path, StartedAt: at, LastActivityAt: at},
		{Id: "after", Agent: "codex", ProjectPath: path, ProjectRemote: "git@github.com:acme/demo.git", StartedAt: at, LastActivityAt: at},
	}
	p := newPanelWithFakes(t, fakeSessionsService{listResponse: &prosav1.ListResponse{Sessions: sessions, TotalCount: 2}}, toolsByScope(func(req *prosav1.GetReportRequest) string {
		return map[string]string{path: "3", "git@github.com:acme/demo.git": "7"}[strings.Join(req.Projects, ",")]
	}))
	require.Regexp(t, `>Read<.*\n?.*>3<`, getPage(t, p, "/projects/~/Projects/demo"))
	require.Regexp(t, `>Read<.*\n?.*>7<`, getPage(t, p, "/projects/acme/demo"))
}

type toolsByScope func(*prosav1.GetReportRequest) string

func (f toolsByScope) GetReport(_ context.Context, req *connect.Request[prosav1.GetReportRequest]) (*connect.Response[prosav1.GetReportResponse], error) {
	return connect.NewResponse(&prosav1.GetReportResponse{Rows: []*prosav1.AnalyticsRow{aRow("Read", f(req.Msg), "1")}}), nil
}

func TestProjectsIndex(t *testing.T) {
	p := newAtlasPanel(t, nil)
	body := getPage(t, p, "/projects")
	rocket, anvil := strings.Index(body, `href="/projects/acme/rocket`), strings.Index(body, `href="/projects/acme/anvil`)
	require.Positive(t, rocket)
	require.Positive(t, anvil)
	require.Less(t, rocket, anvil, "busiest first")
	require.Contains(t, body, `href="https://github.com/acme/rocket"`)
}

func TestHeadlinesFollowTheMeasure(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(-time.Hour)
	facts := []*fact{
		testFact("1", "github.com/a/big", at, time.Minute, 10),
		testFact("2", "github.com/a/big", at, time.Minute, 10),
		testFact("3", "github.com/a/big", at, time.Minute, 10),
		testFact("4", "github.com/b/heavy", at, time.Minute, 900),
		testFact("5", "", at, time.Minute, 1),
	}
	line := func(measure string, facts []*fact) string {
		places, _ := sumPlaces(facts, measure)
		return homeHeadline(en, windowPhrase(en, "30d"), measure, places, sumFacts(facts))
	}
	require.Equal(t, "In the last 30 days, 60% of your sessions were in big, then heavy", line(measureSessions, facts))
	require.Contains(t, line(measureTokens, facts), "of your tokens were in heavy, then big")
	require.Equal(t, "In the last 30 days you worked on big", line(measureSessions, facts[:3]))
	require.Equal(t, "In the last 30 days you worked outside of any project", line(measureSessions, facts[4:]))
	require.Equal(t, "No work recorded in this window", line(measureSessions, nil))

	places, regions := sumPlaces(facts, measureSessions)
	require.Equal(t, "a holds 60% of your sessions, in 1 project",
		projectsHeadline(en, measureSessions, places, regions, sumFacts(facts), "a", regions[0].Places, &regions[0].tally))
	require.Equal(t, "2 projects in 3 regions", projectsHeadline(en, measureSessions, places, regions, sumFacts(facts), "", nil, nil))
}
