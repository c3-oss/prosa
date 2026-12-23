package rawstore

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pkg/sftp"
	"github.com/stretchr/testify/require"
)

// What must never happen: the last good copy of a file goes, or a device is told
// that the server has a file that it does not have.

// spoil changes a byte and keeps the size.
func (h *house) spoil(path string) {
	h.Helper()
	body, err := os.ReadFile(path)
	require.NoError(h, err)
	body[len(body)/3] ^= 0xff
	require.NoError(h, os.WriteFile(path, body, 0o600))
}

func (h *house) do(job *Job, err error) *Job {
	h.Helper()
	require.NoError(h, err)
	return h.run(h.files, job)
}

// held is what a device is told about the file of a session.
func (h *house) held(f *Files, id string) bool {
	h.Helper()
	held, err := f.Held(h.Context(), h.pool)
	require.NoError(h, err)
	return held(h.text(`SELECT raw_uri FROM sessions WHERE id = $1`, id)) && h.text(`SELECT last_hash FROM sync_state WHERE session_id = $1`, id) != ""
}

func TestConfirmReadsTheFile(t *testing.T) {
	h := newHouse(t, 2)
	hash := h.text(`SELECT raw_hash FROM sessions WHERE id = 's001'`)
	confirm := func(hash string) bool {
		held, err := h.files.Confirm(t.Context(), "s001", hash)
		require.NoError(t, err)
		return held
	}
	require.True(t, confirm(hash))
	require.False(t, confirm("another"))
	h.spoil(h.path("s001"))
	require.True(t, h.held(h.files, "s001"), "nobody has looked yet")
	require.False(t, confirm(hash))
	require.False(t, h.held(h.files, "s001"), "the next sync sends it again")
	h.exec(`UPDATE sessions SET raw_uri = (SELECT raw_uri FROM sessions WHERE id = 's000'), raw_hash = (SELECT raw_hash FROM sessions WHERE id = 's000') WHERE id = 's001'`)
	require.False(t, confirm(h.text(`SELECT raw_hash FROM sessions WHERE id = 's000'`)), "the file is whole, and a check has taken its word back")
	held, err := h.files.Confirm(t.Context(), "nobody", hash)
	require.NoError(t, err)
	require.False(t, held)
}

// swapping does something when its bytes are read for the first time.
type swapping struct {
	*strings.Reader
	swap func()
}

func (s *swapping) Read(p []byte) (int, error) {
	if s.swap != nil {
		s.swap()
		s.swap = nil
	}
	return s.Reader.Read(p)
}

// Another disk of prosa comes to the same path while a file is being written.
func TestADiskSwappedDuringAWrite(t *testing.T) {
	for _, packed := range []bool{true, false} {
		h := newHouseHere(t, 0)
		other, err := Open(t.Context(), h.pool, []Setting{{Name: "main", Var: "PROSA_STORAGE", Main: true, Address: "file://" + h.new + "-other"}})
		require.NoError(t, err)
		other.Close()
		p := h.place(h.files, "new")
		p.Pack = packed
		base := p.Base()
		uri, _, err := p.put(t.Context(), "k", &swapping{Reader: strings.NewReader("body"), swap: func() {
			require.NoError(t, os.Rename(h.new, h.new+"-right"))
			require.NoError(t, os.Rename(h.new+"-other", h.new))
		}}, 4, "")
		if packed { // the swap is noticed before the write, which then goes to the other place by its name
			require.NoError(t, err)
			require.NotEqual(t, base+"k"+packExt, uri)
			continue
		}
		require.ErrorContains(t, err, "Another disk")
	}
}

// forget leaves the database as it was before there were places.
func (h *house) forget() {
	h.Helper()
	h.exec(`DELETE FROM storage_choice`)
	h.exec(`DELETE FROM storage_places`)
	_ = os.Remove(filepath.Join(h.old, markName))
}

