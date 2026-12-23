package panel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/pkg/session"
)

func TestProfilesListsEveryPairBesideTheOverview(t *testing.T) {
	p := newAtlasPanel(t, nil)
	body := getPage(t, p, "/profiles")
	for _, want := range []string{
		`action="/profiles"`, ">Active profiles<", ">Sessions outside default<", "1 of 6", ">17%<",
		">Sessions per profile<", `data-chart="profile-trend"`, ">Codex / default<", ">Codex / work<", ">Claude Code / default<",
		">Tokens and spend per profile<",
		`href="/profiles?agent=codex&amp;last=30d&amp;profile=work"`,
	} {
		require.Contains(t, body, want)
	}
	require.Contains(t, body, `href="/profiles?last=30d" aria-current="true"`)
	require.NotContains(t, body, "Show by device", "there is one device")
}

func TestProfilesByDeviceNeedTwo(t *testing.T) {
	sessions := atlasSessions()
	sessions[1].DeviceId = "dev-2"
	p := newPanelWithFakeSessions(t, fakeSessionsService{listResponse: &prosav1.ListResponse{Sessions: sessions, TotalCount: int64(len(sessions))}})
	body := getPage(t, p, "/profiles")
	for _, want := range []string{">Show by device<", "/sessions?device=dev-1&amp;last=30d", "/sessions?agent=codex&amp;device=dev-1&amp;last=30d&amp;profile=work"} {
		require.Contains(t, body, want)
	}
}

func TestProfileDetailCoversOnePair(t *testing.T) {
	p := newAtlasPanel(t, nil)
	body := getPage(t, p, "/profiles?agent=codex&profile=default")
	for _, want := range []string{
		"<title>Codex / default · prosa</title>", "Codex on Laptop.", "Your busiest profile of 3.", "67% of all sessions",
		`data-chart="profile-projects"`, "prompt three", "prompt four", `href="/projects/acme/anvil?agent=codex&amp;last=30d&amp;profile=default"`,
		"/sessions?agent=codex&amp;last=30d&amp;profile=default&amp;session=three",
		`href="/profiles?agent=codex&amp;last=30d&amp;profile=default" aria-current="true"`,
		`<input type="hidden" name="agent" value="codex">`, `<input type="hidden" name="profile" value="default">`,
	} {
		require.Contains(t, body, want)
	}
	require.NotContains(t, body, "prompt one<", "another profile's session")
	require.NotContains(t, body, "prompt one-child", "subagents stay out of the latest sessions")
	require.NotContains(t, body, `data-param="profile"`, "the list picks the profile")
	require.Contains(t, body, `href="/profiles?agent=claude-code&amp;last=30d&amp;profile=default"`, "the list keeps the other profiles")

	body = getPage(t, p, "/profiles?agent=codex&profile=missing")
	require.Contains(t, body, "Nothing ran with this profile in this window.")
	require.Contains(t, getPage(t, p, "/profiles?profile=missing&agent=codex&agent=claude-code"), "Clear the filters")
}

func TestProfilesFilterTheList(t *testing.T) {
	p := newAtlasPanel(t, nil)
	body := getPage(t, p, "/profiles?agent=codex&agent=claude-code&profile=default&project=rocket")
	require.Contains(t, body, `name="agent" value="codex" checked`)
	require.NotContains(t, body, ">Codex / work<")
	require.Contains(t, body, "/profiles?agent=codex&amp;last=30d&amp;profile=default&amp;project=rocket")
	require.NotContains(t, body, "Not used in this window")
}

func TestProfileListKeepsQuietProfiles(t *testing.T) {
	t.Parallel()
	busy, idle := profileKey{"codex", "work"}, profileKey{"gemini", "default"}
	facts := []*fact{testFact("a", "github.com/a/x", time.Now().Add(-time.Hour), 0, 1)}
	facts[0].Profile = "work"
	last := map[profileKey]time.Time{busy: time.Now(), idle: time.Now().AddDate(0, -2, 0)}
	list, quiet := profileList(en, groupFacts(facts, profileOf, profilesByName(en)), last, &busy, func(k profileKey) string { return k.Profile })
	require.Len(t, list, 1)
	require.True(t, list[0].Current)
	require.Len(t, quiet, 1)
	require.Equal(t, "default", quiet[0].Name)
	require.Contains(t, quiet[0].Note, "Gemini, ")
	require.Len(t, last, 2)
}

