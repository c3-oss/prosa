package panel

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/i18n"
)

type fakeStorageService struct {
	prosav1connect.UnimplementedStorageServiceHandler
	storage  *prosav1.GetStorageResponse
	started  []*prosav1.StartStorageJobRequest
	states   []*prosav1.SetStorageJobStateRequest
	routines []*prosav1.SetStorageRoutineRequest
	given    []string // sessions whose files were given up
	accepted []string
	chosen   []string
	refuse   error
	away     error
	plan     *prosav1.PlanStorageMoveResponse
	steps    []*prosav1.StorageTestStep
}

func (f *fakeStorageService) PlanStorageMove(context.Context, *connect.Request[prosav1.PlanStorageMoveRequest]) (*connect.Response[prosav1.PlanStorageMoveResponse], error) {
	return connect.NewResponse(f.plan), f.refuse
}

func (f *fakeStorageService) TestStoragePlace(context.Context, *connect.Request[prosav1.TestStoragePlaceRequest]) (*connect.Response[prosav1.TestStoragePlaceResponse], error) {
	return connect.NewResponse(&prosav1.TestStoragePlaceResponse{Steps: f.steps}), nil
}

func (f *fakeStorageService) GetStorage(context.Context, *connect.Request[prosav1.GetStorageRequest]) (*connect.Response[prosav1.GetStorageResponse], error) {
	return connect.NewResponse(f.storage), f.away
}

func (f *fakeStorageService) GetStorageJob(context.Context, *connect.Request[prosav1.GetStorageJobRequest]) (*connect.Response[prosav1.GetStorageJobResponse], error) {
	return connect.NewResponse(&prosav1.GetStorageJobResponse{Job: f.storage.Job}), nil
}

func (f *fakeStorageService) StartStorageJob(_ context.Context, req *connect.Request[prosav1.StartStorageJobRequest]) (*connect.Response[prosav1.StartStorageJobResponse], error) {
	f.started = append(f.started, req.Msg)
	return connect.NewResponse(&prosav1.StartStorageJobResponse{}), f.refuse
}

func (f *fakeStorageService) SetStorageJobState(_ context.Context, req *connect.Request[prosav1.SetStorageJobStateRequest]) (*connect.Response[prosav1.SetStorageJobStateResponse], error) {
	f.states = append(f.states, req.Msg)
	return connect.NewResponse(&prosav1.SetStorageJobStateResponse{}), f.refuse
}

func (f *fakeStorageService) SetStorageRoutine(_ context.Context, req *connect.Request[prosav1.SetStorageRoutineRequest]) (*connect.Response[prosav1.SetStorageRoutineResponse], error) {
	f.routines = append(f.routines, req.Msg)
	return connect.NewResponse(&prosav1.SetStorageRoutineResponse{}), f.refuse
}

func (f *fakeStorageService) AcceptStorageLoss(_ context.Context, req *connect.Request[prosav1.AcceptStorageLossRequest]) (*connect.Response[prosav1.AcceptStorageLossResponse], error) {
	f.given = append(f.given, req.Msg.SessionIds...)
	return connect.NewResponse(&prosav1.AcceptStorageLossResponse{}), f.refuse
}

func (f *fakeStorageService) AcceptStoragePlace(_ context.Context, req *connect.Request[prosav1.AcceptStoragePlaceRequest]) (*connect.Response[prosav1.AcceptStoragePlaceResponse], error) {
	f.accepted = append(f.accepted, req.Msg.Name)
	return connect.NewResponse(&prosav1.AcceptStoragePlaceResponse{}), f.refuse
}

func (f *fakeStorageService) ChooseStoragePlace(_ context.Context, req *connect.Request[prosav1.ChooseStoragePlaceRequest]) (*connect.Response[prosav1.ChooseStoragePlaceResponse], error) {
	f.chosen = append(f.chosen, req.Msg.Name)
	return connect.NewResponse(&prosav1.ChooseStoragePlaceResponse{}), f.refuse
}

func newStoragePanel(t *testing.T, svc *fakeStorageService) *Panel {
	t.Helper()
	p := newPanelWithFakeSessions(t, &fakeSessionsService{})
	mux := http.NewServeMux()
	mux.Handle(prosav1connect.NewStorageServiceHandler(svc))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	p.clients.Storage = prosav1connect.NewStorageServiceClient(server.Client(), server.URL)
	return p
}

