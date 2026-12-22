package panel

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

func TestProjectsDrawsTheMapAndTheList(t *testing.T) {
	var requests []*prosav1.ListRequest
	p := newAtlasPanel(t, func(req *prosav1.ListRequest) { requests = append(requests, req) })

	body := getPage(t, p, "/projects")
	for _, want := range []string{
		"3 projects in 3 regions", `href="/projects/acme/rocket?last=30d"`, `href="/projects/~/Projects/alpha?last=30d"`,
		`>acme<`, `>~/Projects<`, `>No project<`, `data-chart="regions"`, "5 started by you, 1 subagent",
		"Show true areas", "?by=tokens", "region=acme", `<html lang="en" data-theme="atlas" data-shape="sharp">`,
		`href="/sessions?last=30d&amp;place=acme%2Frocket"`, `href="https://github.com/acme/rocket"`,
	} {
		require.Contains(t, body, want)
	}
	require.Len(t, requests, 1)
	require.Equal(t, int32(sessionsListBatch), requests[0].Limit)

	require.Contains(t, getPage(t, p, "/projects?by=tokens"), `data-by="tokens"`)
	require.Contains(t, getPage(t, p, "/projects?sort=hours"), `data-by="hours"`, "an old sort link still works")

	body = getPage(t, p, "/projects?region=acme&sort=name")
	require.Contains(t, body, "acme holds 67% of your sessions, in 2 projects")
	require.NotContains(t, body, `href="/projects/~/Projects/alpha`)
	require.Less(t, strings.Index(body, `data-find="acme anvil"`), strings.Index(body, `data-find="acme rocket"`))
	require.Len(t, requests, 1, "zooming and switching the measure reuse the loaded index")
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
		return homeHeadline("30d", measure, places, sumFacts(facts))
	}
	require.Equal(t, "In the last 30 days, 60% of your sessions were in big, then heavy", line(measureSessions, facts))
	require.Contains(t, line(measureTokens, facts), "of your tokens were in heavy, then big")
	require.Equal(t, "In the last 30 days you worked on big", line(measureSessions, facts[:3]))
	require.Equal(t, "No work recorded in this window", line(measureSessions, facts[4:]))

	places, regions := sumPlaces(facts, measureSessions)
	require.Equal(t, "a holds 60% of your sessions, in 1 project",
		projectsHeadline(measureSessions, places, regions, sumFacts(facts), "a", regions[0].Places, &regions[0].tally))
	require.Equal(t, "2 projects in 3 regions", projectsHeadline(measureSessions, places, regions, sumFacts(facts), "", nil, nil))
}