func TestOneFileThatIsLeftShowsWhoseTheBucketIs(t *testing.T) {
	h := newHouse(t, 80)
	h.forget()
	last := h.text(`SELECT raw_uri FROM sessions ORDER BY md5(id) DESC LIMIT 1`)
	rows, err := h.pool.Query(t.Context(), `SELECT raw_uri FROM sessions WHERE raw_uri <> $1`, last)
	require.NoError(t, err)
	uris, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	for _, uri := range uris {
		require.NoError(t, os.Remove(strings.TrimPrefix(uri, "file://")))
	}
	require.Equal(t, "file://"+h.old+"/", h.place(h.open(), "main").Base())

	// The same for a place that is known and lost its mark too.
	require.NoError(t, os.Remove(filepath.Join(h.old, markName)))
	require.Nil(t, h.place(h.open(), "main").Health().Problem)
}

// refusing is a bucket whose key may not list: a missing file looks forbidden.
type refusing struct {
	Backend
	missing string // only these keys look forbidden, when set
	all     bool   // reading is forbidden altogether
}

func (r refusing) Size(ctx context.Context, key string) (int64, error) {
	n, err := r.Backend.Size(ctx, key)
	if r.all || errors.Is(err, ErrNotFound) && strings.Contains(key, r.missing) {
		err = &Problem{Kind: Denied, Say: "no", Err: errors.New("AccessDenied")}
	}
	return n, err
}

func (r refusing) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if _, err := r.Size(ctx, key); err != nil {
		return nil, err
	}
	return r.Backend.Open(ctx, key, offset, length)
}

func TestABucketThatDoesNotSayWhatIsMissing(t *testing.T) {
	h := newHouse(t, 5)
	first := h.text(`SELECT raw_uri FROM sessions ORDER BY md5(id) LIMIT 1`)
	require.NoError(t, os.Remove(strings.TrimPrefix(first, "file://")))
	h.forget()
	p := h.files.places[0]
	p.backend, p.id, p.base, p.joined = refusing{Backend: p.backend}, "", "", false
	require.NoError(t, p.join(t.Context()))
	require.Equal(t, "file://"+h.old+"/", p.Base())

	h.forget()
	require.NoError(t, os.RemoveAll(filepath.Join(h.old, "dev")))
	p.id, p.base, p.joined = "", "", false
	require.Equal(t, Denied, AsProblem(p.join(t.Context())).Kind, "it cannot tell whether they are gone")
	require.NoFileExists(t, filepath.Join(h.old, markName))
}

// The key of a known bucket without sessions may write and no longer read.
func TestAMarkThatCannotBeReadStays(t *testing.T) {
	h := newHouse(t, 0)
	p := h.files.places[0]
	before, err := os.ReadFile(filepath.Join(h.old, markName))
	require.NoError(t, err)
	p.backend, p.joined = struct{ Backend }{refusing{Backend: p.backend, all: true}}, false
	require.Equal(t, Denied, AsProblem(p.join(t.Context())).Kind)
	after, err := os.ReadFile(filepath.Join(h.old, markName))
	require.NoError(t, err)
	require.Equal(t, before, after)
}

// What the whole search said counts until the next one.
func TestARefusalIsNotForgotten(t *testing.T) {
	h := newHouse(t, 70)
	last := h.text(`SELECT id FROM sessions ORDER BY md5(id) DESC LIMIT 1`)
	p := h.files.places[0]
	require.NoError(t, os.RemoveAll(filepath.Join(h.old, "dev")))
	require.NoError(t, os.Remove(filepath.Join(h.old, markName)))
	p.backend, p.joined = refusing{Backend: p.backend, missing: last}, false
	for range 3 {
		require.Equal(t, Denied, AsProblem(p.join(t.Context())).Kind)
	}
}