func askStorage(t *testing.T, p *Panel, method, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	issued := httptest.NewRecorder()
	require.NoError(t, p.cookie.Issue(issued, "owner@example.com", ""))
	r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(issued.Result().Cookies()[0])
	if form != nil && form.Get("csrf") == "" {
		form.Set("csrf", p.csrfFromRequest(r))
		r = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(issued.Result().Cookies()[0])
	}
	w := httptest.NewRecorder()
	p.mux.ServeHTTP(w, r)
	return w
}

// stored is a folder with some files, that a check has looked at.
func stored() *prosav1.GetStorageResponse {
	return &prosav1.GetStorageResponse{
		Places:  []*prosav1.StoragePlace{{Name: "main", Kind: "Folder", Where: "/data/raw", Address: "file:///data/raw", Main: true, Current: true, Files: 12, StoredBytes: 5 << 20, FreeBytes: proto.Int64(3 << 30)}},
		Checks:  []*prosav1.StorageJob{{Id: 1, Kind: "check", State: "done", DoneFiles: 12, TotalFiles: 12, FinishedAt: timestamppb.New(time.Now().Add(-50 * time.Hour)), Busy: durationpb.New(time.Minute)}},
		Routine: &prosav1.StorageRoutine{Every: "month", Reads: "near", Next: timestamppb.New(time.Now().Add(28 * 24 * time.Hour))},
	}
}

func storageText(t *testing.T, now *prosav1.GetStorageResponse, path string) string {
	t.Helper()
	w := askStorage(t, newStoragePanel(t, &fakeStorageService{storage: now}), http.MethodGet, path, nil)
	require.Equal(t, http.StatusOK, w.Code)
	return w.Body.String()
}

func storageRefusal(t *testing.T, kind string) error {
	t.Helper()
	refuse := connect.NewError(connect.CodeFailedPrecondition, errors.New(kind))
	detail, err := connect.NewErrorDetail(&prosav1.StorageTrouble{Kind: kind, Say: "The server says why."})
	require.NoError(t, err)
	refuse.AddDetail(detail)
	return refuse
}

func TestStorageSaysOnlyWhatWasLookedAt(t *testing.T) {
	now := stored()
	page := func() string { return storageText(t, now, "/settings/storage") }
	for _, want := range []string{"All 12 files are intact", "Checked 2d ago.", "Folder on this server", "/data/raw", "5 MB used, 3 GB free", "Every month"} {
		require.Contains(t, page(), want)
	}
	require.Contains(t, page(), `class="btn btn-primary head-action" href="/settings/storage/change"`)
	require.NotContains(t, page(), "Old copies")
	now.NewerFiles = true
	require.Contains(t, page(), "Checked 2d ago, and newer ones when they arrived.")

	now.Checks[0].UnreadFiles = 12
	require.Contains(t, page(), "All 12 files are there")
	require.NotContains(t, page(), "intact")

	// A check that could not look at some files does not speak for all of them.
	now.Checks = append([]*prosav1.StorageJob{{Kind: "check", State: "done", DoneFiles: 12, MissedFiles: 4, FinishedAt: timestamppb.Now()}}, now.Checks...)
	require.Contains(t, page(), "Checked 2d ago")
	now.Checks = nil
	require.Contains(t, page(), "12 files are stored")
	require.Contains(t, page(), "prosa has not checked them yet.")

	now.LastMove = &prosav1.StorageJob{Kind: "move", State: "done", DoneFiles: 12, FinishedAt: timestamppb.Now(), Place: "main"}
	require.Contains(t, page(), "All 12 files are now in the folder /data/raw")
	require.Contains(t, page(), `class="btn head-action"`, "nobody moves twice in a row")

	now.Places[0].Files = 0
	require.Contains(t, page(), "No files yet")
	require.Contains(t, page(), "<code>prosa sync</code>")
}

