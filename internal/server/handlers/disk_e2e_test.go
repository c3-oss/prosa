package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/diskchoice"
	"github.com/c3-oss/prosa/internal/server/auth"
)

type diskFixture struct {
	owner, a, b, app prosav1connect.DiskServiceClient
}

type authTransport string

func (a authTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r.Header.Set("Authorization", string(a))
	return http.DefaultTransport.RoundTrip(r)
}

func newDiskFixture(t *testing.T) diskFixture {
	t.Helper()
	ctx := t.Context()
	pool := newHandlersPostgresPool(t, ctx)
	insertDeviceToken(t, ctx, pool, "device-a", "bearer-a")
	_, err := pool.Exec(ctx, `UPDATE devices SET machine_id = 'other'`)
	require.NoError(t, err)
	insertDeviceToken(t, ctx, pool, "device/b", "bearer-b")
	svc := auth.New(pool, "admin-token", "http://panel.test/")
	_, app, err := svc.CreateAppToken(ctx, "widget")
	require.NoError(t, err)
	mux := http.NewServeMux()
	mux.Handle(prosav1connect.NewDiskServiceHandler(NewDiskHandler(pool, "http://panel.test/"), connect.WithInterceptors(auth.Interceptor(svc))))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	as := func(header string) prosav1connect.DiskServiceClient {
		return prosav1connect.NewDiskServiceClient(&http.Client{Transport: authTransport(header)}, server.URL)
	}
	return diskFixture{owner: as("Admin admin-token"), a: as("Bearer bearer-a"), b: as("Bearer bearer-b"), app: as("App " + app)}
}

func aDiskScan() *prosav1.DiskScan {
	return &prosav1.DiskScan{
		DatabaseBytes: 50, OtherBytes: 5,
		Profiles: []*prosav1.DiskProfile{
			{Agent: "claude-code", Profile: "default", Configured: true, Removable: true, Sessions: 3, AgentBytes: 330, CopyBytes: 200, SyncedBytes: 400},
			{Agent: "cursor", Profile: "default", Configured: true, Sessions: 1, AgentBytes: 1000, CopyBytes: 10, SyncedBytes: 10},
		},
		Items: []*prosav1.DiskItem{
			{Number: 1, Agent: "claude-code", Profile: "default", SessionId: "s1", Sessions: 2, AgentBytes: 100, CopyBytes: 100, ExtraBytes: 30},
			{Number: 2, Agent: "claude-code", Profile: "default", SessionId: "s2", Sessions: 1, KeptBytes: 200, KeptReason: "unsynced"},
			{Number: 3, Agent: "cursor", Profile: "default", SessionId: "s3", Sessions: 1, CopyBytes: 10},
		},
	}
}

func (f diskFixture) create(t *testing.T, by prosav1connect.DiskServiceClient) *prosav1.CreateDiskScanResponse {
	t.Helper()
	made, err := by.CreateDiskScan(t.Context(), connect.NewRequest(&prosav1.CreateDiskScanRequest{Scan: aDiskScan()}))
	require.NoError(t, err)
	return made.Msg
}

func (f diskFixture) scan(t *testing.T, device string) *prosav1.DiskScan {
	t.Helper()
	got, err := f.owner.GetDiskScan(t.Context(), connect.NewRequest(&prosav1.GetDiskScanRequest{DeviceId: device}))
	require.NoError(t, err)
	return got.Msg.Scan
}

func diskCalls(ctx context.Context, c prosav1connect.DiskServiceClient, id string) map[string]func() error {
	return map[string]func() error{
		"items": func() error {
			_, err := c.ChooseDiskItems(ctx, connect.NewRequest(&prosav1.ChooseDiskItemsRequest{ScanId: id, Numbers: []int32{1}, Chosen: true}))
			return err
		},
		"parts": func() error {
			_, err := c.ChooseDiskParts(ctx, connect.NewRequest(&prosav1.ChooseDiskPartsRequest{ScanId: id, Parts: []string{"agent"}}))
			return err
		},
		"confirm": func() error {
			_, err := c.ConfirmDiskScan(ctx, connect.NewRequest(&prosav1.ConfirmDiskScanRequest{ScanId: id, Confirmed: true}))
			return err
		},
	}
}

// What leaves a device is the choice of the owner in the panel. The token of a device
// must not be enough to make it.
func TestOnlyTheOwnerChoosesWhatLeaves(t *testing.T) {
	f := newDiskFixture(t)
	ctx := t.Context()
	made := f.create(t, f.a)

	require.Equal(t, prosav1.File_prosa_v1_disk_proto.Services().ByName("DiskService").Methods().Len(), 6,
		"a new call needs a check of who may use it here")
	for name, call := range diskCalls(ctx, f.a, made.Id) {
		require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(call()), "a device: %s", name)
	}
	for name, call := range diskCalls(ctx, f.app, made.Id) {
		require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(call()), "an app: %s", name)
	}
	for _, by := range []prosav1connect.DiskServiceClient{f.owner, f.app} {
		_, err := by.CreateDiskScan(ctx, connect.NewRequest(&prosav1.CreateDiskScanRequest{Scan: aDiskScan()}))
		require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
		_, err = by.ReportDiskScan(ctx, connect.NewRequest(&prosav1.ReportDiskScanRequest{ScanId: made.Id}))
		require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	}
	_, err := f.app.GetDiskScan(ctx, connect.NewRequest(&prosav1.GetDiskScanRequest{DeviceId: "device-a"}))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
}

