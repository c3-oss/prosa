package store

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/c3-oss/prosa/pkg/session"
)

func openAnalyticsTestStore(t *testing.T) (context.Context, *Store) {
	t.Helper()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "store.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return ctx, s
}

// wideAnalyticsFilter spans the whole seed window so the time bounds never
// drop a row — the tests assert on the grouping, not the window.
func wideAnalyticsFilter() SessionFilter {
	return SessionFilter{
		Since: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Until: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
	}
}

func seedAnalyticsSession(t *testing.T, ctx context.Context, s *Store, id, model string, started time.Time, usage *session.TokenUsage, turns []session.Turn) {
	t.Helper()
	m := model
	require.NoError(t, s.UpsertSession(ctx, session.Session{
		ID:             id,
		Agent:          "claude-code",
		DeviceID:       "local",
		Model:          &m,
		StartedAt:      started,
		LastActivityAt: started.Add(time.Minute),
		RawPath:        "/tmp/" + id + ".jsonl",
		RawHash:        "h-" + id,
	}, nil))
	if usage != nil {
		// UpsertSession persists usage only when set on the session; re-upsert
		// with the usage attached keeps the helper's signature explicit.
		require.NoError(t, s.UpsertSession(ctx, session.Session{
			ID:             id,
			Agent:          "claude-code",
			DeviceID:       "local",
			Model:          &m,
			StartedAt:      started,
			LastActivityAt: started.Add(time.Minute),
			RawPath:        "/tmp/" + id + ".jsonl",
			RawHash:        "h-" + id,
			Usage:          usage,
		}, nil))
	}
	if len(turns) > 0 {
		require.NoError(t, s.InsertTurns(ctx, id, turns))
	}
}

func TestAnalyticsSubagents(t *testing.T) {
	t.Parallel()
	ctx, s := openAnalyticsTestStore(t)
	started := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	seed := func(id, agent, profile string, at time.Time, parent *string) {
		t.Helper()
		require.NoError(t, s.UpsertSession(ctx, session.Session{
			ID:              id,
			Agent:           agent,
			DeviceID:        "local",
			Profile:         profile,
			StartedAt:       at,
			LastActivityAt:  at.Add(time.Minute),
			RawPath:         "/tmp/" + id + ".jsonl",
			RawHash:         "h-" + id,
			ParentSessionID: parent,
		}, nil))
	}
	p1, p2 := "p1", "p2"
	seed("p1", "claude-code", "default", started, nil)
	seed("c1", "claude-code", "default", started.Add(5*time.Minute), &p1)
	seed("c2", "claude-code", "work", started.Add(10*time.Minute), &p1)
	seed("p2", "codex", "default", started.Add(time.Hour), nil)
	seed("c3", "codex", "default", started.Add(time.Hour+5*time.Minute), &p2)
	// Outside the window: must not count toward p1's fan-out.
	seed("c4", "claude-code", "default", time.Date(2026, 2, 5, 10, 0, 0, 0, time.UTC), &p1)

	r, err := s.AnalyticsSubagents(ctx, wideAnalyticsFilter())
	require.NoError(t, err)
	require.Equal(t, []string{"AGENT", "PARENTS", "CHILDREN", "MAX_FANOUT"}, r.Headers)
	require.Len(t, r.Rows, 2)
	require.Equal(t, []any{"claude-code", "1", "2", "2"}, r.Rows[0].Values)
	require.Equal(t, []any{"codex", "1", "1", "1"}, r.Rows[1].Values)

	// The profile filter applies to the children, not the parents.
	work := "work"
	f := wideAnalyticsFilter()
	f.Profile = &work
	r, err = s.AnalyticsSubagents(ctx, f)
	require.NoError(t, err)
	require.Len(t, r.Rows, 1)
	require.Equal(t, []any{"claude-code", "1", "1", "1"}, r.Rows[0].Values)
}

