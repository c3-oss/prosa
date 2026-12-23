package panel

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
)

type fakeSessionsService struct {
	prosav1connect.UnimplementedSessionsServiceHandler
	listResponse   *prosav1.ListResponse
	listPage       func(*prosav1.ListRequest) *prosav1.ListResponse
	children       map[string][]*prosav1.Session
	onList         func(*prosav1.ListRequest)
	onListChildren func(*prosav1.ListChildrenRequest)
}

func (s fakeSessionsService) List(_ context.Context, req *connect.Request[prosav1.ListRequest]) (*connect.Response[prosav1.ListResponse], error) {
	if s.onList != nil {
		s.onList(req.Msg)
	}
	if s.listPage != nil {
		return connect.NewResponse(s.listPage(req.Msg)), nil
	}
	if s.listResponse != nil {
		return connect.NewResponse(s.listResponse), nil
	}
	return connect.NewResponse(&prosav1.ListResponse{TotalCount: 42}), nil
}

func (s fakeSessionsService) ListChildren(_ context.Context, req *connect.Request[prosav1.ListChildrenRequest]) (*connect.Response[prosav1.ListChildrenResponse], error) {
	if s.onListChildren != nil {
		s.onListChildren(req.Msg)
	}
	return connect.NewResponse(&prosav1.ListChildrenResponse{
		Sessions: s.children[req.Msg.ParentId],
	}), nil
}

type fakeDevicesService struct {
	prosav1connect.UnimplementedDevicesServiceHandler
	devices []*prosav1.Device
}

func (s fakeDevicesService) List(context.Context, *connect.Request[prosav1.DevicesServiceListRequest]) (*connect.Response[prosav1.DevicesServiceListResponse], error) {
	return connect.NewResponse(&prosav1.DevicesServiceListResponse{
		Devices: append(s.devices, &prosav1.Device{Id: "dev-1", FriendlyName: "Laptop"}),
	}), nil
}

type fakeAnalyticsService struct {
	prosav1connect.UnimplementedAnalyticsServiceHandler
	onReport func(*prosav1.GetReportRequest)
	reports  map[string]*prosav1.GetReportResponse // in the place of the canned ones
}

