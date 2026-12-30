package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/server/auth"
)

// TestAnalyticsReportsEndToEnd validates the three new Postgres reports
// (hours, usage_by_model, errors_by_model) against real Postgres, asserting
// they match the shapes the SQLite store emits. Skips without
// PROSA_TEST_PG_URL.
func TestAnalyticsReportsEndToEnd(t *testing.T) {
	ctx := context.Background()
	pool := newHandlersPostgresPool(t, ctx)
	obj := newTestObjectStore(t)

	const (
		adminToken = "admin-token"
		bearer     = "device-bearer"
		deviceID   = "device-a"
	)
	insertDeviceToken(t, ctx, pool, deviceID, bearer)

	mux := http.NewServeMux()
	authSvc := auth.New(pool, adminToken, "http://panel.test")
	sessPath, sessHandler := prosav1connect.NewSessionsServiceHandler(
		NewSessionsHandler(pool, obj),
		connect.WithInterceptors(auth.Interceptor(authSvc)),
	)
	mux.Handle(sessPath, sessHandler)
	anPath, anHandler := prosav1connect.NewAnalyticsServiceHandler(
		NewAnalyticsHandler(pool),
		connect.WithInterceptors(auth.Interceptor(authSvc)),
	)
	mux.Handle(anPath, anHandler)

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	sessClient := prosav1connect.NewSessionsServiceClient(server.Client(), server.URL)
	anClient := prosav1connect.NewAnalyticsServiceClient(server.Client(), server.URL)

	day := time.Date(2026, 5, 30, 0, 0, 0, 0, time.UTC)
	push := func(id, model string, hour int, assistant string) {
		t.Helper()
		started := day.Add(time.Duration(hour) * time.Hour)
		raw := []byte("raw-" + id)
		rawSum := sha256.Sum256(raw)
		rawHash := hex.EncodeToString(rawSum[:])
		req := connect.NewRequest(&prosav1.PushRequest{
			Session: &prosav1.Session{
				Id:             id,
				Agent:          "claude-code",
				StartedAt:      timestamppb.New(started),
				LastActivityAt: timestamppb.New(started.Add(time.Minute)),
				Model:          model,
				RawHash:        rawHash,
				RawSize:        int64(len(raw)),
				Usage: &prosav1.TokenUsage{
					TotalTokens:  1000,
					InputTokens:  800,
					OutputTokens: 200,
				},
			},
			Turns: []*prosav1.Turn{
				{Role: "user", Content: "do it", Ts: timestamppb.New(started)},
				{Role: "assistant", Content: assistant, Ts: timestamppb.New(started.Add(time.Minute))},
			},
			Raw: raw,
		})
		req.Header().Set("Authorization", "Bearer "+bearer)
		_, err := sessClient.Push(ctx, req)
		require.NoError(t, err)
	}

	push("s1", "claude-opus-4-5", 9, "all good, shipped clean")
	push("s2", "claude-opus-4-5", 9, "panic: something failed badly")
	push("s3", "gpt-5-codex", 14, "looks fine to me")
	push("s0", "gpt-5-codex", -30, "an exception, the day before")

	report := func(name string) *prosav1.GetReportResponse {
		t.Helper()
		req := connect.NewRequest(&prosav1.GetReportRequest{
			Report: name,
			Since:  timestamppb.New(day.Add(-time.Hour)),
			Until:  timestamppb.New(day.Add(48 * time.Hour)),
		})
		req.Header().Set("Authorization", "Bearer "+bearer)
		resp, err := anClient.GetReport(ctx, req)
		require.NoError(t, err)
		return resp.Msg
	}

	rowMap := func(resp *prosav1.GetReportResponse) map[string][]string {
		out := map[string][]string{}
		for _, row := range resp.Rows {
			out[row.Values[0]] = row.Values
		}
		return out
	}

	hours := report("hours")
	require.Equal(t, []string{"HOUR", "SESSIONS"}, hours.Headers)
	h := rowMap(hours)
	require.Equal(t, "2", h["09"][1])
	require.Equal(t, "1", h["14"][1])

	usage := report("usage_by_model")
	require.Equal(t, []string{"MODEL", "SESSIONS", "TOTAL", "INPUT", "OUTPUT", "EST_COST_USD", "COST_STATUS", "PRICED_TOKENS", "UNPRICED_TOKENS"}, usage.Headers)
	u := rowMap(usage)
	require.Equal(t, "2", u["claude-opus-4-5"][1])    // sessions
	require.Equal(t, "2000", u["claude-opus-4-5"][2]) // total tokens
	require.NotEmpty(t, u["claude-opus-4-5"][5])      // est cost — priced model
	require.Equal(t, "1", u["gpt-5-codex"][1])

	errs := report("errors_by_model")
	require.Equal(t, []string{"MODEL", "SESSIONS"}, errs.Headers)
	e := rowMap(errs)
	require.Equal(t, "1", e["claude-opus-4-5"][1]) // only s2 has trigger words
	_, codexFlagged := e["gpt-5-codex"]
	require.False(t, codexFlagged)

	rates := report("error_rates")
	require.Equal(t, []string{"MODEL", "FLAGGED", "CHECKED", "ALL_CHECKED", "LATEST"}, rates.Headers)
	at := day.Add(9 * time.Hour).Format("2006-01-02T15:04:05.000000Z")
	require.Equal(t, map[string][]string{
		"claude-opus-4-5": {"claude-opus-4-5", "1", "2", "3", `[["` + at + `", "claude-code", "(unscoped)", "s2"]]`},
		"gpt-5-codex":     {"gpt-5-codex", "0", "1", "3", "[]"},
	}, rowMap(rates))
	require.Empty(t, rates.PreviousRows)

	compared := func(name string) (*connect.Response[prosav1.GetReportResponse], error) {
		req := connect.NewRequest(&prosav1.GetReportRequest{
			Report: name, CompareSince: timestamppb.New(day.AddDate(0, 0, -2)), Since: timestamppb.New(day.Add(9 * time.Hour)), Until: timestamppb.New(day.Add(48 * time.Hour)),
		})
		req.Header().Set("Authorization", "Bearer "+bearer)
		return anClient.GetReport(ctx, req)
	}
	both, err := compared("error_rates")
	require.NoError(t, err)
	require.Equal(t, rates.Rows[0].Values, both.Msg.Rows[0].Values, "a session at the start is in this window")
	require.Len(t, both.Msg.PreviousRows, 1, "and not in the one before")
	require.Equal(t, []string{"gpt-5-codex", "1", "1", "1"}, both.Msg.PreviousRows[0].Values[:4])
	hourly, err := compared("usage_by_hour")
	require.NoError(t, err)
	require.Len(t, hourly.Msg.PreviousRows, 1)
	for _, name := range []string{"heatmap", "usage", "usage_by_model", "usage_by_day", "subagent_usage_by_day", "profile_usage"} {
		_, err := compared(name)
		require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	}
}