func TestADeviceOnlyReachesItsOwnDiskScan(t *testing.T) {
	f := newDiskFixture(t)
	ctx := t.Context()
	made := f.create(t, f.a)

	_, err := f.b.GetDiskScan(ctx, connect.NewRequest(&prosav1.GetDiskScanRequest{DeviceId: "device-a"}))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	none, err := f.b.GetDiskScan(ctx, connect.NewRequest(&prosav1.GetDiskScanRequest{}))
	require.NoError(t, err)
	require.Nil(t, none.Msg.Scan)
	require.Equal(t, "http://panel.test/devices/device%2Fb/disk", none.Msg.Url)

	require.NoError(t, diskCalls(ctx, f.owner, made.Id)["items"]())
	_, err = f.owner.ConfirmDiskScan(ctx, connect.NewRequest(&prosav1.ConfirmDiskScanRequest{
		ScanId: made.Id, Confirmed: true, Items: 1, Bytes: 200,
		Selection: diskchoice.Selection([]string{"agent", "copy"}, []int32{1}),
	}))
	require.NoError(t, err)
	_, err = f.b.ReportDiskScan(ctx, connect.NewRequest(&prosav1.ReportDiskScanRequest{ScanId: made.Id}))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
}

func TestDiskScanFromTheDeviceAndBack(t *testing.T) {
	f := newDiskFixture(t)
	ctx := t.Context()
	made := f.create(t, f.a)
	require.Equal(t, "http://panel.test/devices/device-a/disk", made.Url)

	scan := f.scan(t, "device-a")
	require.Equal(t, made.Id, scan.Id)
	require.Equal(t, []string{"agent", "copy"}, scan.Parts, "what the server does not have stays unless it is asked for")
	require.Len(t, scan.Profiles, 2)
	require.True(t, scan.Profiles[0].Removable)
	require.EqualValues(t, 400, scan.Profiles[0].SyncedBytes)
	require.Len(t, scan.Items, 3)
	require.Equal(t, "unsynced", scan.Items[1].KeptReason)
	require.EqualValues(t, 50, scan.DatabaseBytes)

	report := func(finished bool, results ...*prosav1.DiskResult) error {
		_, err := f.a.ReportDiskScan(ctx, connect.NewRequest(&prosav1.ReportDiskScanRequest{
			ScanId: made.Id, ConfirmedAt: scan.ConfirmedAt, Results: results, Finished: finished,
		}))
		return err
	}
	confirm := func(bytes int64, numbers ...int32) error {
		_, err := f.owner.ConfirmDiskScan(ctx, connect.NewRequest(&prosav1.ConfirmDiskScanRequest{
			ScanId: made.Id, Confirmed: true, Items: int64(len(numbers)), Bytes: bytes,
			Selection: diskchoice.Selection(scan.Parts, numbers),
		}))
		return err
	}
	reopen := func() error {
		_, err := f.owner.ConfirmDiskScan(ctx, connect.NewRequest(&prosav1.ConfirmDiskScanRequest{ScanId: made.Id}))
		return err
	}
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(report(false)), "nothing is confirmed yet")
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(confirm(0)), "nothing is chosen yet")

	_, err := f.owner.ChooseDiskItems(ctx, connect.NewRequest(&prosav1.ChooseDiskItemsRequest{ScanId: made.Id, Numbers: []int32{1, 2, 3}, Chosen: true}))
	require.NoError(t, err)
	scan = f.scan(t, "device-a")
	require.True(t, scan.Items[0].Chosen)
	require.False(t, scan.Items[1].Chosen, "nothing of it can go")
	require.True(t, scan.Items[2].Chosen)

	require.Equal(t, connect.CodeAborted, connect.CodeOf(confirm(200, 1, 3)), "the owner saw another number")
	_, err = f.owner.ChooseDiskParts(ctx, connect.NewRequest(&prosav1.ChooseDiskPartsRequest{ScanId: made.Id, Parts: []string{"extra", "agent"}}))
	require.NoError(t, err)
	_, err = f.owner.ChooseDiskParts(ctx, connect.NewRequest(&prosav1.ChooseDiskPartsRequest{ScanId: made.Id, Parts: []string{"home"}}))
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	scan = f.scan(t, "device-a")
	require.NoError(t, confirm(130, 1), "only the copy of the third could go")

	for _, call := range diskCalls(ctx, f.owner, made.Id) {
		require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(call()), "a confirmed choice does not change")
	}
	require.NoError(t, reopen())
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(report(false)), "it was taken back")
	require.NoError(t, confirm(130, 1))
	require.Equal(t, connect.CodeAborted, connect.CodeOf(report(false)), "the device does not say what it acts on")
	first := f.scan(t, "device-a")
	require.NoError(t, reopen())
	require.NoError(t, confirm(130, 1))
	scan = first
	require.Equal(t, connect.CodeAborted, connect.CodeOf(report(false)), "it was confirmed again since")
	scan = f.scan(t, "device-a")
	require.Nil(t, scan.StartedAt)

	require.NoError(t, report(false))
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(reopen()), "the device has begun")
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(report(false, &prosav1.DiskResult{Number: 1, Outcome: "eaten"})))
	require.NoError(t, report(true, &prosav1.DiskResult{Number: 1, Outcome: "removed", FreedBytes: 130}, &prosav1.DiskResult{Number: 2, Outcome: "removed", FreedBytes: 9}))
	scan = f.scan(t, "device-a")
	require.NotNil(t, scan.StartedAt)
	require.NotNil(t, scan.FinishedAt)
	require.Equal(t, "removed", scan.Items[0].Outcome)
	require.EqualValues(t, 130, scan.Items[0].FreedBytes)
	require.Empty(t, scan.Items[1].Outcome, "it was never chosen")
}