func TestAKnownDiskWithTheMarkOfAnotherProsa(t *testing.T) {
	h := newHouse(t, 2)
	require.NoError(t, os.RemoveAll(filepath.Join(h.old, "dev")))
	require.NoError(t, os.RemoveAll(filepath.Join(h.old, partDir)))
	mark := []byte(`{"id":"somebodyelse"}`)
	require.NoError(t, os.WriteFile(filepath.Join(h.old, markName), mark, 0o600))
	main := h.place(h.open(), "main")
	require.Equal(t, Stranger, main.Health().Problem.Kind)
	require.Error(t, main.AcceptEmpty(t.Context()))
	after, err := os.ReadFile(filepath.Join(h.old, markName))
	require.NoError(t, err)
	require.Equal(t, mark, after)
	require.NoDirExists(t, filepath.Join(h.old, partDir))

	// With the files there it is refused too, and used again once the mark is gone.
	h = newHouseHere(t, 2)
	require.NoError(t, os.WriteFile(filepath.Join(h.old, markName), mark, 0o600))
	require.Equal(t, Stranger, h.place(h.open(), "main").Health().Problem.Kind)
	require.NoError(t, os.Remove(filepath.Join(h.old, markName)))
	files := h.open()
	require.Nil(t, h.place(files, "main").Health().Problem)
	h.requireWhole(files)

	// And without any session.
	h = newHouseHere(t, 0)
	require.NoError(t, os.WriteFile(filepath.Join(h.old, markName), mark, 0o600))
	require.Equal(t, Stranger, h.place(h.open(), "main").Health().Problem.Kind)

	h = newHouseHere(t, 2) // on an upgrade, without the files
	require.NoError(t, os.RemoveAll(filepath.Join(h.old, "dev")))
	require.NoError(t, os.RemoveAll(filepath.Join(h.old, partDir)))
	h.forget()
	require.NoError(t, os.WriteFile(filepath.Join(h.old, markName), mark, 0o600))
	require.Equal(t, Emptied, h.place(h.open(), "main").Health().Problem.Kind)
	require.NoDirExists(t, filepath.Join(h.old, partDir))
}

// An upgrade on a folder or bucket without a single one of the recorded files.
func TestAnUpgradeThatFindsNoFileAsks(t *testing.T) {
	h := newHouse(t, 3)
	h.forget()
	require.NoError(t, os.Rename(h.old, h.old+"-away"))
	require.NoError(t, os.Mkdir(h.old, 0o700))
	files := h.open()
	main := h.place(files, "main")
	require.Equal(t, Emptied, main.Health().Problem.Kind)
	left, err := os.ReadDir(h.old)
	require.NoError(t, err)
	require.Empty(t, left, "nothing is written before the owner decides")
	require.False(t, h.held(files, "s000"))
	_, _, err = files.Put(t.Context(), "k", strings.NewReader("x"), 1, "")
	require.Equal(t, Emptied, AsProblem(err).Kind)

	// Put back, they are found again.
	require.NoError(t, os.RemoveAll(h.old))
	require.NoError(t, os.Rename(h.old+"-away", h.old))
	files = h.open()
	require.Equal(t, "file://"+h.old+"/", h.place(files, "main").Base())
	h.requireWhole(files)

	// Or the owner starts over, and the old names stay free for the place that has them.
	h.forget()
	require.NoError(t, os.Rename(h.old, h.old+"-away"))
	require.NoError(t, os.Mkdir(h.old, 0o700))
	files = h.open()
	main = h.place(files, "main")
	require.NoError(t, main.AcceptEmpty(t.Context()))
	require.Contains(t, main.Base(), "~")
	require.False(t, h.held(files, "s000"))
	_, _, err = files.Put(t.Context(), "k", strings.NewReader("x"), 1, "")
	require.NoError(t, err)
}

func TestSFTPFilesArePrivate(t *testing.T) {
	setting := startSFTP(t, nil)
	b := mustOpen(t, subject{setting: setting})
	require.NoError(t, b.Prepare(t.Context(), true))
	require.NoError(t, b.Put(t.Context(), "a/b", strings.NewReader("x"), 1))
	info, err := os.Stat(filepath.Join(b.(*remoteFolder).dir, "a/b"))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

// noChmod is a server in memory that shows its folders with a mode and cannot change it.
type noChmod struct {
	sftp.Handlers
	folder os.FileMode
}

func (n noChmod) Filecmd(r *sftp.Request) error {
	if r.Method == "Setstat" {
		return sftp.ErrSSHFxOpUnsupported
	}
	return n.FileCmd.Filecmd(r)
}

func (n noChmod) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	l, err := n.FileList.Filelist(r)
	return modes{l, n.folder}, err
}