func TestAnalyticsDeviceFilterMatchesNameOrIDAcrossDevices(t *testing.T) {
	ctx := context.Background()
	pool := newHandlersPostgresPool(t, ctx)
	obj := newTestObjectStore(t)

	const (
		adminToken = "admin-token"
		bearerA    = "analytics-device-a-bearer"
		bearerB    = "analytics-device-b-bearer"
		deviceA    = "analytics-device-a"
		deviceB    = "analytics-device-b"
	)
	insertDeviceToken(t, ctx, pool, deviceA, bearerA)
	insertDeviceToken(t, ctx, pool, deviceB, bearerB)
	_, err := pool.Exec(ctx, `UPDATE devices SET friendly_name = $1 WHERE id = $2`, "homebox", deviceA)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `UPDATE devices SET friendly_name = $1 WHERE id = $2`, "tbox", deviceB)
	require.NoError(t, err)

	mux := http.NewServeMux()
	authSvc := auth.New(pool, adminToken, "http://panel.test")
	sessPath, sessHandler := prosav1connect.NewSessionsServiceHandler(
		NewSessionsHandler(pool, obj),
		connect.WithInterceptors(auth.Interceptor(authSvc)),
	)
	mux.Handle(sessPath, sessHandler)
	anPath, anHandler := prosav1connect.NewAnalyticsServiceHandler(
		NewAnalyticsHandler(pool),
		connect.WithInterceptors(auth.Interceptor(authSvc)),
	)
	mux.Handle(anPath, anHandler)

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	sessClient := prosav1connect.NewSessionsServiceClient(server.Client(), server.URL)
	anClient := prosav1connect.NewAnalyticsServiceClient(server.Client(), server.URL)

	started := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)
	push := func(id, bearer string, offset time.Duration) {
		t.Helper()
		raw := []byte("raw-" + id)
		rawSum := sha256.Sum256(raw)
		req := connect.NewRequest(&prosav1.PushRequest{
			Session: &prosav1.Session{
				Id:             id,
				Agent:          "codex",
				StartedAt:      timestamppb.New(started.Add(offset)),
				LastActivityAt: timestamppb.New(started.Add(offset + time.Minute)),
				RawHash:        hex.EncodeToString(rawSum[:]),
				RawSize:        int64(len(raw)),
			},
			Turns: []*prosav1.Turn{{
				Role:    "user",
				Content: "analytics work",
				Ts:      timestamppb.New(started.Add(offset)),
			}},
			Raw: raw,
		})
		req.Header().Set("Authorization", "Bearer "+bearer)
		_, err := sessClient.Push(ctx, req)
		require.NoError(t, err)
	}
	push("homebox-analytics", bearerA, 0)
	push("tbox-analytics", bearerB, time.Minute)

	report := func(device string) *prosav1.GetReportResponse {
		t.Helper()
		req := connect.NewRequest(&prosav1.GetReportRequest{
			Report:     "sessions",
			Since:      timestamppb.New(started.Add(-time.Hour)),
			Until:      timestamppb.New(started.Add(time.Hour)),
			DeviceName: device,
		})
		req.Header().Set("Authorization", "Bearer "+bearerA)
		resp, err := anClient.GetReport(ctx, req)
		require.NoError(t, err)
		return resp.Msg
	}

	byName := report("tbox")
	require.Equal(t, []string{"AGENT", "SESSIONS", "TURNS"}, byName.Headers)
	require.Len(t, byName.Rows, 1)
	require.Equal(t, []string{"codex", "1", "1"}, byName.Rows[0].Values)

	byID := report(deviceB)
	require.Len(t, byID.Rows, 1)
	require.Equal(t, []string{"codex", "1", "1"}, byID.Rows[0].Values)

	_, err = pool.Exec(ctx, `UPDATE devices SET friendly_name = $1 WHERE id = $2`, deviceB, deviceA)
	require.NoError(t, err)
	require.Equal(t, []string{"codex", "1", "1"}, report(deviceB).Rows[0].Values, "the ID of one device, though another is named so")
}