func TestDiskConfirmationRejectsAnotherChoiceWithTheSameTotals(t *testing.T) {
	f := newDiskFixture(t)
	ctx := t.Context()
	scan := aDiskScan()
	scan.Items[2].CopyBytes = scan.Items[0].CopyBytes
	made, err := f.a.CreateDiskScan(ctx, connect.NewRequest(&prosav1.CreateDiskScanRequest{Scan: scan}))
	require.NoError(t, err)
	id := made.Msg.Id
	choose := func(number int32, chosen bool) {
		t.Helper()
		_, err := f.owner.ChooseDiskItems(ctx, connect.NewRequest(&prosav1.ChooseDiskItemsRequest{
			ScanId: id, Numbers: []int32{number}, Chosen: chosen,
		}))
		require.NoError(t, err)
	}
	part := func(name string) {
		t.Helper()
		_, err := f.owner.ChooseDiskParts(ctx, connect.NewRequest(&prosav1.ChooseDiskPartsRequest{ScanId: id, Parts: []string{name}}))
		require.NoError(t, err)
	}
	confirm := func(selection string) error {
		_, err := f.owner.ConfirmDiskScan(ctx, connect.NewRequest(&prosav1.ConfirmDiskScanRequest{
			ScanId: id, Confirmed: true, Items: 1, Bytes: 100, Selection: selection,
		}))
		return err
	}

	choose(1, true)
	part("copy")
	shown := diskchoice.Selection([]string{"copy"}, []int32{1})
	require.Equal(t, connect.CodeAborted, connect.CodeOf(confirm("")), "a confirmation without a selection")
	part("agent")
	require.Equal(t, connect.CodeAborted, connect.CodeOf(confirm(shown)), "the original is the same size as the copy")
	part("copy")
	choose(1, false)
	choose(3, true)
	require.Equal(t, connect.CodeAborted, connect.CodeOf(confirm(shown)), "another session has the same size")
	require.Nil(t, f.scan(t, "device-a").ConfirmedAt)
	require.NoError(t, confirm(diskchoice.Selection([]string{"copy"}, []int32{3})))
}

func TestANewDiskScanReplacesTheLastOne(t *testing.T) {
	f := newDiskFixture(t)
	ctx := t.Context()
	old, other := f.create(t, f.a), f.create(t, f.b)
	made := f.create(t, f.a)
	require.NotEqual(t, old.Id, made.Id)
	require.Equal(t, old.Url, made.Url)
	for name, call := range diskCalls(ctx, f.owner, old.Id) {
		require.Equal(t, connect.CodeNotFound, connect.CodeOf(call()), name)
	}
	require.Equal(t, made.Id, f.scan(t, "device-a").Id)
	require.Equal(t, other.Id, f.scan(t, "device/b").Id)
	require.Nil(t, f.scan(t, "nobody"))
}

func TestADiskScanIsChecked(t *testing.T) {
	f := newDiskFixture(t)
	for name, spoil := range map[string]func(*prosav1.DiskScan){
		"number twice":  func(s *prosav1.DiskScan) { s.Items[1].Number = 1 },
		"no number":     func(s *prosav1.DiskScan) { s.Items[1].Number = 0 },
		"no session":    func(s *prosav1.DiskScan) { s.Items[1].SessionId = "" },
		"negative size": func(s *prosav1.DiskScan) { s.Items[1].CopyBytes = -1 },
	} {
		scan := aDiskScan()
		spoil(scan)
		_, err := f.a.CreateDiskScan(t.Context(), connect.NewRequest(&prosav1.CreateDiskScanRequest{Scan: scan}))
		require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), name)
	}
	_, err := f.a.CreateDiskScan(t.Context(), connect.NewRequest(&prosav1.CreateDiskScanRequest{}))
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}