type modes struct {
	sftp.ListerAt
	folder os.FileMode
}

func (m modes) ListAt(to []os.FileInfo, offset int64) (int, error) {
	n, err := m.ListerAt.ListAt(to, offset)
	for i := range to[:n] {
		if to[i].IsDir() {
			to[i] = shown{to[i], os.ModeDir | m.folder}
		}
	}
	return n, err
}

type shown struct {
	os.FileInfo
	mode os.FileMode
}

func (s shown) Mode() os.FileMode { return s.mode }

func TestSFTPWithoutChmod(t *testing.T) {
	for mode, fine := range map[os.FileMode]bool{0o755: false, 0o700: true} {
		n := noChmod{sftp.InMemHandler(), mode}
		b := mustOpen(t, subject{setting: startSFTP(t, &sftp.Handlers{FileGet: n.FileGet, FilePut: n.FilePut, FileCmd: n, FileList: n})})
		require.NoError(t, b.(*remoteFolder).with(t.Context(), func(c *sftp.Client) error { return c.MkdirAll(b.(*remoteFolder).dir) }))
		require.NoError(t, b.Prepare(t.Context(), true))
		err := b.Put(t.Context(), "a/b", strings.NewReader("x"), 1)
		if fine {
			require.NoError(t, err)
			continue
		}
		require.Equal(t, Denied, AsProblem(err).Kind)
		require.ErrorContains(t, err, "chmod 700")
		_, err = b.Size(t.Context(), "a/b")
		require.ErrorIs(t, err, ErrNotFound)
	}
}

// Another disk of prosa is mounted where the files go.
func TestAMoveStaysWithItsPlace(t *testing.T) {
	h := newHouse(t, 3)
	other, err := Open(t.Context(), h.pool, []Setting{{Name: "main", Var: "PROSA_STORAGE", Main: true, Address: "file://" + h.new + "-other"}})
	require.NoError(t, err)
	other.Close()
	job, err := h.files.Move(t.Context(), h.place(h.files, "new"), true)
	require.NoError(t, err)
	require.NoError(t, os.Rename(h.new, h.new+"-right"))
	require.NoError(t, os.Rename(h.new+"-other", h.new))
	ctx, stop := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	h.files.Work(ctx)
	stop()
	require.Equal(t, 3, inside(t, h.old))
	require.Equal(t, "3", h.text(`SELECT count(*)::text FROM sessions WHERE starts_with(raw_uri, $1)`, "file://"+h.old))

	require.NoError(t, os.RemoveAll(h.new))
	require.NoError(t, os.Rename(h.new+"-right", h.new))
	h.files = h.open()
	require.Equal(t, Done, h.run(h.files, job).State)
	require.Zero(t, inside(t, h.old))
	h.requireWhole(h.files)
}

func TestAnotherOptionIsTheSamePlace(t *testing.T) {
	h := newHouse(t, 1)
	require.NoError(t, os.RemoveAll(h.old))
	require.NoError(t, os.MkdirAll(h.old, 0o700))
	f, err := Open(t.Context(), h.pool, []Setting{{Name: "main", Var: "PROSA_STORAGE", Main: true, Address: "file://" + h.old}})
	require.NoError(t, err)
	t.Cleanup(f.Close)
	require.Equal(t, Emptied, f.places[0].Health().Problem.Kind)
}