func TestAnalyticsHours(t *testing.T) {
	t.Parallel()
	ctx, s := openAnalyticsTestStore(t)
	at := func(h int) time.Time { return time.Date(2026, 1, 5, h, 30, 0, 0, time.UTC) }
	seedAnalyticsSession(t, ctx, s, "h1", "claude-opus-4-5", at(9), nil, nil)
	seedAnalyticsSession(t, ctx, s, "h2", "claude-opus-4-5", at(9), nil, nil)
	seedAnalyticsSession(t, ctx, s, "h3", "claude-opus-4-5", at(14), nil, nil)

	r, err := s.AnalyticsHours(ctx, wideAnalyticsFilter())
	require.NoError(t, err)
	require.Equal(t, []string{"HOUR", "SESSIONS"}, r.Headers)

	got := map[string]string{}
	for _, row := range r.Rows {
		got[row.Values[0].(string)] = row.Values[1].(string)
	}
	require.Equal(t, "2", got["09"])
	require.Equal(t, "1", got["14"])
}

func TestAnalyticsProjectsIsNotCappedBeforePanelRollup(t *testing.T) {
	t.Parallel()
	ctx, s := openAnalyticsTestStore(t)
	started := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 31; i++ {
		project := fmt.Sprintf("/tmp/proj-%02d", i)
		model := "claude-sonnet-4-6"
		require.NoError(t, s.UpsertSession(ctx, session.Session{
			ID:             fmt.Sprintf("p-%02d", i),
			Agent:          "claude-code",
			DeviceID:       "local",
			ProjectPath:    &project,
			Model:          &model,
			StartedAt:      started.Add(time.Duration(i) * time.Minute),
			LastActivityAt: started.Add(time.Duration(i)*time.Minute + time.Second),
			RawPath:        fmt.Sprintf("/tmp/p-%02d.jsonl", i),
			RawHash:        fmt.Sprintf("hp-%02d", i),
		}, nil))
	}

	r, err := s.AnalyticsProjects(ctx, wideAnalyticsFilter())
	require.NoError(t, err)
	require.Equal(t, []string{"PROJECT", "AGENT", "SESSIONS"}, r.Headers)
	require.Len(t, r.Rows, 31)
}

func TestAnalyticsProjectMatchSpansPathRemoteMarker(t *testing.T) {
	t.Parallel()
	ctx, s := openAnalyticsTestStore(t)
	started := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	seed := func(id, path string, remote, marker *string) {
		t.Helper()
		model := "claude-sonnet-4-6"
		require.NoError(t, s.UpsertSession(ctx, session.Session{
			ID:             id,
			Agent:          "claude-code",
			DeviceID:       "local",
			ProjectPath:    &path,
			ProjectRemote:  remote,
			ProjectMarker:  marker,
			Model:          &model,
			StartedAt:      started,
			LastActivityAt: started.Add(time.Minute),
			RawPath:        "/tmp/" + id + ".jsonl",
			RawHash:        "h-" + id,
		}, nil))
	}
	seed("path", "/tmp/movaincentivo-path", nil, nil)
	seed("remote", "/tmp/alpha", ptrStr("git@github.com:movaincentivo/iac.git"), nil)
	seed("marker", "/tmp/beta", nil, ptrStr("movaincentivo-monorepo"))
	seed("miss", "/tmp/gamma", ptrStr("git@github.com:c3-oss/prosa.git"), nil)

	f := wideAnalyticsFilter()
	f.ProjectMatch = ptrStr("movaincentivo")
	r, err := s.AnalyticsSessions(ctx, f)
	require.NoError(t, err)
	require.Equal(t, []string{"AGENT", "SESSIONS", "TURNS"}, r.Headers)
	require.Len(t, r.Rows, 1)
	require.Equal(t, []any{"claude-code", "3", "0"}, r.Rows[0].Values)

	turns := []session.Turn{{Role: "user", Content: "test", Timestamp: started}, {Role: "assistant", Content: "done", Timestamp: started}}
	require.NoError(t, s.InsertTurns(ctx, "path", turns))
	require.NoError(t, s.InsertTurns(ctx, "remote", turns[:1]))
	require.NoError(t, s.InsertTurns(ctx, "miss", turns))
	f.DeviceName = ptrStr("local")
	r, err = s.AnalyticsSessions(ctx, f)
	require.NoError(t, err)
	require.Len(t, r.Rows, 1)
	require.Equal(t, []any{"claude-code", "3", "3"}, r.Rows[0].Values)
}

