package panel

import (
	"context"
	"errors"
	"fmt"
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
	"github.com/c3-oss/prosa/internal/diskchoice"
)

type fakeDiskService struct {
	prosav1connect.UnimplementedDiskServiceHandler
	scan      *prosav1.DiskScan
	asked     []string
	items     []*prosav1.ChooseDiskItemsRequest
	parts     []string
	confirmed []*prosav1.ConfirmDiskScanRequest
	refuse    error
}

func (f *fakeDiskService) GetDiskScan(_ context.Context, req *connect.Request[prosav1.GetDiskScanRequest]) (*connect.Response[prosav1.GetDiskScanResponse], error) {
	f.asked = append(f.asked, req.Msg.DeviceId)
	return connect.NewResponse(&prosav1.GetDiskScanResponse{Scan: f.scan}), nil
}

func (f *fakeDiskService) ChooseDiskItems(_ context.Context, req *connect.Request[prosav1.ChooseDiskItemsRequest]) (*connect.Response[prosav1.ChooseDiskItemsResponse], error) {
	f.items = append(f.items, req.Msg)
	return connect.NewResponse(&prosav1.ChooseDiskItemsResponse{}), f.refuse
}

func (f *fakeDiskService) ChooseDiskParts(_ context.Context, req *connect.Request[prosav1.ChooseDiskPartsRequest]) (*connect.Response[prosav1.ChooseDiskPartsResponse], error) {
	f.parts = req.Msg.Parts
	return connect.NewResponse(&prosav1.ChooseDiskPartsResponse{}), f.refuse
}

func (f *fakeDiskService) ConfirmDiskScan(_ context.Context, req *connect.Request[prosav1.ConfirmDiskScanRequest]) (*connect.Response[prosav1.ConfirmDiskScanResponse], error) {
	f.confirmed = append(f.confirmed, req.Msg)
	return connect.NewResponse(&prosav1.ConfirmDiskScanResponse{}), f.refuse
}

const diskAddress = "/devices/dev-1/disk"

func newDiskPanel(t *testing.T, svc *fakeDiskService, devices ...*prosav1.Device) *Panel {
	t.Helper()
	old := pricedPanelSession("s-old", "Fix the <login> page", 10)
	old.StartedAt = timestamppb.New(time.Now().Add(-50 * 24 * time.Hour))
	old.ProjectPath = "/work/storefront"
	p := newPanelWithFakes(t, &fakeSessionsService{listResponse: &prosav1.ListResponse{Sessions: []*prosav1.Session{old}, TotalCount: 1}}, fakeAnalyticsService{}, devices...)
	mux := http.NewServeMux()
	mux.Handle(prosav1connect.NewDiskServiceHandler(svc))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	p.clients.Disk = prosav1connect.NewDiskServiceClient(server.Client(), server.URL)
	return p
}

// scanned has two sessions that can go, one of them only in part, and one that stays.
func scanned() *prosav1.DiskScan {
	ago := func(days int) *timestamppb.Timestamp {
		return timestamppb.New(time.Now().Add(-time.Duration(days) * 24 * time.Hour))
	}
	return &prosav1.DiskScan{
		Id: "scan-1", DeviceId: "dev-1", CreatedAt: timestamppb.Now(), Parts: []string{"agent", "copy"}, DatabaseBytes: 7 << 20,
		Profiles: []*prosav1.DiskProfile{
			{Agent: "claude-code", Profile: "work", Configured: true, Removable: true, Sessions: 5, AgentBytes: 900 << 20, CopyBytes: 90 << 20, SyncedBytes: 660 << 20},
			{Agent: "opencode", Profile: "default", Configured: true, Sessions: 2, AgentBytes: 40 << 20},
		},
		Items: []*prosav1.DiskItem{
			{Number: 1, Agent: "claude-code", Profile: "work", SessionId: "s-old", Sessions: 3, LastActivityAt: ago(50), AgentBytes: 500 << 20, CopyBytes: 50 << 20, ExtraBytes: 20 << 20},
			{Number: 2, Agent: "claude-code", Profile: "work", SessionId: "s-new", Sessions: 1, LastActivityAt: ago(3), AgentBytes: 100 << 20, KeptBytes: 1 << 20, KeptReason: "unsynced", Chosen: true},
			{Number: 3, Agent: "claude-code", Profile: "work", SessionId: "s-busy", Sessions: 1, LastActivityAt: ago(0), KeptBytes: 30 << 20, KeptReason: "recent"},
		},
	}
}