func TestCleanKeepsTheLastGoodCopy(t *testing.T) {
	h := newHouse(t, 3)
	h.do(h.files.Move(t.Context(), h.place(h.files, "new"), false))
	h.spoil(h.path("s001"))
	job := h.do(h.files.Clean(t.Context()))
	require.EqualValues(t, 1, job.Failed)
	require.Equal(t, 1, inside(t, h.old))
	require.Equal(t, "1", h.text(`SELECT count(*)::text FROM sync_state WHERE last_hash = ''`), "the device keeps its file")
	job = h.do(h.files.Check(t.Context(), true))
	require.EqualValues(t, 1, job.Fixed)
	h.requireWhole(h.files)
}

// The file may be lost with its place, so a device keeps its own.
func TestAPlaceThatIsNotSetUpAnymore(t *testing.T) {
	h := newHouse(t, 2)
	away, err := Open(t.Context(), h.pool, []Setting{{Name: "main", Var: "PROSA_STORAGE", Main: true, Address: "file://" + h.new}})
	require.NoError(t, err)
	t.Cleanup(away.Close)
	job, err := away.Check(t.Context(), true)
	require.NoError(t, err)
	require.False(t, h.held(away, "s000"), "also before the check")
	require.EqualValues(t, 2, h.run(away, job).Failed)
	require.Equal(t, "2", h.text(`SELECT count(*)::text FROM sync_state WHERE last_hash = ''`))
	// The place is back.
	h.do(h.files.Check(t.Context(), false))
	require.Equal(t, "0", h.text(`SELECT count(*)::text FROM sync_state WHERE last_hash = ''`))
}

func TestAServerThatDoesNotKnowTheChoice(t *testing.T) {
	h := newHouse(t, 1)
	behind, err := Open(t.Context(), h.pool, h.settings()[:1])
	require.NoError(t, err)
	t.Cleanup(behind.Close)
	require.NoError(t, h.files.Choose(t.Context(), h.place(h.files, "new")))
	_, _, err = behind.Put(t.Context(), "k", strings.NewReader("x"), 1, "")
	require.Equal(t, Unset, AsProblem(err).Kind)
	require.ErrorContains(t, err, h.new)
	require.NoError(t, behind.Choose(t.Context(), behind.places[0]))
	_, _, err = behind.Put(t.Context(), "k", strings.NewReader("x"), 1, "")
	require.NoError(t, err)
}

// An unmounted disk leaves an empty folder, also when nothing was moved there yet.
func TestAnEmptyPlaceIsUsedOnlyWhenToldTo(t *testing.T) {
	h := newHouse(t, 2)
	require.NoError(t, os.RemoveAll(h.new))
	require.NoError(t, os.MkdirAll(h.new, 0o700))
	files := h.open()
	fresh := h.place(files, "new")
	require.Equal(t, Emptied, fresh.Health().Problem.Kind)
	left, err := os.ReadDir(h.new)
	require.NoError(t, err)
	require.Empty(t, left, "it may be the mount point of a disk that is away")
	_, err = files.Move(t.Context(), fresh, true)
	require.Equal(t, Emptied, AsProblem(err).Kind)
	require.Zero(t, inside(t, h.new))
	require.Error(t, h.place(files, "main").AcceptEmpty(t.Context()))
	id := fresh.ID()
	require.NoError(t, fresh.AcceptEmpty(t.Context()))
	require.Equal(t, id, fresh.ID())
	job, err := files.Move(t.Context(), fresh, true)
	require.NoError(t, err)
	require.Equal(t, Done, h.run(files, job).State)
	h.requireWhole(files)
}

// The disk died, and a new one is at the same address.
func TestADiskThatWasReplaced(t *testing.T) {
	h := newHouse(t, 2)
	require.NoError(t, os.RemoveAll(h.old))
	require.NoError(t, os.MkdirAll(h.old, 0o700))
	files := h.open()
	main := h.place(files, "main")
	_, _, err := files.Put(t.Context(), "k", strings.NewReader("x"), 1, "")
	require.Equal(t, Emptied, AsProblem(err).Kind)
	require.False(t, h.held(files, "s000"))
	require.NoError(t, main.AcceptEmpty(t.Context()))
	require.False(t, h.held(files, "s000"), "also when the check never comes")
	job, err := files.Check(t.Context(), false)
	require.NoError(t, err)
	require.EqualValues(t, 2, h.run(files, job).Failed)
	h.files = files
	h.push("s000", "again")
	h.push("s001", "again")
	h.requireWhole(files)
}