func TestStorageSaysWhatIsWrong(t *testing.T) {
	now := stored()
	page := func() string { return storageText(t, now, "/settings/storage") }
	at := now.Places[0]
	at.Trouble = &prosav1.StorageTrouble{Kind: "unmarked", Say: "The mark is missing."}
	require.Contains(t, page(), "The folder answers, but the files are not there. The disk may not be mounted.")
	require.Contains(t, page(), "Use this folder anyway")
	require.Contains(t, page(), "The mark is missing.")
	require.Contains(t, page(), `hx-get="/settings/storage/live?seen=`, "it notices by itself that the disk is back")
	require.Contains(t, page(), `class="btn head-action"`, "another storage is not the first thing to think of")

	at.Trouble = &prosav1.StorageTrouble{Kind: "full"}
	require.Contains(t, page(), "The storage is full")
	require.Contains(t, page(), "New sessions wait on their devices until this is solved.")
	require.Contains(t, page(), `class="btn btn-primary head-action"`)
	require.NotContains(t, page(), "anyway")

	at.Trouble = nil
	now.Places = append(now.Places, &prosav1.StoragePlace{Name: "old", Kind: "MinIO", Files: 3, Trouble: &prosav1.StorageTrouble{Kind: "unreachable"}})
	require.Contains(t, page(), "3 files are in MinIO. New ones are not affected.")

	now.Places = now.Places[:1]
	now.RoomLow, now.RoomDays = true, proto.Int64(20)
	require.Contains(t, page(), "The storage is almost full")
	require.Contains(t, page(), "3 GB free, enough for about 2 weeks.")
	require.Contains(t, page(), "All 12 files are intact", "that is still so")
	now.Places = append(now.Places, &prosav1.StoragePlace{Files: 4, Address: "file:///old", Trouble: &prosav1.StorageTrouble{Kind: "unset"}})
	require.Contains(t, page(), "4 files are in a storage that is not set up anymore")
	now.Trouble, now.Places = &prosav1.StorageTrouble{Kind: "unset"}, nil
	require.Contains(t, page(), "New sessions wait on their devices")

	p := newStoragePanel(t, &fakeStorageService{away: errors.New("no")})
	w := askStorage(t, p, http.MethodGet, "/settings/storage", nil)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "Storage did not load.")
}

func TestStorageTellsWhichFilesAreNotWell(t *testing.T) {
	asked := timestamppb.New(time.Now().Add(-48 * time.Hour))
	now := stored()
	now.Problems, now.ProblemCount = []*prosav1.StorageProblem{{SessionId: "s1", Kind: "damaged"}, {SessionId: "s2", Kind: "missing"}}, 2
	now.Places[0].BadFiles = 2
	page := func() string { return storageText(t, now, "/settings/storage") }
	require.Contains(t, page(), "2 of 12 files are damaged or missing")
	require.Contains(t, page(), "You can still read these sessions.")
	require.Contains(t, page(), "It sends the 2 files again, if it still has them.")
	require.Contains(t, page(), "<code>prosa sync</code>")
	require.NotContains(t, page(), "Accept the loss", "a device may still have them")

	now.Problems[0].ToldAt, now.Problems[1].ToldAt = asked, asked
	require.Contains(t, page(), "The sync 2d ago did not bring them.")
	now.Problems[0].AskedAt, now.Problems[1].AskedAt = asked, asked
	require.Contains(t, page(), "A second sync has not brought them so far.")

	now.Places[0].Trouble = &prosav1.StorageTrouble{Kind: "unreachable"}
	require.Contains(t, page(), "The storage does not answer")
	require.Contains(t, page(), "2 of 12 files are damaged or missing")
	require.NotContains(t, page(), "<code>prosa sync</code>", "a device cannot send anything now")
	now.Places[0].Trouble = nil

	now.Problems[0].NoSender = "asked"
	require.Contains(t, page(), "Nobody can send this file again")
	require.Contains(t, page(), "Accept the loss")
	require.Contains(t, page(), `name="session" value="s1"`)
	require.NotContains(t, page(), `name="session" value="s2"`)
	now.Problems[0].NoSender, now.Problems[1].NoSender = "revoked", "silent"
	require.Contains(t, page(), "Nobody can send these 2 files again")
	require.Contains(t, page(), "may not send anything anymore.")
	require.Contains(t, page(), "has sent nothing for over a month.")
	require.NotContains(t, page(), "<code>prosa sync</code>")

	now.Losses, now.LossCount, now.Problems, now.ProblemCount = now.Problems, 2, nil, 0
	now.Losses[0].AcceptedAt, now.Losses[1].AcceptedAt = asked, asked
	require.Contains(t, page(), "All 10 files are intact")
	require.Contains(t, page(), "2 originals")
	require.Contains(t, page(), "You accepted this. Their sessions stay.")

	now.Problems, now.ProblemCount = []*prosav1.StorageProblem{{SessionId: "s3", Kind: "unset"}}, 1
	require.Contains(t, page(), "Some files are in a storage that is not set up anymore")
	require.Contains(t, page(), "PROSA_STORAGE_OLD")
	now.Problems[0].Kind = "unreadable"
	require.Contains(t, page(), "1 of 10 files cannot be read")
}