func TestAnalyticsSessionsOrdersTiesByAgent(t *testing.T) {
	t.Parallel()
	ctx, s := openAnalyticsTestStore(t)
	at := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	for _, agent := range []string{"hermes", "codex", "gemini"} {
		require.NoError(t, s.UpsertSession(ctx, session.Session{
			ID: agent, Agent: agent, DeviceID: "local", StartedAt: at, LastActivityAt: at, RawHash: agent, RawPath: "/" + agent,
		}, nil))
	}
	r, err := s.AnalyticsSessions(ctx, wideAnalyticsFilter())
	require.NoError(t, err)
	var agents []any
	for _, row := range r.Rows {
		agents = append(agents, row.Values[0])
	}
	require.Equal(t, []any{"codex", "gemini", "hermes"}, agents)
}

func TestAnalyticsErrorsByModel(t *testing.T) {
	t.Parallel()
	ctx, s := openAnalyticsTestStore(t)
	at := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	mkTurns := func(text string) []session.Turn {
		return []session.Turn{
			{Role: "user", Content: "do it", Timestamp: at},
			{Role: "assistant", Content: text, Timestamp: at},
		}
	}
	seedAnalyticsSession(t, ctx, s, "e1", "claude-sonnet-4-6", at, nil, mkTurns("panic: boom"))
	seedAnalyticsSession(t, ctx, s, "e2", "claude-sonnet-4-6", at, nil, mkTurns("fatal error follows"))
	seedAnalyticsSession(t, ctx, s, "e3", "gpt-5-codex", at, nil, mkTurns("an exception was thrown"))
	seedAnalyticsSession(t, ctx, s, "e4", "claude-sonnet-4-6", at, nil, mkTurns("all good, shipped clean"))

	r, err := s.AnalyticsErrorsByModel(ctx, wideAnalyticsFilter())
	require.NoError(t, err)
	require.Equal(t, []string{"MODEL", "SESSIONS"}, r.Headers)

	got := map[string]string{}
	for _, row := range r.Rows {
		got[row.Values[0].(string)] = row.Values[1].(string)
	}
	require.Equal(t, "2", got["claude-sonnet-4-6"])
	require.Equal(t, "1", got["gpt-5-codex"])
}

func TestAnalyticsUsageByModel(t *testing.T) {
	t.Parallel()
	ctx, s := openAnalyticsTestStore(t)
	at := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	seedAnalyticsSession(t, ctx, s, "u1", "claude-opus-4-5", at,
		&session.TokenUsage{TotalTokens: 1000, InputTokens: 800, OutputTokens: 200}, nil)
	seedAnalyticsSession(t, ctx, s, "u2", "claude-opus-4-5", at,
		&session.TokenUsage{TotalTokens: 500, InputTokens: 400, OutputTokens: 100}, nil)
	seedAnalyticsSession(t, ctx, s, "u3", "claude-sonnet-4-6", at,
		&session.TokenUsage{TotalTokens: 300, InputTokens: 200, OutputTokens: 100}, nil)

	r, err := s.AnalyticsUsageByModel(ctx, wideAnalyticsFilter())
	require.NoError(t, err)
	require.Equal(t, []string{"MODEL", "SESSIONS", "TOTAL", "INPUT", "OUTPUT", "EST_COST_USD", "COST_STATUS", "PRICED_TOKENS", "UNPRICED_TOKENS"}, r.Headers)

	byModel := map[string][]any{}
	for _, row := range r.Rows {
		byModel[row.Values[0].(string)] = row.Values
	}
	opus := byModel["claude-opus-4-5"]
	require.NotNil(t, opus)
	require.Equal(t, "2", opus[1])    // sessions
	require.Equal(t, "1500", opus[2]) // total tokens
	require.Equal(t, "1200", opus[3]) // input
	require.Equal(t, "300", opus[4])  // output
	require.NotEmpty(t, opus[5])      // est cost — claude-opus-4-5 is priced
}

func TestAnalyticsUsagePricesSonnet5BySessionDay(t *testing.T) {
	t.Parallel()
	ctx, s := openAnalyticsTestStore(t)
	intro := time.Date(2026, 8, 31, 12, 0, 0, 0, time.UTC)
	standard := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	usage := &session.TokenUsage{TotalTokens: 1000000, InputTokens: 1000000}
	seedAnalyticsSession(t, ctx, s, "sonnet-intro", "claude-sonnet-5", intro, usage, nil)
	seedAnalyticsSession(t, ctx, s, "sonnet-standard", "claude-sonnet-5", standard, usage, nil)

	f := SessionFilter{
		Since: time.Date(2026, 8, 30, 0, 0, 0, 0, time.UTC),
		Until: time.Date(2026, 9, 2, 0, 0, 0, 0, time.UTC),
	}
	byModel, err := s.AnalyticsUsageByModel(ctx, f)
	require.NoError(t, err)
	require.Len(t, byModel.Rows, 1)
	require.Equal(t, []any{"claude-sonnet-5", "2", "2000000", "2000000", "0", "4.0000", "estimated", "2000000", "0"}, byModel.Rows[0].Values)

	byAgent, err := s.AnalyticsUsage(ctx, f)
	require.NoError(t, err)
	require.Len(t, byAgent.Rows, 1)
	require.Equal(t, "4.0000", byAgent.Rows[0].Values[7])
}