func askDisk(t *testing.T, p *Panel, method, path string, form url.Values, part bool) *httptest.ResponseRecorder {
	t.Helper()
	issued := httptest.NewRecorder()
	require.NoError(t, p.cookie.Issue(issued, "owner@example.com"))
	cookie := issued.Result().Cookies()[0]
	if form != nil && !form.Has("csrf") {
		r := httptest.NewRequest(method, path, nil)
		r.AddCookie(cookie)
		form.Set("csrf", p.csrfFromRequest(r))
	}
	r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if part {
		r.Header.Set("HX-Request", "true")
	}
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	p.mux.ServeHTTP(w, r)
	return w
}

func TestDiskPageShowsWhatIsThereAndWhatCanGo(t *testing.T) {
	svc := &fakeDiskService{scan: scanned()}
	p := newDiskPanel(t, svc)
	page := func(query string) string {
		w := askDisk(t, p, http.MethodGet, diskAddress+query, nil, false)
		require.Equal(t, http.StatusOK, w.Code)
		return w.Body.String()
	}
	body := page("")
	require.Contains(t, body, "Disk space on Laptop")
	require.Contains(t, body, "Fix the &lt;login&gt; page", "the title comes from the sessions of the server")
	require.Contains(t, body, "2 subagents")
	require.Contains(t, body, "s-new", "the server does not know this one, so its ID stands for it")
	require.NotContains(t, body, "s-busy")
	require.Contains(t, body, "Choose all 2, 650 MB")
	require.Contains(t, body, "1 session chosen, 100 MB")
	require.Contains(t, body, "only copies of prosa can go")
	require.Contains(t, body, "1 MB stays: The server does not have its latest version")
	require.Less(t, strings.Index(body, "s-old"), strings.Index(body, "s-new"), "the biggest one leads")

	require.NotContains(t, page("?days=30"), "s-new")
	require.NotContains(t, page("?show=chosen"), "s-old")
	stays := page("?show=stay")
	require.Contains(t, stays, "Used in the last 24 hours")
	require.NotContains(t, stays, `name="go"`)
	require.Contains(t, page("?agent=codex"), "No sessions match these filters.")
	require.Equal(t, http.StatusNotFound, askDisk(t, p, http.MethodGet, "/devices/other/disk", nil, false).Code)
}

func TestDiskPageBeforeAScan(t *testing.T) {
	svc := &fakeDiskService{}
	p := newDiskPanel(t, svc, &prosav1.Device{Id: "host/one", FriendlyName: "Desk"})
	w := askDisk(t, p, http.MethodGet, diskPage("host/one"), nil, false)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, []string{"host/one"}, svc.asked)
	require.Contains(t, w.Body.String(), "Nothing is known yet about the disk of Desk")
	require.Contains(t, w.Body.String(), "prosa disk scan")
}

func TestDiskPageTellsDevicesWithTheSameNameApart(t *testing.T) {
	p := newDiskPanel(t, &fakeDiskService{scan: scanned()},
		&prosav1.Device{Id: "dev-1", FriendlyName: "Laptop"},
		&prosav1.Device{Id: "dev-2", FriendlyName: "Laptop"})
	w := askDisk(t, p, http.MethodGet, diskAddress, nil, false)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "Disk space on Laptop (dev-1)")
	require.Contains(t, w.Body.String(), "Let Laptop (dev-1) remove")
}