func TestStorageWhileFilesMove(t *testing.T) {
	now := stored()
	now.Places = append(now.Places, &prosav1.StoragePlace{Name: "cloud", Kind: "Cloudflare R2", Address: "s3://raw", Current: true})
	now.Places[0].Current = false
	now.OldCopies = 3
	now.Job = &prosav1.StorageJob{Id: 7, Kind: "move", State: "running", Place: "cloud", TotalFiles: 12, DoneFiles: 3}
	page := func() string { return storageText(t, now, "/settings/storage") }
	for _, want := range []string{"Moving your files to Cloudflare R2", "3 of 12 files", "Pause", "Stop the move?", `aria-current="step"`} {
		require.Contains(t, page(), want)
	}
	for _, no := range []string{"/settings/storage/change?to=", "Delete old copies", "head-action", "See checks"} {
		require.NotContains(t, page(), no)
	}
	now.Job.State = "paused"
	require.Contains(t, page(), "Continue")
	require.Contains(t, page(), "The move is paused")

	now.Job.State, now.Job.Note, now.Job.NoteKind = "running", "dial tcp: refused", "unreachable"
	now.Places[1].Trouble = &prosav1.StorageTrouble{Kind: "unreachable"}
	require.Contains(t, page(), "The storage does not answer")
	require.Contains(t, page(), "It goes on by itself after that.")
	require.Contains(t, page(), "Moving your files to Cloudflare R2", "both are said")

	now.Job, now.Places[1].Trouble = nil, nil
	now.Places[1].Files = 5
	require.Contains(t, page(), `href="/settings/storage/change?to=cloud"`)
	require.Contains(t, page(), "5 files. New ones go here.")
	require.Contains(t, page(), "3 files, ")
	require.Contains(t, page(), "Delete 3 old copies?")
}

// The controls of a job depend on its state, so the page starts over when that changes.
func TestStorageProgress(t *testing.T) {
	svc := &fakeStorageService{storage: &prosav1.GetStorageResponse{Job: &prosav1.StorageJob{Id: 7, Kind: "move", State: "running", TotalFiles: 10, DoneFiles: 5, TotalBytes: 100, DoneBytes: 50, Busy: durationpb.New(10 * time.Second)}}}
	p := newStoragePanel(t, svc)
	w := askStorage(t, p, http.MethodGet, "/settings/storage/job?id=7&state=running", nil)
	require.Contains(t, w.Body.String(), `aria-valuenow="50"`)
	require.Contains(t, w.Body.String(), "Less than a minute left")
	require.Empty(t, w.Header().Get("HX-Refresh"))
	w = askStorage(t, p, http.MethodGet, "/settings/storage/job?id=7&state=running&as=words", nil)
	require.Equal(t, "5 of 10 files. Less than a minute left", strings.TrimSpace(w.Body.String()))
	w = askStorage(t, p, http.MethodGet, "/settings/storage/job?id=7&state=paused", nil)
	require.Equal(t, "true", w.Header().Get("HX-Refresh"))

	live := func(seenBefore string) string {
		return askStorage(t, p, http.MethodGet, withQuery("/settings/storage/live", url.Values{"seen": {seenBefore}}), nil).Header().Get("HX-Refresh")
	}
	require.Empty(t, live(seen(svc.storage)))
	require.Equal(t, "true", live("something else"))
}