func TestProfilesOverviewKeepsCostCoverage(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(-time.Hour)
	usd := 1.25
	priced, unpriced := testFact("a", "github.com/a/x", at, 0, 1000), testFact("b", "github.com/a/x", at, 0, 100)
	priced.Cost = session.CostSummary{USD: &usd, Status: session.CostCalculated, PricedTokens: 1000}
	unpriced.Cost = session.CostSummary{Status: session.CostUnavailable, UnpricedTokens: 100}
	win := factWindow{Since: at.Add(-24 * time.Hour), Until: time.Now()}
	v := newProfilesOverview(en, selection{Facts: []*fact{priced, unpriced}}, selection{}, win, nil, func(profileKey) string { return "/" }, url.Values{"last": {"30d"}})
	require.Equal(t, "$1.25", v.Figures[3].Value)
	require.Equal(t, "$1.25 (partial)", v.Figures[3].Title)
	require.Contains(t, v.Figures[3].Note, "9% of tokens have no price")
	require.Equal(t, "$1.25 (partial)", v.Devices[0].SpendFull)
}

func TestFleetTrendFoldsTheTail(t *testing.T) {
	t.Parallel()
	now := time.Now()
	var facts []*fact
	var series []fleetSeries
	for i := range 11 {
		f := testFact(string(rune('a'+i)), "github.com/a/x", now.Add(-time.Hour), 0, 1)
		facts = append(facts, f)
		series = append(series, fleetSeries{Name: f.ID, Class: seriesClass(i), Facts: []*fact{f}})
	}
	out := fleetTrend(en, facts, now.AddDate(0, 0, -7), now, series)
	require.Len(t, out.Legend, fleetSeriesLimit+1)
	require.Equal(t, "4 others", out.Legend[fleetSeriesLimit].Name)
	require.Equal(t, "4", out.Legend[fleetSeriesLimit].Value)
	var total float64
	for _, d := range out.Chart.Datasets {
		total += sum(d.Values)
	}
	require.Equal(t, 11.0, total)
	require.Len(t, series, 11)
	require.Len(t, series[fleetSeriesLimit].Facts, 1, "the caller's series stay as they were")
}

type fleetDevices struct {
	prosav1connect.UnimplementedDevicesServiceHandler
	devices []*prosav1.Device
	calls   *[]string
}

func (s fleetDevices) List(context.Context, *connect.Request[prosav1.DevicesServiceListRequest]) (*connect.Response[prosav1.DevicesServiceListResponse], error) {
	return connect.NewResponse(&prosav1.DevicesServiceListResponse{Devices: s.devices}), nil
}

func (s fleetDevices) Rename(_ context.Context, req *connect.Request[prosav1.RenameRequest]) (*connect.Response[prosav1.RenameResponse], error) {
	*s.calls = append(*s.calls, "rename "+req.Msg.Id+" "+req.Msg.FriendlyName)
	return connect.NewResponse(&prosav1.RenameResponse{}), nil
}

func (s fleetDevices) Revoke(_ context.Context, req *connect.Request[prosav1.RevokeRequest]) (*connect.Response[prosav1.RevokeResponse], error) {
	*s.calls = append(*s.calls, "revoke "+req.Msg.Id)
	return connect.NewResponse(&prosav1.RevokeResponse{}), nil
}

func newFleetPanel(t *testing.T, calls *[]string, devices ...*prosav1.Device) *Panel {
	t.Helper()
	mux := http.NewServeMux()
	list := &prosav1.ListResponse{Sessions: atlasSessions()}
	list.TotalCount = int64(len(list.Sessions))
	mux.Handle(prosav1connect.NewSessionsServiceHandler(fakeSessionsService{listResponse: list}))
	mux.Handle(prosav1connect.NewDevicesServiceHandler(fleetDevices{devices: devices, calls: calls}))
	upstream := httptest.NewServer(mux)
	t.Cleanup(upstream.Close)
	p, err := New(Config{
		ServerURL: upstream.URL, AdminToken: "secret", ListenAddr: ":0", PublicBaseURL: "http://panel.test",
		CookieKey: strings.Repeat("0123456789abcdef", 4), OwnerEmails: []string{"owner@example.com"},
	})
	require.NoError(t, err)
	return p
}

func TestNoDevicesSayHowToConnectOne(t *testing.T) {
	p := newFleetPanel(t, nil)
	require.Contains(t, getPage(t, p, "/devices"), "prosa setup --server &lt;address&gt;")
	p.cfg.SyncURL = "https://prosa.example.com"
	require.Contains(t, getPage(t, p, "/devices"), "prosa setup --server https://prosa.example.com")
	require.NotContains(t, getPage(t, p, "/"), "Connect your computer", "there are sessions")
}