func TestAnalyticsUsagePricesCallsBeforeGroupingAndAttributesModels(t *testing.T) {
	t.Parallel()
	ctx, s := openAnalyticsTestStore(t)
	at := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	before := time.Date(2026, 10, 6, 23, 59, 59, 0, time.UTC)
	after := before.Add(time.Second)
	standard, global := "standard", "global"
	u := session.TokenUsage{TotalTokens: 1000000, InputTokens: 1000000, CachedTokens: 1000000, CacheReadTokens: 1000000}
	sess := newSession("request-analytics", at)
	sess.StartedAt = at
	sess.RequestCoverage = session.RequestCoverageComplete
	sess.Requests = []session.RequestUsage{
		{ID: "before", Model: "claude-sonnet-5-5", Timestamp: &before, Usage: u, ServiceTier: &standard, Speed: &standard, InferenceGeo: &global},
		{ID: "after", Model: "claude-sonnet-5-5", Timestamp: &after, Usage: u, ServiceTier: &standard, Speed: &standard, InferenceGeo: &global},
		{ID: "unknown", Model: "unpriced-model", Timestamp: &after, Usage: session.TokenUsage{TotalTokens: 100, InputTokens: 100}},
	}
	var total session.TokenUsage
	for _, request := range sess.Requests {
		total.Add(request.Usage)
	}
	sess.Usage = &total
	require.NoError(t, s.WriteSession(ctx, sess, nil, nil, "request-analytics"))
	f := SessionFilter{Since: at.Add(-time.Hour), Until: at.Add(time.Hour)}
	byModel, err := s.AnalyticsUsageByModel(ctx, f)
	require.NoError(t, err)
	models := map[string][]any{}
	for _, row := range byModel.Rows {
		models[row.Values[0].(string)] = row.Values
	}
	require.Len(t, models, 2)
	require.Equal(t, []any{"claude-sonnet-5-5", "1", "2000000", "2000000", "0", "0.3000", "calculated", "2000000", "0"}, models["claude-sonnet-5-5"])
	require.Equal(t, []any{"unpriced-model", "1", "100", "100", "0", "", "unavailable", "0", "100"}, models["unpriced-model"])
	byAgent, err := s.AnalyticsUsage(ctx, f)
	require.NoError(t, err)
	require.Len(t, byAgent.Rows, 1)
	require.Equal(t, []any{"claude-code", "1", "1", "2000100", "2000100", "0", "2000000", "0.3000", "partial", "2000000", "100"}, byAgent.Rows[0].Values)
}

func TestAnalyticsPartialCallsUseAggregateWithoutDoubleCounting(t *testing.T) {
	t.Parallel()
	ctx, s := openAnalyticsTestStore(t)
	at := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	sess := newSession("partial-analytics", at)
	sess.Model = ptrStr("claude-sonnet-5")
	sess.StartedAt = at
	sess.RequestCoverage = session.RequestCoveragePartial
	sess.Usage = &session.TokenUsage{TotalTokens: 1000000, InputTokens: 1000000}
	sess.Requests = []session.RequestUsage{{ID: "partial", Model: "gpt-6-astra", Usage: session.TokenUsage{TotalTokens: 100, InputTokens: 100}}}
	require.NoError(t, s.WriteSession(ctx, sess, nil, nil, "partial-analytics"))
	f := SessionFilter{Since: at.Add(-time.Hour), Until: at.Add(time.Hour)}
	got, err := s.AnalyticsUsageByModel(ctx, f)
	require.NoError(t, err)
	require.Len(t, got.Rows, 1)
	require.Equal(t, []any{"claude-sonnet-5", "1", "1000000", "1000000", "0", "2.0000", "estimated", "1000000", "0"}, got.Rows[0].Values)
}