func TestStorageChangesNeedTheForm(t *testing.T) {
	svc := &fakeStorageService{storage: stored()}
	p := newStoragePanel(t, svc)
	for _, path := range []string{"move", "clean", "state", "test", "accept", "loss", "checks", "routine"} {
		w := askStorage(t, p, http.MethodPost, "/settings/storage/"+path, url.Values{"csrf": {"forged"}})
		require.Equal(t, http.StatusForbidden, w.Code, path)
		if path != "checks" { // it is a page too
			w = askStorage(t, p, http.MethodGet, "/settings/storage/"+path, nil)
			require.Equal(t, http.StatusSeeOther, w.Code, path)
		}
	}
	require.Empty(t, svc.started)
	require.Empty(t, svc.states)
	require.Empty(t, svc.routines)
	require.Empty(t, svc.given)
	require.Empty(t, svc.accepted)

	post := func(path string, form url.Values, next string) {
		t.Helper()
		w := askStorage(t, p, http.MethodPost, "/settings/storage"+path, form)
		require.Equal(t, http.StatusSeeOther, w.Code)
		require.Equal(t, next, w.Header().Get("Location"))
	}
	post("/move", url.Values{"to": {"next"}}, "/settings/storage")
	require.Equal(t, "move", svc.started[0].Kind)
	require.Equal(t, "next", svc.started[0].To)
	require.False(t, svc.started[0].RemoveOld, "old copies stay until a person deletes them")
	post("/move", url.Values{"to": {"next"}, "what": {"new"}}, "/settings/storage")
	require.Equal(t, []string{"next"}, svc.chosen)
	post("/checks", url.Values{}, "/settings/storage/checks")
	require.Equal(t, "all", svc.started[1].Reads)
	post("/loss", url.Values{"session": {"s1", "s2"}}, "/settings/storage")
	require.Equal(t, []string{"s1", "s2"}, svc.given)
	post("/accept", url.Values{"name": {"next"}, "back": {"1"}}, "/settings/storage/change?to=next")
	post("/state", url.Values{"id": {"4"}, "state": {"paused"}, "back": {"checks"}}, "/settings/storage/checks")
	require.EqualValues(t, 4, svc.states[0].Id)

	svc.refuse = storageRefusal(t, "busy")
	w := askStorage(t, p, http.MethodPost, "/settings/storage/clean", url.Values{})
	require.Equal(t, http.StatusConflict, w.Code)
	require.Contains(t, w.Body.String(), "Something else is running. Wait for it, or stop it.")
	require.Contains(t, w.Body.String(), "The server says why.")
}

func TestChooseAnotherStorage(t *testing.T) {
	now := stored()
	page := storageText(t, now, "/settings/storage/change")
	require.Contains(t, page, "Your 12 files are in the folder /data/raw now. Where should they go?")
	require.Contains(t, page, "Set one up")
	require.NotContains(t, page, "Ready to use")
	require.Contains(t, page, "Another folder")
	require.Contains(t, page, `href="/settings/storage/change?kind=postgres"`)

	now.Places = append(now.Places, &prosav1.StoragePlace{Name: "next", Kind: "MinIO", Address: "s3://raw?endpoint=http://minio:9000", Trouble: &prosav1.StorageTrouble{Kind: "denied"}}, &prosav1.StoragePlace{Name: "db", Kind: "Postgres", Address: "postgres:"})
	page = storageText(t, now, "/settings/storage/change")
	require.Contains(t, page, "Ready to use")
	require.Contains(t, page, `href="/settings/storage/change?to=next"`)
	require.Contains(t, page, "The storage refuses prosa")
	require.NotContains(t, page, "change?to=main", "all of them are there")
	require.NotContains(t, page, "kind=postgres", "one database is enough")

	now.Places = append(now.Places, &prosav1.StoragePlace{Name: "disk", Kind: "Folder", Address: "file:///mnt/disk"})
	page = storageText(t, now, "/settings/storage/change")
	first, second, last := strings.Index(page, "?to=disk"), strings.Index(page, "?to=db"), strings.Index(page, "?to=next")
	require.True(t, 0 < first && first < second && second < last, "what does not work comes last")
}

func TestSetUpAStorage(t *testing.T) {
	now := stored()
	page := storageText(t, now, "/settings/storage/change?kind=s3&of=cloudflare")
	require.Contains(t, page, "PROSA_STORAGE_CLOUD: s3://<mark>my-bucket</mark>?endpoint=https://<mark>account-id</mark>.r2.cloudflarestorage.com\nPROSA_STORAGE_CLOUD_KEY: <mark>access-key-id</mark>")
	require.Contains(t, page, "PROSA_STORAGE_CLOUD_SECRET=<mark>secret-access-key</mark>")
	require.Contains(t, page, `hx-get="/settings/storage/ready?known=main&up=true"`)
	now.Places = append(now.Places, &prosav1.StoragePlace{Name: "cloud", Kind: "S3"})
	require.Contains(t, storageText(t, now, "/settings/storage/change?kind=s3"), "PROSA_STORAGE_CLOUD2: s3://")
	page = storageText(t, now, "/settings/storage/change?kind=folder")
	require.Contains(t, page, "- <mark>/mnt/disk/prosa</mark>:<mark>/mnt/disk/prosa</mark>")
	require.Contains(t, storageText(t, now, "/settings/storage/change?kind=postgres"), `PROSA_STORAGE_DATABASE: &#34;postgres:&#34;`, "YAML takes it for a name")

	p := newStoragePanel(t, &fakeStorageService{storage: now})
	require.Equal(t, http.StatusNotFound, askStorage(t, p, http.MethodGet, "/settings/storage/change?kind=floppy", nil).Code)
	w := askStorage(t, p, http.MethodGet, "/settings/storage/ready?known=main+cloud", nil)
	require.Contains(t, w.Body.String(), "Waiting for the new storage")
	require.Equal(t, http.StatusNoContent, askStorage(t, p, http.MethodGet, "/settings/storage/ready?known=main+cloud&up=true", nil).Code)
	w = askStorage(t, p, http.MethodGet, "/settings/storage/ready?known=main", nil)
	require.Equal(t, "/settings/storage/change?to=cloud", w.Header().Get("HX-Redirect"))
	p = newStoragePanel(t, &fakeStorageService{away: errors.New("restarting")})
	require.Contains(t, askStorage(t, p, http.MethodGet, "/settings/storage/ready?known=main", nil).Body.String(), "The server is restarting")
}