// TestInsightsReportsEndToEnd validates the panel-only insights reports
// (usage_by_day, punchcard, durations, duration_stats, subagents)
// against real Postgres. Skips without PROSA_TEST_PG_URL.
func TestInsightsReportsEndToEnd(t *testing.T) {
	ctx := context.Background()
	pool := newHandlersPostgresPool(t, ctx)
	obj := newTestObjectStore(t)

	const (
		adminToken = "admin-token"
		bearer     = "device-bearer"
		deviceID   = "device-a"
	)
	insertDeviceToken(t, ctx, pool, deviceID, bearer)

	mux := http.NewServeMux()
	authSvc := auth.New(pool, adminToken, "http://panel.test")
	sessPath, sessHandler := prosav1connect.NewSessionsServiceHandler(
		NewSessionsHandler(pool, obj),
		connect.WithInterceptors(auth.Interceptor(authSvc)),
	)
	mux.Handle(sessPath, sessHandler)
	anPath, anHandler := prosav1connect.NewAnalyticsServiceHandler(
		NewAnalyticsHandler(pool),
		connect.WithInterceptors(auth.Interceptor(authSvc)),
	)
	mux.Handle(anPath, anHandler)

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	sessClient := prosav1connect.NewSessionsServiceClient(server.Client(), server.URL)
	anClient := prosav1connect.NewAnalyticsServiceClient(server.Client(), server.URL)

	// 2026-05-30 is a Saturday (DOW=6); +1d Sunday (0); +2d Monday (1).
	saturday := time.Date(2026, 5, 30, 0, 0, 0, 0, time.UTC)
	push := func(id, agent, model string, started time.Time, dur time.Duration, parent string) {
		t.Helper()
		raw := []byte("raw-" + id)
		rawSum := sha256.Sum256(raw)
		req := connect.NewRequest(&prosav1.PushRequest{
			Session: &prosav1.Session{
				Id:              id,
				Agent:           agent,
				StartedAt:       timestamppb.New(started),
				LastActivityAt:  timestamppb.New(started.Add(dur)),
				Model:           model,
				RawHash:         hex.EncodeToString(rawSum[:]),
				RawSize:         int64(len(raw)),
				ParentSessionId: parent,
				Usage: &prosav1.TokenUsage{
					TotalTokens:  1000,
					InputTokens:  800,
					OutputTokens: 200,
				},
			},
			Turns: []*prosav1.Turn{
				{Role: "user", Content: "do it", Ts: timestamppb.New(started)},
				{Role: "assistant", Content: "done", Ts: timestamppb.New(started.Add(dur))},
			},
			Raw: raw,
		})
		req.Header().Set("Authorization", "Bearer "+bearer)
		_, err := sessClient.Push(ctx, req)
		require.NoError(t, err)
	}

	// Saturday 09h: one parent that spawned two short-lived children.
	push("p1", "claude-code", "claude-opus-4-5", saturday.Add(9*time.Hour), 10*time.Minute, "")
	push("c1", "claude-code", "claude-opus-4-5", saturday.Add(9*time.Hour+5*time.Minute), 2*time.Minute, "p1")
	push("c2", "claude-code", "claude-opus-4-5", saturday.Add(9*time.Hour+10*time.Minute), 2*time.Minute, "p1")
	// Sunday 14h and Monday 23h: standalone codex sessions.
	push("s4", "codex", "gpt-5-codex", saturday.Add(24*time.Hour+14*time.Hour), 90*time.Minute, "")
	push("s5", "codex", "gpt-5-codex", saturday.Add(48*time.Hour+23*time.Hour), 3*time.Hour, "")

	report := func(name string) *prosav1.GetReportResponse {
		t.Helper()
		req := connect.NewRequest(&prosav1.GetReportRequest{
			Report: name,
			Since:  timestamppb.New(saturday.Add(-time.Hour)),
			Until:  timestamppb.New(saturday.Add(96 * time.Hour)),
		})
		req.Header().Set("Authorization", "Bearer "+bearer)
		resp, err := anClient.GetReport(ctx, req)
		require.NoError(t, err)
		return resp.Msg
	}

	usage := report("usage_by_day")
	require.Equal(t,
		[]string{"DAY", "MODEL", "SESSIONS", "MEASURED", "TOTAL", "INPUT", "OUTPUT", "CACHED", "CACHE_READ", "CACHE_CREATION", "EST_COST_USD", "COST_STATUS", "PRICED_TOKENS", "UNPRICED_TOKENS"},
		usage.Headers)
	byDayModel := map[string][]string{}
	for _, row := range usage.Rows {
		byDayModel[row.Values[0]+"|"+row.Values[1]] = row.Values
	}
	sat := byDayModel["2026-05-30|claude-opus-4-5"]
	require.NotNil(t, sat)
	require.Equal(t, "3", sat[2])    // parent + two children
	require.Equal(t, "3000", sat[4]) // summed total tokens
	sun := byDayModel["2026-05-31|gpt-5-codex"]
	require.NotNil(t, sun)
	require.Equal(t, "1", sun[2])

	punch := report("punchcard")
	require.Equal(t, []string{"DOW", "HOUR", "SESSIONS"}, punch.Headers)
	cells := map[string]string{}
	for _, row := range punch.Rows {
		cells[row.Values[0]+"|"+row.Values[1]] = row.Values[2]
	}
	require.Equal(t, "3", cells["6|09"]) // Saturday 09h UTC
	require.Equal(t, "1", cells["0|14"]) // Sunday 14h
	require.Equal(t, "1", cells["1|23"]) // Monday 23h

	durations := report("durations")
	require.Equal(t, []string{"BUCKET", "SESSIONS"}, durations.Headers)
	buckets := map[string]string{}
	for _, row := range durations.Rows {
		buckets[row.Values[0]] = row.Values[1]
	}
	require.Equal(t, "2", buckets["<5m"])
	require.Equal(t, "1", buckets["5-15m"])
	require.Equal(t, "1", buckets["1-2h"])
	require.Equal(t, "1", buckets[">2h"])

	stats := report("duration_stats")
	require.Equal(t, []string{"MEDIAN_S", "P90_S", "AVG_S", "MAX_S"}, stats.Headers)
	require.Len(t, stats.Rows, 1)
	// Durations in seconds: 120, 120, 600, 5400, 10800.
	require.Equal(t, "600", stats.Rows[0].Values[0])
	require.Equal(t, "8640", stats.Rows[0].Values[1])
	require.Equal(t, "3408", stats.Rows[0].Values[2])
	require.Equal(t, "10800", stats.Rows[0].Values[3])

	subs := report("subagents")
	require.Equal(t, []string{"AGENT", "PARENTS", "CHILDREN", "MAX_FANOUT"}, subs.Headers)
	require.Len(t, subs.Rows, 1)
	require.Equal(t, []string{"claude-code", "1", "2", "2"}, subs.Rows[0].Values)
}