func TestDiskTicksAreSentWhenTheyChange(t *testing.T) {
	svc := &fakeDiskService{scan: scanned()}
	p := newDiskPanel(t, svc)
	form := func(more ...string) url.Values {
		out := url.Values{"scan": {"scan-1"}}
		for i := 0; i < len(more); i += 2 {
			out.Add(more[i], more[i+1])
		}
		return out
	}
	w := askDisk(t, p, http.MethodPost, diskAddress+"/choose", form("shown", "1", "shown", "2", "go", "1"), true)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "1 session chosen, 550 MB")
	require.Contains(t, w.Body.String(), `name="selection" value="`+diskchoice.Selection(svc.scan.Parts, []int32{1})+`"`)
	require.Empty(t, w.Header().Get("HX-Refresh"))
	require.NotContains(t, w.Body.String(), "<html")
	require.Len(t, svc.items, 2)
	for _, req := range svc.items {
		require.Equal(t, map[bool][]int32{true: {1}, false: {2}}[req.Chosen], req.Numbers)
	}

	svc.items, svc.scan = nil, scanned()
	w = askDisk(t, p, http.MethodPost, diskAddress+"/choose?days=30&page=2", form("all", "1", "shown", "2"), false)
	require.Equal(t, http.StatusSeeOther, w.Code)
	require.Equal(t, diskAddress+"?days=30&page=2", w.Header().Get("Location"))
	require.Len(t, svc.items, 1, "only the sessions that the filters leave")
	require.Equal(t, []int32{1}, svc.items[0].Numbers)

	svc.items = nil
	stale := form("shown", "1", "go", "1")
	stale.Set("scan", "scan-0")
	w = askDisk(t, p, http.MethodPost, diskAddress+"/choose", stale, true)
	require.Equal(t, diskAddress+"?notice=changed", w.Header().Get("HX-Redirect"), "the page shows an older scan")
	require.Empty(t, svc.items)

	w = askDisk(t, p, http.MethodPost, diskAddress+"/parts", form("part", "agent", "part", "extra"), true)
	require.Equal(t, "true", w.Header().Get("HX-Refresh"))
	require.Equal(t, []string{"agent", "extra"}, svc.parts)
}

func TestDiskChooseAllUsesAgeAtScan(t *testing.T) {
	svc := &fakeDiskService{scan: scanned()}
	at := svc.scan.CreatedAt.AsTime()
	svc.scan.Items[1].Chosen = false
	svc.scan.Items[1].LastActivityAt = timestamppb.New(at.AddDate(0, 0, -7).Add(10 * time.Second))
	p := newDiskPanel(t, svc)
	setNow(t, at)
	page := askDisk(t, p, http.MethodGet, diskAddress+"?days=7", nil, false)
	require.Equal(t, http.StatusOK, page.Code)
	require.NotContains(t, page.Body.String(), "s-new")
	require.Contains(t, page.Body.String(), "Choose this one")

	setNow(t, at.Add(time.Minute))
	form := url.Values{"scan": {"scan-1"}, "all": {"1"}, "shown": {"1"}}
	w := askDisk(t, p, http.MethodPost, diskAddress+"/choose?days=7", form, false)
	require.Equal(t, http.StatusSeeOther, w.Code)
	require.Len(t, svc.items, 1)
	require.Equal(t, []int32{1}, svc.items[0].Numbers)
}

func TestDiskChosenRefreshesTheListAfterUnticking(t *testing.T) {
	svc := &fakeDiskService{scan: scanned()}
	svc.scan.Items = nil
	form := url.Values{"scan": {"scan-1"}}
	id := func(n int) string { return fmt.Sprintf("sid-%03d", n) }
	for n := 1; n <= diskRowsPerPage+2; n++ {
		svc.scan.Items = append(svc.scan.Items, &prosav1.DiskItem{
			Number: int32(n), SessionId: id(n), Agent: "codex", Profile: "default", AgentBytes: 12, Chosen: true, Sessions: 1,
		})
		if n <= diskRowsPerPage {
			form.Add("shown", fmt.Sprint(n))
			if n != 1 {
				form.Add("go", fmt.Sprint(n))
			}
		}
	}
	p := newDiskPanel(t, svc)
	page := func(query string) string {
		w := askDisk(t, p, http.MethodGet, diskAddress+"?show=chosen"+query, nil, false)
		require.Equal(t, http.StatusOK, w.Code)
		return w.Body.String()
	}
	first := page("")
	require.Contains(t, first, id(diskRowsPerPage))
	require.NotContains(t, first, id(diskRowsPerPage+1))
	reply := askDisk(t, p, http.MethodPost, diskAddress+"/choose?show=chosen", form, true)
	require.Equal(t, http.StatusOK, reply.Code)
	require.Equal(t, "true", reply.Header().Get("HX-Refresh"))
	require.Len(t, svc.items, 1)
	require.False(t, svc.items[0].Chosen)
	require.Equal(t, []int32{1}, svc.items[0].Numbers)

	svc.scan.Items[0].Chosen = false
	require.Contains(t, page(""), id(diskRowsPerPage+1), "the first page must now show the session that would be skipped")
	require.Contains(t, page("&page=2"), id(diskRowsPerPage+2))
}