func TestDevicesShowWhatEachMachineSent(t *testing.T) {
	seen := timestamppb.New(time.Now().Add(-2 * time.Hour))
	p := newFleetPanel(
		t, nil,
		&prosav1.Device{Id: "dev-9", FriendlyName: "Old box", Hostname: "old.local", Revoked: true, LastSync: timestamppb.Now()},
		&prosav1.Device{Id: "dev-1", FriendlyName: "Laptop", Hostname: "laptop.local", LastSync: seen, FingerprintedAt: seen, Sessions: 6},
		&prosav1.Device{Id: "dev-2", Hostname: "new.local"},
	)
	body := getPage(t, p, "/devices")
	for _, want := range []string{
		`href="/devices?device=dev-1&amp;last=30d" aria-current="true"`, `<h1>Laptop</h1>`, "synced 2h ago", "laptop.local", "never synced",
		"/sessions?device=dev-1&amp;last=all", `data-chart="dev-1"`, "prompt one", `href="/projects/acme/rocket?device=dev-1&amp;last=30d"`,
		`href="/profiles?agent=codex&amp;device=dev-1&amp;last=30d&amp;profile=default"`,
		`action="/devices/dev-1/rename"`, `action="/devices/dev-1/revoke"`,
	} {
		require.Contains(t, body, want)
	}
	require.NotContains(t, body, "dev-9/rename", "one device at a time")
	require.Less(t, strings.Index(body, `device=dev-2&amp;last=30d"`), strings.Index(body, `device=dev-9&amp;last=30d"`), "revoked devices come last")

	body = getPage(t, p, "/devices?device=dev-9")
	require.Contains(t, body, `href="/devices?device=dev-9&amp;last=30d" aria-current="true"`)
	require.Contains(t, body, `href="/devices?device=dev-9&amp;last=7d"`, "a window keeps the device")
	require.Contains(t, getPage(t, p, "/devices"), `href="/devices?device=dev-1&amp;last=7d"`, "also the one that came up by itself")
	require.Contains(t, body, "No sessions from this device in this window.")
	require.Contains(t, body, `action="/devices/dev-9/rename"`)
	require.NotContains(t, body, `action="/devices/dev-9/revoke"`)
	require.Contains(t, getPage(t, p, "/devices?notice=updated"), "Device updated.")
	require.Contains(t, getPage(t, newFleetPanel(t, nil), "/devices"), "Connect your computer")
}

func TestDevicesWithOneNameAreToldApart(t *testing.T) {
	p := newFleetPanel(t, nil, &prosav1.Device{Id: "aaaa1111-x", Hostname: "laptop"}, &prosav1.Device{Id: "bbbb2222-x", FriendlyName: "laptop"})
	for id, name := range map[string]string{"aaaa1111-x": "laptop (aaaa1111)", "bbbb2222-x": "laptop (bbbb2222)"} {
		body := getPage(t, p, "/devices?device="+id)
		require.Contains(t, body, "<h1>"+name+"</h1>")
		require.Contains(t, body, `data-confirm="Revoke `+name+`?`)
	}
	require.Contains(t, getPage(t, p, "/devices?device=bbbb2222-x"), `name="friendly_name" value="laptop"`, "renaming starts from the name alone")
}

func TestProfileTableLinksKeepTheFilters(t *testing.T) {
	f := testFact("one", "git@github.com:acme/rocket.git", time.Now().Add(-time.Hour), time.Minute, 1)
	f.DeviceID, f.Profile = "dev-1", "work"
	rows := profileDevices(en, []*fact{f}, nil, url.Values{"last": {"7d"}, "project": {"acme"}, "agent": {"codex", "gemini"}})
	require.Equal(t, "/sessions?agent=codex&agent=gemini&device=dev-1&last=7d&project=acme", rows[0].DeviceURL)
	require.Equal(t, "/sessions?agent=codex&device=dev-1&last=7d&project=acme", rows[0].AgentURL)
	require.Equal(t, "/sessions?agent=codex&device=dev-1&last=7d&profile=work&project=acme", rows[0].ProfileURL)
}

func TestDeviceActionsNeedTheToken(t *testing.T) {
	var calls []string
	p := newFleetPanel(t, &calls, &prosav1.Device{Id: "dev-1", FriendlyName: "Laptop"})
	cookie := cookieFor(t, p, "owner@example.com")
	post := func(path string, form url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		p.mux.ServeHTTP(rec, req)
		return rec
	}
	require.Equal(t, http.StatusForbidden, post("/devices/dev-1/revoke", nil).Code)
	require.Empty(t, calls)

	body := getPageWith(t, p, "/devices", cookie)
	_, token, _ := strings.Cut(body, `name="csrf" value="`)
	token, _, _ = strings.Cut(token, `"`)
	rec := post("/devices/dev-1/rename", url.Values{"csrf": {token}, "friendly_name": {" Desk "}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Equal(t, "/devices?notice=updated&device=dev-1", rec.Header().Get("Location"))
	rec = post("/devices/dev-1/rename", url.Values{"csrf": {token}, "friendly_name": {" "}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Contains(t, getPageWith(t, p, rec.Header().Get("Location"), cookie), "Write a name for the device.")
	require.Equal(t, http.StatusSeeOther, post("/devices/dev-1/revoke", url.Values{"csrf": {token}}).Code)
	require.Equal(t, []string{"rename dev-1 Desk", "revoke dev-1"}, calls)
}

func getPageWith(t *testing.T, p *Panel, target string, cookie *http.Cookie) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	return rec.Body.String()
}