func TestReviewAMove(t *testing.T) {
	from := stored().Places[0]
	from.Files, from.BadFiles, from.LostFiles = 13, 1, 1
	svc := &fakeStorageService{storage: stored(), plan: &prosav1.PlanStorageMoveResponse{
		To: &prosav1.StoragePlace{Name: "next", Kind: "MinIO", Address: "s3://raw?endpoint=http://minio:9000"}, From: []*prosav1.StoragePlace{from}, Files: 12, NeedBytes: 5 << 20, OutOfReach: 2,
	}, steps: []*prosav1.StorageTestStep{{Name: "Find it", Took: durationpb.New(2 * time.Millisecond)}, {Name: "Write 1 MB", Took: durationpb.New(20 * time.Millisecond)}, {Name: "Read it back", Took: durationpb.New(10 * time.Millisecond)}}}
	p := newStoragePanel(t, svc)
	w := askStorage(t, p, http.MethodGet, "/settings/storage/change?to=next", nil)
	for _, want := range []string{"Move your files to MinIO?", "/data/raw", "12 files, 5 MB", "bucket raw", `hx-post="/settings/storage/test"`} {
		require.Contains(t, w.Body.String(), want)
	}
	test := func() string {
		return askStorage(t, p, http.MethodPost, "/settings/storage/test", url.Values{"name": {"next"}}).Body.String()
	}
	for _, want := range []string{"Tested, it works", "A few minutes", "They stay until you delete them", "Move 12 files", "2 files are in a storage that is not set up anymore", "Send only new files there"} {
		require.Contains(t, test(), want)
	}
	require.NotContains(t, test(), "Test again")

	svc.steps[1].Trouble = &prosav1.StorageTrouble{Kind: "denied", Say: "No.", Cause: "AccessDenied"}
	require.Contains(t, test(), "The storage refuses prosa. Check its key.")
	require.Contains(t, test(), "AccessDenied")
	require.Contains(t, test(), "Test again")
	for _, no := range []string{"Tested, it works", "Move 12 files", "Send only new files there"} {
		require.NotContains(t, test(), no)
	}

	svc.steps[1].Trouble.Kind = "unclaimed"
	require.Contains(t, test(), "Use this storage")
	require.NotContains(t, test(), "Test again")

	// One that is too small for everything can still take the files to come.
	svc.steps[1].Trouble, svc.plan.Trouble = nil, &prosav1.StorageTrouble{Kind: "full"}
	require.Contains(t, test(), "There is not enough room for all files.")
	require.Contains(t, test(), "They need about 5 MB.")
	require.Contains(t, test(), "Send only new files there")
	require.NotContains(t, test(), "Move 12 files")

	svc.refuse = storageRefusal(t, "unknown")
	require.Equal(t, http.StatusNotFound, askStorage(t, p, http.MethodGet, "/settings/storage/change?to=nowhere", nil).Code)
}

func TestTheTimeOfAMoveIsNoPromise(t *testing.T) {
	steps := func(answer, megabyte time.Duration) []*prosav1.StorageTestStep {
		return []*prosav1.StorageTestStep{{Name: "Find it", Took: durationpb.New(answer)}, {Name: "Write 1 MB", Took: durationpb.New(megabyte)}}
	}
	plan := &prosav1.PlanStorageMoveResponse{Files: 6000, NeedBytes: 600 << 20}
	l := i18n.English
	require.Equal(t, "A few minutes", moveTime(l, plan, steps(time.Millisecond, 10*time.Millisecond)))
	require.Equal(t, "Less than an hour", moveTime(l, plan, steps(80*time.Millisecond, time.Second)))
	plan.Files, plan.NeedBytes = 60000, 6000<<20
	require.Equal(t, "Some hours", moveTime(l, plan, steps(80*time.Millisecond, time.Second)))
	require.Empty(t, moveTime(l, plan, nil))
}