// TestDelegationAndProfileReportsEndToEnd validates the delegation and
// profile reports (usage_by_hour, subagent_usage_by_day, subagent_parents,
// profile_usage, profiles_by_day) plus the profile filter against real
// Postgres. Skips without PROSA_TEST_PG_URL.
func TestDelegationAndProfileReportsEndToEnd(t *testing.T) {
	ctx := context.Background()
	pool := newHandlersPostgresPool(t, ctx)
	obj := newTestObjectStore(t)

	const (
		adminToken = "admin-token"
		bearer     = "device-bearer"
		deviceID   = "device-a"
	)
	insertDeviceToken(t, ctx, pool, deviceID, bearer)

	mux := http.NewServeMux()
	authSvc := auth.New(pool, adminToken, "http://panel.test")
	sessPath, sessHandler := prosav1connect.NewSessionsServiceHandler(
		NewSessionsHandler(pool, obj),
		connect.WithInterceptors(auth.Interceptor(authSvc)),
	)
	mux.Handle(sessPath, sessHandler)
	anPath, anHandler := prosav1connect.NewAnalyticsServiceHandler(
		NewAnalyticsHandler(pool),
		connect.WithInterceptors(auth.Interceptor(authSvc)),
	)
	mux.Handle(anPath, anHandler)

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	sessClient := prosav1connect.NewSessionsServiceClient(server.Client(), server.URL)
	anClient := prosav1connect.NewAnalyticsServiceClient(server.Client(), server.URL)

	saturday := time.Date(2026, 5, 30, 0, 0, 0, 0, time.UTC)
	push := func(id, agent, model, profile string, started time.Time, parent string) {
		t.Helper()
		raw := []byte("raw-" + id)
		rawSum := sha256.Sum256(raw)
		req := connect.NewRequest(&prosav1.PushRequest{
			Session: &prosav1.Session{
				Id:              id,
				Agent:           agent,
				StartedAt:       timestamppb.New(started),
				LastActivityAt:  timestamppb.New(started.Add(5 * time.Minute)),
				Model:           model,
				RawHash:         hex.EncodeToString(rawSum[:]),
				RawSize:         int64(len(raw)),
				ParentSessionId: parent,
				Profile:         profile,
				Usage: &prosav1.TokenUsage{
					TotalTokens:  1000,
					InputTokens:  800,
					OutputTokens: 200,
				},
			},
			Turns: []*prosav1.Turn{
				{Role: "user", Content: "do it", Ts: timestamppb.New(started)},
				{Role: "assistant", Content: "done", Ts: timestamppb.New(started.Add(time.Minute))},
			},
			Raw: raw,
		})
		req.Header().Set("Authorization", "Bearer "+bearer)
		_, err := sessClient.Push(ctx, req)
		require.NoError(t, err)
	}

	// Saturday: a default-profile parent spawning two children (09h, 10h).
	push("p1", "claude-code", "claude-opus-4-5", "default", saturday.Add(9*time.Hour), "")
	push("c1", "claude-code", "claude-opus-4-5", "default", saturday.Add(9*time.Hour+5*time.Minute), "p1")
	push("c2", "claude-code", "claude-opus-4-5", "default", saturday.Add(10*time.Hour), "p1")
	// Sunday: a work-profile codex parent with one child.
	push("p2", "codex", "gpt-5-codex", "work", saturday.Add(24*time.Hour+14*time.Hour), "")
	push("c3", "codex", "gpt-5-codex", "work", saturday.Add(24*time.Hour+14*time.Hour+10*time.Minute), "p2")

	report := func(name string, mutate func(*prosav1.GetReportRequest)) *prosav1.GetReportResponse {
		t.Helper()
		msg := &prosav1.GetReportRequest{
			Report: name,
			Since:  timestamppb.New(saturday.Add(-time.Hour)),
			Until:  timestamppb.New(saturday.Add(96 * time.Hour)),
		}
		if mutate != nil {
			mutate(msg)
		}
		req := connect.NewRequest(msg)
		req.Header().Set("Authorization", "Bearer "+bearer)
		resp, err := anClient.GetReport(ctx, req)
		require.NoError(t, err)
		return resp.Msg
	}

	byHour := report("usage_by_hour", nil)
	require.Equal(t,
		[]string{"HOUR", "MODEL", "SESSIONS", "MEASURED", "TOTAL", "INPUT", "OUTPUT", "CACHED", "CACHE_READ", "CACHE_CREATION"},
		byHour.Headers)
	hourCells := map[string][]string{}
	for _, row := range byHour.Rows {
		hourCells[row.Values[0]+"|"+row.Values[1]] = row.Values
	}
	require.Equal(t, "2", hourCells["09|claude-opus-4-5"][2])
	require.Equal(t, "2000", hourCells["09|claude-opus-4-5"][4])
	require.Equal(t, "1", hourCells["10|claude-opus-4-5"][2])
	require.Equal(t, "2", hourCells["14|gpt-5-codex"][2])

	subUsage := report("subagent_usage_by_day", nil)
	require.Equal(t,
		[]string{"DAY", "KIND", "MODEL", "SESSIONS", "MEASURED", "TOTAL", "INPUT", "OUTPUT", "CACHED", "CACHE_READ", "CACHE_CREATION", "EST_COST_USD", "COST_STATUS", "PRICED_TOKENS", "UNPRICED_TOKENS"},
		subUsage.Headers)
	kindCells := map[string][]string{}
	for _, row := range subUsage.Rows {
		kindCells[row.Values[0]+"|"+row.Values[1]] = row.Values
	}
	require.Equal(t, "1", kindCells["2026-05-30|direct"][3])
	require.Equal(t, "2", kindCells["2026-05-30|subagent"][3])
	require.Equal(t, "2000", kindCells["2026-05-30|subagent"][5])
	require.Equal(t, "1", kindCells["2026-05-31|direct"][3])
	require.Equal(t, "1", kindCells["2026-05-31|subagent"][3])

	parents := report("subagent_parents", nil)
	require.Equal(t, []string{"STARTED", "AGENT", "PROJECT", "SESSION", "CHILDREN"}, parents.Headers)
	require.Len(t, parents.Rows, 2)
	require.Equal(t, []string{"2026-05-30 09:00", "claude-code", "(unscoped)", "p1", "2"}, parents.Rows[0].Values)
	require.Equal(t, []string{"2026-05-31 14:00", "codex", "(unscoped)", "p2", "1"}, parents.Rows[1].Values)

	profUsage := report("profile_usage", nil)
	require.Equal(t,
		[]string{"DAY", "DEVICE", "AGENT", "PROFILE", "MODEL", "SESSIONS", "MEASURED", "TOTAL", "INPUT", "OUTPUT", "CACHED", "CACHE_READ", "CACHE_CREATION", "LAST_ACTIVITY", "EST_COST_USD", "COST_STATUS", "PRICED_TOKENS", "UNPRICED_TOKENS"},
		profUsage.Headers)
	profCells := map[string][]string{}
	for _, row := range profUsage.Rows {
		profCells[row.Values[2]+"|"+row.Values[3]] = row.Values
	}
	require.Equal(t, "Test Device", profCells["claude-code|default"][1])
	require.Equal(t, "3", profCells["claude-code|default"][5])
	require.Equal(t, "3000", profCells["claude-code|default"][7])
	require.Equal(t, "2", profCells["codex|work"][5])
	require.Equal(t, "2026-05-31 14:15", profCells["codex|work"][13])

	profDays := report("profiles_by_day", nil)
	require.Equal(t, []string{"DAY", "AGENT", "PROFILE", "SESSIONS"}, profDays.Headers)
	dayCells := map[string]string{}
	for _, row := range profDays.Rows {
		dayCells[row.Values[0]+"|"+row.Values[1]+"|"+row.Values[2]] = row.Values[3]
	}
	require.Equal(t, "3", dayCells["2026-05-30|claude-code|default"])
	require.Equal(t, "2", dayCells["2026-05-31|codex|work"])

	// Profile filters scope every report: multi-select and exact-match.
	work := report("sessions", func(msg *prosav1.GetReportRequest) {
		msg.Profiles = []string{"work"}
	})
	require.Len(t, work.Rows, 1)
	require.Equal(t, "codex", work.Rows[0].Values[0])
	require.Equal(t, "2", work.Rows[0].Values[1])

	deflt := report("sessions", func(msg *prosav1.GetReportRequest) {
		msg.Profile = "default"
	})
	require.Len(t, deflt.Rows, 1)
	require.Equal(t, "claude-code", deflt.Rows[0].Values[0])
	require.Equal(t, "3", deflt.Rows[0].Values[1])
}