func (s fakeAnalyticsService) GetReport(_ context.Context, req *connect.Request[prosav1.GetReportRequest]) (*connect.Response[prosav1.GetReportResponse], error) {
	if s.onReport != nil {
		s.onReport(req.Msg)
	}
	if out := s.reports[req.Msg.Report]; out != nil {
		return connect.NewResponse(out), nil
	}
	row := func(vals ...string) *prosav1.AnalyticsRow { return &prosav1.AnalyticsRow{Values: vals} }
	canned := map[string]*prosav1.GetReportResponse{
		"tools": {Headers: []string{"TOOL", "USES", "SESSIONS"}, Rows: []*prosav1.AnalyticsRow{row("Read", "10", "3")}},
		"models": {Headers: []string{"MODEL", "SESSIONS"}, Rows: []*prosav1.AnalyticsRow{
			row("claude-opus-4-5", "2"), row("gpt-5-codex", "1"),
		}},
		"usage": {Headers: []string{"AGENT", "SESSIONS", "MEASURED", "TOTAL", "INPUT", "OUTPUT", "CACHED", "EST_COST_USD"}, Rows: []*prosav1.AnalyticsRow{
			row("claude-code", "2", "2", "1500", "1200", "300", "0", "0.1200"),
		}},
		"projects": {Headers: []string{"PROJECT", "AGENT", "SESSIONS"}, Rows: []*prosav1.AnalyticsRow{
			row("proj-a", "claude-code", "3"), row("proj-b", "codex", "2"),
		}},
		"heatmap": {Headers: []string{"DATE", "AGENT", "SESSIONS"}, Rows: []*prosav1.AnalyticsRow{
			row("2026-05-30", "claude-code", "3"),
		}},
		"usage_by_model": {Headers: []string{"MODEL", "SESSIONS", "TOTAL", "INPUT", "OUTPUT", "EST_COST_USD"}, Rows: []*prosav1.AnalyticsRow{
			row("claude-opus-4-5", "2", "1500", "1200", "300", "0.1200"),
		}},
		"error_rates": {Headers: []string{"MODEL", "FLAGGED", "CHECKED", "ALL_CHECKED", "LATEST"}, Rows: []*prosav1.AnalyticsRow{
			row("claude-opus-4-5", "2", "2", "6", `[["2026-05-30T09:00:00Z", "claude-code", "github.com/c3-oss/prosa", "sess-1"]]`), row("gpt-5-codex", "1", "4", "6", "[]"),
		}, PreviousRows: []*prosav1.AnalyticsRow{row("gpt-5-codex", "2", "2", "2", "[]")}},
		"hours": {Headers: []string{"HOUR", "SESSIONS"}, Rows: []*prosav1.AnalyticsRow{
			row("09", "5"), row("14", "3"),
		}},
		"usage_by_day": {
			Headers: []string{"DAY", "MODEL", "SESSIONS", "MEASURED", "TOTAL", "INPUT", "OUTPUT", "CACHED", "CACHE_READ", "CACHE_CREATION"},
			Rows: []*prosav1.AnalyticsRow{
				row(time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02"), "claude-opus-4-5", "2", "2", "1500", "1200", "300", "0", "0", "0"),
			},
		},
		"punchcard": {Headers: []string{"DOW", "HOUR", "SESSIONS"}, Rows: []*prosav1.AnalyticsRow{
			row("6", "09", "3"), row("2", "14", "1"),
		}},
		"durations": {Headers: []string{"BUCKET", "SESSIONS"}, Rows: []*prosav1.AnalyticsRow{
			row("<5m", "2"), row("1-2h", "1"),
		}},
		"duration_stats": {Headers: []string{"MEDIAN_S", "P90_S", "AVG_S", "MAX_S"}, Rows: []*prosav1.AnalyticsRow{
			row("600", "8640", "3408", "10800"),
		}},
		"subagents": {Headers: []string{"AGENT", "PARENTS", "CHILDREN", "MAX_FANOUT"}, Rows: []*prosav1.AnalyticsRow{
			row("claude-code", "1", "2", "2"),
		}},
		"profiles": {Headers: []string{"DEVICE", "AGENT", "PROFILE", "SESSIONS"}, Rows: []*prosav1.AnalyticsRow{
			row("Laptop", "claude-code", "default", "3"), row("Laptop", "codex", "work", "2"),
		}},
		"usage_by_hour": {
			Headers: []string{"HOUR", "MODEL", "SESSIONS", "MEASURED", "TOTAL", "INPUT", "OUTPUT", "CACHED", "CACHE_READ", "CACHE_CREATION"},
			Rows: []*prosav1.AnalyticsRow{
				row("09", "claude-opus-4-5", "2", "2", "1500", "1200", "300", "0", "0", "0"),
				row("14", "gpt-5-codex", "1", "1", "500", "400", "100", "0", "0", "0"),
			},
		},
		"subagent_usage_by_day": {
			Headers: []string{"DAY", "KIND", "MODEL", "SESSIONS", "MEASURED", "TOTAL", "INPUT", "OUTPUT", "CACHED", "CACHE_READ", "CACHE_CREATION"},
			Rows: []*prosav1.AnalyticsRow{
				row("2026-05-30", "direct", "claude-opus-4-5", "2", "2", "1500", "1200", "300", "0", "0", "0"),
				row("2026-05-30", "subagent", "claude-opus-4-5", "2", "2", "500", "400", "100", "0", "0", "0"),
			},
		},
		"subagent_parents": {Headers: []string{"STARTED", "AGENT", "PROJECT", "SESSION", "CHILDREN"}, Rows: []*prosav1.AnalyticsRow{
			row("2026-05-30 09:00", "claude-code", "github.com/c3-oss/prosa", "sess-1", "2"),
		}},
		"profile_usage": {
			Headers: []string{"DAY", "DEVICE", "AGENT", "PROFILE", "MODEL", "SESSIONS", "MEASURED", "TOTAL", "INPUT", "OUTPUT", "CACHED", "CACHE_READ", "CACHE_CREATION", "LAST_ACTIVITY"},
			Rows: []*prosav1.AnalyticsRow{
				row("2026-05-30", "Laptop", "claude-code", "default", "claude-opus-4-5", "3", "3", "1500", "1200", "300", "0", "0", "0", "2026-05-30 09:00"),
				row("2026-05-31", "Laptop", "codex", "work", "gpt-5-codex", "2", "2", "500", "400", "100", "0", "0", "0", "2026-05-31 14:00"),
			},
		},
		"profiles_by_day": {Headers: []string{"DAY", "AGENT", "PROFILE", "SESSIONS"}, Rows: []*prosav1.AnalyticsRow{
			row("2026-05-30", "claude-code", "default", "3"), row("2026-05-31", "codex", "work", "2"),
		}},
	}
	if resp, ok := canned[req.Msg.Report]; ok {
		return connect.NewResponse(resp), nil
	}
	return connect.NewResponse(&prosav1.GetReportResponse{}), nil
}

func TestDashboardSingleSelectionUsesScalarFields(t *testing.T) {
	now := time.Now()
	req := dashboardReportRequest("usage", now.Add(-time.Hour), now, []string{"codex"}, []string{"prosa"}, nil, nil)
	require.Equal(t, "codex", req.Agent)
	require.Empty(t, req.Agents)
	require.Equal(t, "prosa", req.ProjectMatch)
	require.Empty(t, req.ProjectMatches)
}