func TestStorageChecks(t *testing.T) {
	now := stored()
	now.Checks = append([]*prosav1.StorageJob{
		{Kind: "check", State: "done", DoneFiles: 12, FailedFiles: 2, FinishedAt: timestamppb.Now()},
		{Kind: "check", State: "done", DoneFiles: 12, UnreadFiles: 12, FinishedAt: timestamppb.Now()},
		{Kind: "check", State: "done", DoneFiles: 12, FixedFiles: 1, FinishedAt: timestamppb.Now()},
		{Kind: "check", State: "done", DoneFiles: 12, LostFiles: 1, FinishedAt: timestamppb.Now()},
		{Kind: "check", State: "done", DoneFiles: 12, MissedFiles: 5, FailedFiles: 1, FinishedAt: timestamppb.Now()},
		{Kind: "check", State: "stopped", DoneFiles: 4, FinishedAt: timestamppb.Now()},
	}, now.Checks...)
	page := storageText(t, now, "/settings/storage/checks")
	for _, want := range []string{"Check now", "2 damaged or missing", "All there", "1 repaired from its old copy", "1 lost, the others are fine", "5 could not be checked", "Stopped", "All intact", `value="month" checked`, "Next on "} {
		require.Contains(t, page, want)
	}
	require.Contains(t, page, "Reads every file and compares it with what the agent wrote.")
	require.NotContains(t, page, "Read the files in the cloud too", "there is no cloud")

	now.Places[0].Kind, now.Routine.Reads = "Cloudflare R2", "all"
	now.Job = &prosav1.StorageJob{Id: 3, Kind: "check", State: "running", TotalFiles: 12}
	page = storageText(t, now, "/settings/storage/checks")
	require.Contains(t, page, `name="whole" value="1" checked`)
	require.Contains(t, page, "Downloads 5 MB each time")
	require.Contains(t, page, "Looks that every file is there and has its size.")
	require.Contains(t, page, "Checking your files")
	require.NotContains(t, page, "Check now")

	svc := &fakeStorageService{storage: now}
	p := newStoragePanel(t, svc)
	w := askStorage(t, p, http.MethodPost, "/settings/storage/routine", url.Values{"every": {"week"}, "whole": {"1"}})
	require.Contains(t, w.Body.String(), "Saved. Next on ")
	require.Equal(t, "week", svc.routines[0].Every)
	require.Equal(t, "all", svc.routines[0].Reads)
	svc.refuse = storageRefusal(t, "other")
	w = askStorage(t, p, http.MethodPost, "/settings/storage/routine", url.Values{"every": {"never"}})
	require.Contains(t, w.Body.String(), "Not saved. Try again.")
}

func TestHomeSaysThatStorageNeedsAttention(t *testing.T) {
	svc := &fakeStorageService{storage: stored()}
	p := newStoragePanel(t, svc)
	alert := func() string {
		return strings.TrimSpace(askStorage(t, p, http.MethodGet, "/settings/storage/alert", nil).Body.String())
	}
	require.Empty(t, alert())
	svc.storage.Places = append(svc.storage.Places, &prosav1.StoragePlace{Name: "spare", Trouble: &prosav1.StorageTrouble{Kind: "unreachable"}})
	require.Empty(t, alert(), "nothing is in it")
	svc.storage.RoomLow = true
	require.Contains(t, alert(), "The storage is almost full.")
	require.Contains(t, alert(), "is-warn")
	svc.storage.ProblemCount, svc.storage.Problems = 1, []*prosav1.StorageProblem{{SessionId: "s1", Kind: "missing"}}
	require.Contains(t, alert(), "1 of 12 files is damaged or missing.")
	svc.storage.Places[0].Trouble = &prosav1.StorageTrouble{Kind: "full"}
	require.Contains(t, alert(), "The storage is full.")
	svc.away = errors.New("no")
	require.Empty(t, alert(), "Home says elsewhere that the server is away")
}