func TestAnalyticsMultiSelectFilters(t *testing.T) {
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	insertDeviceToken(t, ctx, pool, "device-a", "test-bearer")
	at := time.Date(2026, 5, 30, 12, 0, 0, 0, time.UTC)
	_, err := pool.Exec(ctx, `
 INSERT INTO sessions(id,agent,device_id,project_path,project_remote,project_marker,started_at,last_activity_at,raw_uri,raw_hash,raw_size,organization_id,person_id)
 SELECT id,agent,'device-a',path,remote,marker,$1,$1,'raw',id,1,'org-1','person-1' FROM (VALUES
 ('path','codex','/work/alpha',NULL,NULL),
 ('remote','claude-code',NULL,'git@example.com:org/beta.git',NULL),
 ('marker','codex',NULL,NULL,'org/beta'),
 ('wrong-agent','gemini','/work/alpha',NULL,NULL),
 ('wrong-project','codex','/work/gamma',NULL,NULL)
 ) AS sample(id,agent,path,remote,marker)`, at)
	require.NoError(t, err)

	mux := http.NewServeMux()
	mux.Handle(prosav1connect.NewAnalyticsServiceHandler(NewAnalyticsHandler(pool), connect.WithInterceptors(auth.Interceptor(auth.New(pool, "admin-token", "http://panel.test")))))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client := prosav1connect.NewAnalyticsServiceClient(server.Client(), server.URL)
	report := func(msg *prosav1.GetReportRequest) map[string]string {
		t.Helper()
		msg.Since = timestamppb.New(at.Add(-time.Hour))
		msg.Until = timestamppb.New(at.Add(time.Hour))
		req := connect.NewRequest(msg)
		req.Header().Set("Authorization", "Bearer test-bearer")
		resp, err := client.GetReport(ctx, req)
		require.NoError(t, err)
		counts := map[string]string{}
		for _, row := range resp.Msg.Rows {
			counts[row.Values[0]] = row.Values[1]
		}
		return counts
	}
	for _, name := range []string{"sessions", "usage"} {
		require.Equal(t, map[string]string{"codex": "2", "claude-code": "1"}, report(&prosav1.GetReportRequest{
			Report: name, Agents: []string{"codex", "claude-code"}, ProjectMatches: []string{"alpha", "beta"},
			Agent: "gemini", ProjectMatch: "gamma", DeviceNames: []string{"device-a"}, Profiles: []string{"default"},
		}))
	}
	require.Equal(t, map[string]string{"codex": "1"}, report(&prosav1.GetReportRequest{Report: "sessions", Agent: "codex", ProjectMatch: "beta"}))

	// Three sessions in one folder belong to three projects.
	_, err = pool.Exec(ctx, `
 INSERT INTO sessions(id,agent,device_id,project_path,project_remote,project_marker,started_at,last_activity_at,raw_uri,raw_hash,raw_size,organization_id,person_id)
 SELECT id,'codex','device-a','/work/demo',remote,marker,$1,$1,'raw',id,1,'org-1','person-1' FROM (VALUES
 ('in-folder',NULL,NULL),
 ('in-marker','','demo'),
 ('in-remote','git@example.com:org/demo.git','demo')
 ) AS sample(id,remote,marker)`, at)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
 INSERT INTO session_tools(session_id,name,count) VALUES ('in-folder','Read',1), ('in-marker','Read',10), ('in-remote','Read',100)`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO session_tools(session_id,name,count) SELECT 'in-remote', 'busy-' || n, 1000 FROM generate_series(1,20) n`)
	require.NoError(t, err)
	for project, uses := range map[string]string{"/work/demo": "1", "demo": "10"} {
		require.Equal(t, map[string]string{"Read": uses}, report(&prosav1.GetReportRequest{Report: "tools", Projects: []string{project}}), project)
	}
	require.Equal(t, map[string]string{"Read": "11"}, report(&prosav1.GetReportRequest{Report: "tools", Projects: []string{"/work/demo", "demo"}}))
	require.Equal(t, map[string]string{"codex": "1"}, report(&prosav1.GetReportRequest{Report: "sessions", Projects: []string{"git@example.com:org/demo.git"}}))

	// An empty name stands for the sessions without a project.
	_, err = pool.Exec(ctx, `
 INSERT INTO sessions(id,agent,device_id,project_path,project_remote,project_marker,started_at,last_activity_at,raw_uri,raw_hash,raw_size,organization_id,person_id)
 VALUES ('loose-null','codex','device-a',NULL,NULL,NULL,$1,$1,'raw','loose-null',1,'org-1','person-1'), ('loose-empty','codex','device-a','','','',$1,$1,'raw','loose-empty',1,'org-1','person-1')`, at)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO session_tools(session_id,name,count) VALUES ('loose-null','Read',3), ('loose-empty','Read',4)`)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"Read": "7"}, report(&prosav1.GetReportRequest{Report: "tools", Projects: []string{""}}))
}