func TestOneConnectionIsEnoughToStart(t *testing.T) {
	h := newHouse(t, 0)
	cfg := h.pool.Config().Copy()
	cfg.MaxConns = 1
	one, err := pgxpool.NewWithConfig(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(one.Close)
	started := time.Now()
	f, err := Open(t.Context(), one, []Setting{{Name: "main", Var: "PROSA_STORAGE", Main: true, Address: "postgres://"}})
	require.NoError(t, err)
	t.Cleanup(f.Close)
	require.Less(t, time.Since(started), 10*time.Second)
}

func TestACopyThatIsGoingIsNotUsed(t *testing.T) {
	h := newHouse(t, 1)
	h.do(h.files.Move(t.Context(), h.place(h.files, "new"), false))
	h.exec(`UPDATE storage_copies SET going = TRUE`) // its removal may still arrive
	h.spoil(h.path("s000"))
	job := h.do(h.files.Check(t.Context(), true))
	require.EqualValues(t, 1, job.Failed)
	require.Contains(t, h.path("s000"), h.new)
}

// The size of a damaged file can be right, also after its place was away.
func TestAQuickLookDoesNotClearDamage(t *testing.T) {
	h := newHouse(t, 1)
	h.spoil(h.path("s000"))
	h.do(h.files.Check(t.Context(), true))
	held := func() string { return h.text(`SELECT last_hash FROM sync_state`) }
	require.Empty(t, held())

	away, err := Open(t.Context(), h.pool, []Setting{{Name: "other", Var: "PROSA_STORAGE", Main: true, Address: "file://" + h.new}})
	require.NoError(t, err)
	t.Cleanup(away.Close)
	job, err := away.Check(t.Context(), false)
	require.NoError(t, err)
	h.run(away, job)

	h.do(h.files.Check(t.Context(), false))
	require.Empty(t, held(), "the device keeps its file")
	require.Equal(t, "damaged", h.text(`SELECT kind FROM storage_problems`))
	h.spoil(h.path("s000")) // the byte is back
	h.do(h.files.Check(t.Context(), false))
	require.NotEmpty(t, held())
	require.Equal(t, "0", h.text(`SELECT count(*)::text FROM storage_problems`))
}

func TestAnyGoodCopyRepairs(t *testing.T) {
	h := newHouse(t, 1)
	third := h.new + "-third"
	files, err := Open(t.Context(), h.pool, append(h.settings(), Setting{Name: "third", Var: "PROSA_STORAGE_THIRD", Address: "file://" + third}))
	require.NoError(t, err)
	t.Cleanup(files.Close)
	h.files = files
	h.do(files.Move(t.Context(), h.place(files, "new"), false))
	middle := h.path("s000")
	h.do(files.Move(t.Context(), h.place(files, "third"), false))
	h.spoil(middle)
	h.spoil(h.path("s000"))
	job := h.do(files.Check(t.Context(), true))
	require.EqualValues(t, 1, job.Fixed)
	h.requireWhole(files)
}

// A commit whose answer was lost may still be on its way.
func TestNamesWaitsForACommit(t *testing.T) {
	h := newHouse(t, 1)
	slow, err := h.pool.Begin(t.Context())
	require.NoError(t, err)
	_, err = names(t.Context(), slow, "s000")
	require.NoError(t, err)
	_, err = slow.Exec(t.Context(), `UPDATE sessions SET raw_uri = 'file:///next'`)
	require.NoError(t, err)
	time.AfterFunc(200*time.Millisecond, func() { _ = slow.Commit(t.Context()) })
	var uri string
	require.NoError(t, pgx.BeginFunc(t.Context(), h.pool, func(tx pgx.Tx) error {
		uri, err = names(t.Context(), tx, "s000")
		return err
	}))
	require.Equal(t, "file:///next", uri)
}

func TestAPushSeesThatTheChoiceChanged(t *testing.T) {
	h := newHouse(t, 1)
	uri := h.text(`SELECT raw_uri FROM sessions`)
	still := func() (ok bool) {
		require.NoError(t, pgx.BeginFunc(t.Context(), h.pool, func(tx pgx.Tx) (err error) {
			ok, err = h.files.StillCurrent(t.Context(), tx, uri)
			return err
		}))
		return ok
	}
	require.True(t, still())
	// A move waits for the push that is committing.
	push, err := h.pool.Begin(t.Context())
	require.NoError(t, err)
	_, err = h.files.StillCurrent(t.Context(), push, uri)
	require.NoError(t, err)
	chosen := make(chan error, 1)
	go func() { chosen <- h.files.Choose(t.Context(), h.place(h.files, "new")) }()
	select {
	case err := <-chosen:
		t.Fatalf("the choice did not wait: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	require.NoError(t, push.Commit(t.Context()))
	require.NoError(t, <-chosen)
	require.False(t, still())
}

func TestServersThatStartTogetherAgree(t *testing.T) {
	h := newHouse(t, 0)
	fresh := h.new + "-fresh"
	ids := make(chan string, 6)
	for range cap(ids) {
		go func() {
			f, err := Open(h.Context(), h.pool, []Setting{{Name: "main", Var: "PROSA_STORAGE", Main: true, Address: "file://" + fresh}})
			if err != nil {
				ids <- err.Error()
				return
			}
			defer f.Close()
			ids <- f.places[0].ID()
		}()
	}
	first := <-ids
	for range cap(ids) - 1 {
		require.Equal(t, first, <-ids)
	}
	require.Equal(t, "1", h.text(`SELECT count(*)::text FROM storage_places WHERE id = $1`, first))
}

func TestAFileThatChangesIsNotStored(t *testing.T) {
	h := newHouse(t, 0)
	require.NoError(t, h.files.Choose(t.Context(), h.place(h.files, "new")))
	_, _, err := h.files.Put(t.Context(), "k", strings.NewReader("cut sho"), 9, "")
	require.ErrorIs(t, err, errOther)
	_, _, err = h.files.Put(t.Context(), "k", strings.NewReader("different"), 9, strings.Repeat("0", 64))
	require.ErrorIs(t, err, errOther)
	require.Zero(t, inside(t, h.new))
	require.Nil(t, h.place(h.files, "new").Health().Problem, "the place is not to blame")
}

func TestSecretsStayOutOfErrors(t *testing.T) {
	const sas = "sv=2024-11-04&sp=rwdl&sig=DISTINCTIVE"
	refuses := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("<Error><Message>Not allowed.\nThe URL was " + r.URL.String() + "</Message><AuthenticationErrorDetail>" + r.URL.RawQuery + "</AuthenticationErrorDetail></Error>"))
	}))
	t.Cleanup(refuses.Close)
	for _, at := range []string{"http://127.0.0.1:1", refuses.URL} {
		b := mustOpen(t, subject{setting: Setting{Var: "PROSA_STORAGE", Address: "azblob://account/raw?endpoint=" + at, Secret: sas}})
		p := AsProblem(b.Put(t.Context(), "x", strings.NewReader("x"), 1))
		require.NotNil(t, p)
		require.NotContains(t, p.Error()+p.Err.Error(), "DISTINCTIVE")
	}
	for _, end := range []string{"https://key:DISTINCTIVE@host", "https://host?sig=DISTINCTIVE", "https://host%23DISTINCTIVE", "DISTINCTIVE:%zz"} {
		_, err := Setting{Var: "PROSA_STORAGE", Address: "s3://bucket?endpoint=" + end}.parse(nil)
		require.Error(t, err, end)
		require.NotContains(t, err.Error(), "DISTINCTIVE")
	}
}