func TestStorageInTheLanguageOfTheReader(t *testing.T) {
	t.Parallel()
	pt := i18n.Find("pt-BR")
	require.Equal(t, trouble{Text: "O armazenamento não responde. Veja se ele está no ar.", Reason: "It is away.\nECONNREFUSED"}, notDone(pt, &prosav1.StorageTrouble{Kind: "unreachable", Say: "It is away.", Cause: "ECONNREFUSED"}))
	require.Equal(t, notDone(pt, &prosav1.StorageTrouble{Kind: "other"}), notDone(pt, &prosav1.StorageTrouble{Kind: "new here"}))
	for address, want := range map[string]string{
		"s3://raw/a?endpoint=http://minio:9000": "bucket raw/a em minio:9000", "gs://raw": "bucket raw", "azblob://acc/raw/a": "contêiner raw/a em acc", "file:///srv/raw": "/srv/raw",
	} {
		require.Equal(t, want, whereIs(pt, &prosav1.StoragePlace{Kind: "S3", Where: "/srv/raw", Address: address}))
	}
	for days, want := range map[int64]string{1: "1 day", 13: "13 days", 20: "2 weeks", 70: "2 months", 800: "2 years", 4000: "over 10 years"} {
		require.Equal(t, want, roomFor(i18n.English, days))
	}
}

func TestASessionSaysThatItsOriginalIsLost(t *testing.T) {
	t.Parallel()
	l := i18n.English
	require.Empty(t, rawProblem(l, nil))
	require.Contains(t, rawProblem(l, &prosav1.StorageProblem{Kind: "missing"}), "is missing")
	require.Contains(t, rawProblem(l, &prosav1.StorageProblem{Kind: "missing", AcceptedAt: timestamppb.Now()}), "is lost")
}

// An owner of an organization is not the one who runs the server.
func TestStorageIsForWhoRunsTheServer(t *testing.T) {
	t.Parallel()
	for _, runs := range []bool{true, false} {
		s, p := newPeople(t)
		s.founder, s.broken = runs, true
		ana := cookieIn(t, p, "ana", "acme")
		if runs {
			require.Contains(t, visit(p, ana, "/").Body.String(), "/settings/storage/alert")
			require.Contains(t, visit(p, ana, "/settings/general").Body.String(), `href="/settings/storage"`)
			require.Contains(t, visit(p, ana, "/sessions/one").Body.String(), `<a href="/settings/storage">See Storage</a>`)
			require.Equal(t, http.StatusNotFound, visit(p, cookieIn(t, p, "bia", "acme"), storagePath).Code)
			continue
		}
		for _, page := range []string{"/", "/settings/general", "/sessions/one"} {
			seen := visit(p, ana, page)
			require.Equal(t, http.StatusOK, seen.Code, page)
			require.NotContains(t, seen.Body.String(), "/settings/storage", page)
		}
		require.Contains(t, visit(p, ana, "/sessions/one").Body.String(), "The original file of this session cannot be read now.")
		csrf := url.Values{"csrf": {p.tokenOf(ana)}}
		require.Equal(t, http.StatusNotFound, visit(p, ana, storagePath).Code)
		tried := 0
		for _, group := range settingsGroups() {
			for _, entry := range group.Entries {
				for below := range entry.Below {
					if entry.ID == "storage" {
						tried++
						require.Equal(t, http.StatusNotFound, visit(p, ana, storagePath+"/"+below).Code, below)
						require.Equal(t, http.StatusNotFound, submit(p, ana, storagePath+"/"+below, csrf).Code, below)
					}
				}
			}
		}
		require.Greater(t, tried, 10)
	}
}

// A file can be of a session that whoever runs the server may not read.
func TestAProblemOfSomebodyElseHasNoTitle(t *testing.T) {
	held := &sessionList{ids: map[string]*fact{
		"mine":  {ID: "mine", Prompt: "Fix the build", Place: &place{}, S: &prosav1.Session{Id: "mine"}},
		"usage": {ID: "usage", Prompt: "", S: &prosav1.Session{Id: "usage", FiguresOnly: true}},
	}}
	v := &storageView{l: en, held: held}
	require.Equal(t, "Fix the build", v.file(&prosav1.StorageProblem{SessionId: "mine", Kind: "missing"}).Title)
	for _, id := range []string{"usage", "elsewhere"} {
		one := v.file(&prosav1.StorageProblem{SessionId: id, Kind: "missing"})
		require.Equal(t, "A session of somebody else", one.Title)
		require.Empty(t, one.URL)
	}
}