func TestDiskConfirmSendsWhatWasShown(t *testing.T) {
	svc := &fakeDiskService{scan: scanned()}
	svc.scan.Parts = []string{"agent"}
	svc.scan.Items[0].Chosen = true
	svc.scan.Items[0].AgentBytes = 0 // ticked, but no file of the chosen part
	p := newDiskPanel(t, svc)
	selection := diskchoice.Selection(svc.scan.Parts, []int32{2})
	page := askDisk(t, p, http.MethodGet, diskAddress, nil, false)
	require.Contains(t, page.Body.String(), `name="selection" value="`+selection+`"`)
	form := func() url.Values {
		return url.Values{"scan": {"scan-1"}, "items": {"1"}, "bytes": {"104857600"}, "selection": {selection}}
	}

	bad := form()
	bad.Set("csrf", "wrong")
	require.Equal(t, http.StatusForbidden, askDisk(t, p, http.MethodPost, diskAddress+"/confirm", bad, false).Code)
	require.Equal(t, http.StatusMethodNotAllowed, askDisk(t, p, http.MethodGet, diskAddress+"/confirm", nil, false).Code)
	require.Empty(t, svc.confirmed)

	w := askDisk(t, p, http.MethodPost, diskAddress+"/confirm", form(), false)
	require.Equal(t, diskAddress, w.Header().Get("Location"))
	require.True(t, svc.confirmed[0].Confirmed)
	require.EqualValues(t, 1, svc.confirmed[0].Items)
	require.EqualValues(t, 104857600, svc.confirmed[0].Bytes)
	require.Equal(t, selection, svc.confirmed[0].Selection)

	svc.refuse = connect.NewError(connect.CodeAborted, errors.New("the choice has changed since it was shown"))
	w = askDisk(t, p, http.MethodPost, diskAddress+"/confirm", form(), false)
	require.Equal(t, diskAddress+"?notice=changed", w.Header().Get("Location"))
	require.Contains(t, askDisk(t, p, http.MethodGet, w.Header().Get("Location"), nil, false).Body.String(), "Look at it again before you confirm")

	svc.refuse = nil
	askDisk(t, p, http.MethodPost, diskAddress+"/reopen", form(), false)
	require.False(t, svc.confirmed[len(svc.confirmed)-1].Confirmed)
}

func TestDiskPageFollowsTheDevice(t *testing.T) {
	svc := &fakeDiskService{scan: scanned()}
	p := newDiskPanel(t, svc)
	page := func() string {
		return askDisk(t, p, http.MethodGet, diskAddress, nil, false).Body.String()
	}
	live := func(seen string) *httptest.ResponseRecorder {
		return askDisk(t, p, http.MethodGet, diskAddress+"/live?seen="+seen, nil, true)
	}
	svc.scan.ConfirmedAt = timestamppb.Now()
	body := page()
	require.Contains(t, body, "Now remove 1 session on Laptop")
	require.Contains(t, body, "prosa disk apply")
	require.Contains(t, body, "Change the choice")
	require.NotContains(t, body, `name="go"`)
	require.Empty(t, live("scan-1-run").Header().Get("HX-Refresh"))

	svc.scan.StartedAt = timestamppb.Now()
	require.Equal(t, "true", live("scan-1-run").Header().Get("HX-Refresh"))
	require.NotContains(t, page(), "Change the choice")
	require.Contains(t, live("scan-1-going").Body.String(), "0 of 1 session")

	svc.scan.FinishedAt = timestamppb.Now()
	svc.scan.Items[0].Chosen, svc.scan.Items[0].Outcome, svc.scan.Items[0].FreedBytes = true, "removed", 550<<20
	svc.scan.Items[1].Outcome = "changed"
	body = page()
	require.Contains(t, body, "550 MB freed on Laptop")
	require.Contains(t, body, "1 session stayed")
	require.Contains(t, body, "Changed since the scan")
	require.NotContains(t, body, "Fix the")
	body = askDisk(t, p, http.MethodGet, diskAddress+"?show=removed", nil, false).Body.String()
	require.Contains(t, body, "Fix the")
	require.NotContains(t, body, "Changed since the scan")
}
