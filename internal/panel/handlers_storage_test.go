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
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/i18n"
)

type fakeStorageService struct {
	prosav1connect.UnimplementedStorageServiceHandler
	storage *prosav1.GetStorageResponse
	started []*prosav1.StartStorageJobRequest
	refuse  error
	plan    *prosav1.PlanStorageMoveResponse
}

func (f *fakeStorageService) PlanStorageMove(context.Context, *connect.Request[prosav1.PlanStorageMoveRequest]) (*connect.Response[prosav1.PlanStorageMoveResponse], error) {
	return connect.NewResponse(f.plan), nil
}

func (f *fakeStorageService) GetStorage(context.Context, *connect.Request[prosav1.GetStorageRequest]) (*connect.Response[prosav1.GetStorageResponse], error) {
	return connect.NewResponse(f.storage), nil
}

func (f *fakeStorageService) GetStorageJob(context.Context, *connect.Request[prosav1.GetStorageJobRequest]) (*connect.Response[prosav1.GetStorageJobResponse], error) {
	return connect.NewResponse(&prosav1.GetStorageJobResponse{Job: f.storage.Job}), nil
}

func (f *fakeStorageService) StartStorageJob(_ context.Context, req *connect.Request[prosav1.StartStorageJobRequest]) (*connect.Response[prosav1.StartStorageJobResponse], error) {
	f.started = append(f.started, req.Msg)
	return connect.NewResponse(&prosav1.StartStorageJobResponse{}), f.refuse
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
	require.NoError(t, p.cookie.Issue(issued, "owner@example.com"))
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

func TestStoragePageSaysWhatIsWrong(t *testing.T) {
	svc := &fakeStorageService{storage: &prosav1.GetStorageResponse{Places: []*prosav1.StoragePlace{
		{
			Name: "main", Kind: "Folder", Where: "/data/raw", Variable: "PROSA_STORAGE", Main: true, Current: true, Files: 3, RawBytes: 4096, StoredBytes: 1024, Latency: durationpb.New(3 * time.Millisecond),
			Trouble: &prosav1.StorageTrouble{Kind: "full", Say: "The disk of /data/raw is full.", Fix: "Free some space."},
		},
		{Name: "next", Kind: "MinIO", Where: "bucket raw", Variable: "PROSA_STORAGE_NEXT"},
	}, Problems: []*prosav1.StorageProblem{{SessionId: "s1", Kind: "damaged", Detail: "It has 2 bytes and should have 3.", Uri: "file:///data/raw/s1", FoundAt: timestamppb.Now()}}, ProblemCount: 1}}
	p := newStoragePanel(t, svc)
	page := askStorage(t, p, http.MethodGet, "/settings/storage", nil).Body.String()
	require.Contains(t, page, "The disk of /data/raw is full.")
	require.Contains(t, page, "Free some space.")
	require.Contains(t, page, "3 files, 4 KB, 1 KB compressed.")
	require.Contains(t, page, `href="/settings/storage/move?to=next"`)
	require.NotContains(t, page, `href="/settings/storage/move?to=main"`, "all of them are there")
	require.Contains(t, page, "It has 2 bytes and should have 3.")
	require.NotContains(t, page, "This is the right place")

	svc.storage.Places[1].Trouble = &prosav1.StorageTrouble{Kind: "unmarked", Say: "The mark is missing."}
	require.Contains(t, askStorage(t, p, http.MethodGet, "/settings/storage", nil).Body.String(), "This is the right place")
}

// The files can be in a place that no setting names anymore, and one place is left.
func TestTheLastPlaceCanTakeWhatIsElsewhere(t *testing.T) {
	left := &prosav1.StoragePlace{Name: "main", Kind: "Folder", Where: "/data/raw", Current: true, Files: 1}
	svc := &fakeStorageService{storage: &prosav1.GetStorageResponse{Places: []*prosav1.StoragePlace{left}}}
	p := newStoragePanel(t, svc)
	page := func() string { return askStorage(t, p, http.MethodGet, "/settings/storage", nil).Body.String() }
	require.NotContains(t, page(), `href="/settings/storage/move?to=main"`, "every file is there")
	svc.storage.Places = append(svc.storage.Places, &prosav1.StoragePlace{Where: "s3://old", Files: 2})
	require.Contains(t, page(), `href="/settings/storage/move?to=main"`)
	left.Trouble = &prosav1.StorageTrouble{Kind: "unclaimed", Say: "It is new."}
	require.Contains(t, page(), "Accept this place")
}

func TestStorageChangesNeedTheForm(t *testing.T) {
	svc := &fakeStorageService{storage: &prosav1.GetStorageResponse{Places: []*prosav1.StoragePlace{{Name: "main", Current: true, Files: 1}}}}
	p := newStoragePanel(t, svc)
	for _, path := range []string{"move", "check", "clean", "state", "test", "accept"} {
		w := askStorage(t, p, http.MethodPost, "/settings/storage/"+path, url.Values{"csrf": {"forged"}})
		require.Equal(t, http.StatusForbidden, w.Code, path)
	}
	require.Empty(t, svc.started)

	w := askStorage(t, p, http.MethodPost, "/settings/storage/move", url.Values{"to": {"next"}, "what": {"all"}, "remove": {"1"}})
	require.Equal(t, http.StatusSeeOther, w.Code)
	require.Equal(t, "next", svc.started[0].To)
	require.True(t, svc.started[0].RemoveOld)

	refuse := connect.NewError(connect.CodeFailedPrecondition, errors.New("another storage job is running"))
	detail, err := connect.NewErrorDetail(&prosav1.StorageTrouble{Kind: "busy", Say: "Another storage job is running."})
	require.NoError(t, err)
	refuse.AddDetail(detail)
	svc.refuse = refuse
	w = askStorage(t, p, http.MethodPost, "/settings/storage/check", url.Values{"whole": {"1"}})
	require.Equal(t, http.StatusConflict, w.Code)
	require.Contains(t, w.Body.String(), "Another storage job is running.")
}

// The server answers in English. Another language says it by the kind and folds that.
func TestStorageTroubleInTheLanguageOfTheReader(t *testing.T) {
	t.Parallel()
	full := &prosav1.StorageTrouble{Kind: "full", Say: "The disk of /data is full.", Fix: "Free some space.", Cause: "ENOSPC"}
	require.Equal(t, &storageTrouble{Kind: "full", Say: full.Say, Fix: full.Fix, Said: "ENOSPC"}, tellTrouble(i18n.English, full))
	for tag, want := range map[string]string{"pt-BR": "Não há espaço suficiente.", "es-ES": "No hay espacio suficiente."} {
		got := tellTrouble(i18n.Find(tag), full)
		require.Equal(t, want, got.Say)
		require.Equal(t, "The disk of /data is full. Free some space.\nENOSPC", got.Said)
	}
	pt := i18n.Find("pt-BR")
	require.Equal(t, "O lugar respondeu com um erro.", tellTrouble(pt, &prosav1.StorageTrouble{Kind: "new here"}).Say)
	for address, want := range map[string]string{
		"s3://raw/a?endpoint=http://minio:9000": "bucket raw/a em minio:9000", "gs://raw": "bucket raw", "azblob://acc/raw/a": "contêiner raw/a em acc",
		"sftp://u@nas/~/raw": "raw em nas", "sftp://u@nas/srv/raw": "/srv/raw em nas", "postgres:": "o banco de dados do prosa", "file:///srv/raw": "/srv/raw",
	} {
		require.Equal(t, want, whereIs(pt, &prosav1.StoragePlace{Kind: "S3", Where: "/srv/raw", Address: address}))
	}
}

// The controls of a job depend on its state, so the page starts over when that
// changes.
func TestStorageProgress(t *testing.T) {
	svc := &fakeStorageService{storage: &prosav1.GetStorageResponse{Job: &prosav1.StorageJob{Id: 7, Kind: "move", State: "running", TotalFiles: 10, DoneFiles: 5, TotalBytes: 100, DoneBytes: 50, Busy: durationpb.New(10 * time.Second)}}}
	p := newStoragePanel(t, svc)
	w := askStorage(t, p, http.MethodGet, "/settings/storage/job?id=7&state=running", nil)
	require.Contains(t, w.Body.String(), `aria-valuenow="50"`)
	require.Contains(t, w.Body.String(), "Less than a minute left.")
	require.Empty(t, w.Header().Get("HX-Refresh"))
	w = askStorage(t, p, http.MethodGet, "/settings/storage/job?id=7&state=paused", nil)
	require.Equal(t, "true", w.Header().Get("HX-Refresh"))
}

// A disk that is too small for everything can still take the files to come.
func TestStorageMoveWithoutRoomForAll(t *testing.T) {
	svc := &fakeStorageService{plan: &prosav1.PlanStorageMoveResponse{
		To: &prosav1.StoragePlace{Name: "next"}, From: []*prosav1.StoragePlace{{Name: "main", Files: 9}}, Files: 9,
		Trouble: &prosav1.StorageTrouble{Kind: "full", Say: "There is not enough room."},
	}}
	p := newStoragePanel(t, svc)
	page := func() string {
		return askStorage(t, p, http.MethodGet, "/settings/storage/move?to=next", nil).Body.String()
	}
	require.Contains(t, page(), "Only send new files there")
	require.NotContains(t, page(), `value="all"`)
	svc.plan.To.Trouble = svc.plan.Trouble
	require.NotContains(t, page(), "Only send new files there")
}

func TestHomeSaysThatStorageNeedsAttention(t *testing.T) {
	svc := &fakeStorageService{storage: &prosav1.GetStorageResponse{Places: []*prosav1.StoragePlace{{Name: "main", Current: true}, {Name: "spare", Trouble: &prosav1.StorageTrouble{Say: "Nobody uses it."}}}}}
	p := newStoragePanel(t, svc)
	alert := func() string {
		return askStorage(t, p, http.MethodGet, "/settings/storage/alert", nil).Body.String()
	}
	require.Empty(t, alert())
	svc.storage.ProblemCount = 1
	require.Contains(t, alert(), "1 raw file is missing")
	svc.storage.Places[0].Trouble = &prosav1.StorageTrouble{Say: "The disk is full."}
	require.Contains(t, alert(), "The disk is full.")
}

// A test of the first place can leave a file behind before there is any session.
func TestOldCopiesShowWithoutSessions(t *testing.T) {
	svc := &fakeStorageService{storage: &prosav1.GetStorageResponse{Places: []*prosav1.StoragePlace{{Name: "main", Kind: "Folder", Where: "/data/raw", Current: true}}, OldCopies: 1}}
	page := askStorage(t, newStoragePanel(t, svc), http.MethodGet, "/settings/storage", nil).Body.String()
	require.Contains(t, page, "No files yet.")
	require.Contains(t, page, "Remove them")
}

func TestAMoveTellsOnlyOfItsOwnCopies(t *testing.T) {
	job := &prosav1.StorageJob{Kind: "move", State: "done", RemoveOld: true, DoneFiles: 2, FinishedAt: timestamppb.Now()}
	svc := &fakeStorageService{storage: &prosav1.GetStorageResponse{LastMove: job, OldCopies: 5}}
	p := newStoragePanel(t, svc)
	page := func() string { return askStorage(t, p, http.MethodGet, "/settings/storage", nil).Body.String() }
	require.Contains(t, page(), "2 files moved. The old copies are removed.")
	job.KeptFiles, job.FailedFiles = 1, 1
	require.Contains(t, page(), "1 file could not be read, see below. 1 old copy is still there, see below.")
}

// What prosa does not delete is said where somebody decides, not after it.
func TestStorageSaysWhatStaysWithSFTP(t *testing.T) {
	const says = "prosa deletes nothing because of a file there"
	far := &prosav1.StoragePlace{Name: "far", Kind: "SFTP", Where: "/raw on nas.local"}
	svc := &fakeStorageService{
		plan:    &prosav1.PlanStorageMoveResponse{To: far, From: []*prosav1.StoragePlace{{Name: "main", Files: 9}}, Files: 9},
		storage: &prosav1.GetStorageResponse{Places: []*prosav1.StoragePlace{far}, OldCopies: 3},
	}
	p := newStoragePanel(t, svc)
	page := func(path string) string { return askStorage(t, p, http.MethodGet, path, nil).Body.String() }
	for _, path := range []string{"/settings/storage", "/settings/storage/move?to=far"} {
		far.Unproven = false
		require.NotContains(t, page(path), says)
		far.Unproven = true
		require.Contains(t, page(path), says)
	}
	require.NotContains(t, page("/settings/storage/move?to=far"), `name="remove"`)
	svc.plan.Trouble = &prosav1.StorageTrouble{Kind: "full", Say: "There is not enough room."}
	require.Contains(t, page("/settings/storage/move?to=far"), says, "also when only new files go there")

	require.Contains(t, page("/settings/storage"), "Remove 3 old copies?")
	svc.storage.OldCopiesStaying = 1
	require.Contains(t, page("/settings/storage"), "Remove 2 old copies?")
	require.Contains(t, page("/settings/storage"), "1 of them stays, because")
	svc.storage.OldCopiesStaying = 3
	require.NotContains(t, page("/settings/storage"), "Remove them")
	require.Contains(t, page("/settings/storage"), "They stay while the files that took their place")
}
