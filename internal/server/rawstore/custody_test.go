package rawstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pkg/sftp"
	"github.com/stretchr/testify/require"

	migrations "github.com/c3-oss/prosa/migrations/server"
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
	there, _ := held(h.text(`SELECT raw_uri FROM sessions WHERE id = $1`, id))
	return there && h.text(`SELECT last_hash FROM sync_state WHERE session_id = $1`, id) != ""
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

// calls does something right before the calls with these numbers.
type calls struct {
	n  int
	do map[int]func()
}

func (c *calls) next() {
	if do := c.do[c.n]; do != nil {
		do()
	}
	c.n++
}

// swapped is a folder where other disks come and go between the calls.
type swapped struct {
	*folder
	*calls
}

func (s swapped) Hold() (Backend, error) {
	s.next()
	held, err := s.folder.Hold()
	if err != nil {
		return nil, err
	}
	return swapped{held.(*folder), s.calls}, nil
}

func (s swapped) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	s.next()
	return s.folder.Open(ctx, key, offset, length)
}

func (s swapped) Put(ctx context.Context, key string, body io.ReadSeeker, size int64) error {
	s.next()
	return s.folder.Put(ctx, key, body, size)
}

func (s swapped) Remove(ctx context.Context, key string) error {
	s.next()
	return s.folder.Remove(ctx, key)
}

// disks is a place and another one of the same prosa that can take its address.
type disks struct {
	*house
	place *Place
	right *folder
	dir   string // what is at the address, and next to it the one that is away
	calls *calls
}

func newDisks(t *testing.T, far bool) *disks {
	t.Helper()
	h := newHouseHere(t, 0)
	d := &disks{house: h, dir: h.new, calls: &calls{do: map[int]func(){}}}
	setting := h.settings()[1]
	if far {
		setting = startSFTP(t, nil)
		setting.Name, setting.Var = "new", "PROSA_STORAGE_NEW"
		_, at, _ := strings.Cut(strings.TrimPrefix(setting.Address, "sftp://"), "/")
		at, _, _ = strings.Cut(at, "?")
		d.dir = "/" + at
	}
	setting.Address += map[bool]string{true: "&", false: "?"}[far] + "compress=off"
	files, err := Open(t.Context(), h.pool, []Setting{h.settings()[0], setting})
	require.NoError(t, err)
	t.Cleanup(files.Close)
	h.files, d.place = files, h.place(files, "new")
	require.NoError(t, d.place.Health().Problem.orNil())
	d.right, _ = d.place.backend.(*folder)
	return d
}

func (p *Problem) orNil() error {
	if p == nil {
		return nil
	}
	return p
}

// copied makes the other disk: the same files with a mark of its own. prosa has opened it
// once as a place.
func (d *disks) copied() {
	d.Helper()
	require.NoError(d, os.CopyFS(d.dir+"-other", os.DirFS(d.dir)))
	require.NoError(d, os.WriteFile(filepath.Join(d.dir+"-other", markName), []byte(`{"id":"other"}`), 0o600))
	d.exec(`INSERT INTO storage_places(id, base, address, name) VALUES ('other', 'file:///other/', 'other', 'other')`)
}

// between swaps the disks before the calls with these numbers.
func (d *disks) between(swaps ...int) {
	turn := func() {
		away := map[bool]string{true: "-other", false: "-right"}
		_, err := os.Stat(d.dir + "-other")
		require.NoError(d, os.Rename(d.dir, d.dir+away[err != nil]))
		require.NoError(d, os.Rename(d.dir+away[err == nil], d.dir))
	}
	d.calls = &calls{do: map[int]func(){}}
	for _, at := range swaps {
		d.calls.do[at] = turn
	}
	d.place.backend = swapped{d.right, d.calls}
}

// settle puts the right disk back.
func (d *disks) settle() (other string) {
	d.place.backend = d.right
	if _, err := os.Stat(d.dir + "-right"); err == nil {
		require.NoError(d, os.Rename(d.dir, d.dir+"-other"))
		require.NoError(d, os.Rename(d.dir+"-right", d.dir))
	}
	d.place.look(d.Context())
	require.Nil(d, d.place.Health().Problem)
	return d.dir + "-other"
}

// Another disk comes at any moment of a write, and in half of the cases goes again.
func TestADiskSwappedDuringAWrite(t *testing.T) {
	t.Parallel()
	d := newDisks(t, false)
	d.copied()
	for at := range 7 {
		for back := at + 1; back < 8; back++ {
			d.between(at, back)
			uri, _, err := d.place.put(t.Context(), "", fmt.Sprintf("dev/%d-%d", at, back), strings.NewReader("body"), 4, "")
			other := d.settle()
			require.Zero(t, inside(t, other), "%d %d", at, back)
			if err != nil {
				continue
			}
			body, err := os.ReadFile(filepath.Join(d.dir, strings.TrimPrefix(uri, d.place.Base())))
			require.NoError(t, err, "%d %d", at, back)
			require.Equal(t, "body", string(body))
		}
	}
}

// The other disk is a copy, so a file with the same name is there.
func TestADiskSwappedDuringARemoval(t *testing.T) {
	t.Parallel()
	d := newDisks(t, false)
	uri, _, err := d.place.put(t.Context(), "", "dev/k", strings.NewReader("body"), 4, "")
	require.NoError(t, err)
	key := strings.TrimPrefix(uri, d.place.Base())
	d.copied()
	for at := range 8 {
		for back := at + 1; back < 9; back++ {
			d.between(at, back)
			_ = d.files.Remove(t.Context(), uri)
			other := d.settle()
			require.FileExists(t, filepath.Join(other, key), "%d %d", at, back)
			require.NoError(t, d.files.Remove(t.Context(), uri))
			require.Zero(t, inside(t, d.dir), "%d %d", at, back)
			require.NoError(t, os.MkdirAll(filepath.Join(d.dir, "dev"), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(d.dir, key), []byte("body"), 0o600))
		}
	}
}

// A disk behind SFTP can be swapped at any moment, so no reading there makes a file go.
func TestWhatIsReadOverSFTPDeletesNothing(t *testing.T) {
	t.Parallel()
	d := newDisks(t, true)
	near := d.files.places[0]
	d.push("s000", "first")
	d.push("s001", "second")
	hash := d.text(`SELECT raw_hash FROM sessions WHERE id = 's000'`)
	old := d.path("s000")
	proven := func() bool {
		held, err := d.files.Held(t.Context(), d.pool)
		require.NoError(t, err)
		there, proven := held(d.text(`SELECT raw_uri FROM sessions WHERE id = 's000'`))
		require.True(t, there)
		return proven
	}
	require.True(t, proven())

	_, err := d.files.Move(t.Context(), d.place, true)
	require.Equal(t, Unproven, AsProblem(err).Kind)
	active, err := d.files.Active(t.Context())
	require.NoError(t, err)
	require.Nil(t, active, "it is said before anything begins")
	job := d.do(d.files.Move(t.Context(), d.place, false))
	require.EqualValues(t, 2, job.DoneFiles)
	d.requireWhole(d.files)
	require.False(t, proven())
	held, err := d.files.Confirm(t.Context(), "s000", hash)
	require.ErrorIs(t, err, ErrUnproven)
	require.False(t, held)

	at := d.text(`SELECT raw_uri FROM sessions WHERE id = 's000'`)
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // the client of the push is gone
	require.True(t, d.files.Outlives(ctx, "file://"+old, at))
	require.False(t, d.files.Outlives(ctx, at, "file://"+old))
	require.False(t, d.files.Outlives(ctx, at, at))

	copies, err := d.files.Copies(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, 2, copies.Files)
	require.EqualValues(t, 2, copies.Stay)
	_, err = d.files.Clean(t.Context())
	require.ErrorIs(t, err, ErrUnproven)
	active, err = d.files.Active(t.Context())
	require.NoError(t, err)
	require.Nil(t, active)

	// The file of one session comes back to the folder, and only its old copies go. The other
	// one goes to SFTP when the clean has begun.
	require.NoError(t, d.files.Choose(t.Context(), near))
	d.push("s000", "first")
	d.push("s001", "second")
	job, err = d.files.Clean(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, 2, job.TotalFiles)
	require.NoError(t, d.files.Choose(t.Context(), d.place))
	d.push("s001", "second")
	second := d.text(`SELECT uri FROM storage_copies WHERE session_id = 's001'`)
	job = d.run(d.files, job)
	require.Equal(t, Done, job.State, job.Note)
	require.EqualValues(t, 1, job.DoneFiles)
	require.EqualValues(t, 1, job.Kept)
	require.NoFileExists(t, old)
	require.FileExists(t, strings.TrimPrefix(second, "file://"))

	job = d.do(d.files.Move(t.Context(), near, true))
	require.Equal(t, Done, job.State, job.Note)
	require.Zero(t, job.Kept)
	held, err = d.files.Confirm(t.Context(), "s000", hash)
	require.NoError(t, err)
	require.True(t, held)
	d.do(d.files.Clean(t.Context()))
	copies, err = d.files.Copies(t.Context())
	require.NoError(t, err)
	require.Zero(t, copies.Files)
	d.requireWhole(d.files)
}

// A file that has not the name prosa gives may be in use elsewhere under the same one.
func TestAFileThatCameWithoutProsaStays(t *testing.T) {
	h := newHouse(t, 0)
	theirs := h.old + "/a.jsonl"
	require.NoError(t, os.WriteFile(theirs, []byte("theirs"), 0o600))
	h.exec(`INSERT INTO storage_copies(uri, session_id, raw_hash, size) VALUES ($1, 'gone', '', 6)`, "file://"+theirs)
	job := h.do(h.files.Clean(t.Context()))
	require.Equal(t, Done, job.State)
	require.EqualValues(t, 1, job.Kept)
	require.Zero(t, job.Failed, "no file of a session is damaged")
	require.FileExists(t, theirs)
	require.NoError(t, os.Remove(theirs))
	job = h.do(h.files.Clean(t.Context()))
	require.Zero(t, job.Kept)
	require.Equal(t, "0", h.text(`SELECT count(*)::text FROM storage_copies`))
}

// other makes another place of the same prosa, and swap puts it where "new" is.
func (h *house) other() (id string) {
	h.Helper()
	f, err := Open(h.Context(), h.pool, []Setting{{Name: "main", Var: "PROSA_STORAGE", Main: true, Address: "file://" + h.new + "-other"}})
	require.NoError(h, err)
	defer f.Close()
	return f.Places()[0].ID()
}

func (h *house) swap() {
	h.Helper()
	require.NoError(h, os.Rename(h.new, h.new+"-right"))
	require.NoError(h, os.Rename(h.new+"-other", h.new))
}

// A key can be the same in two places, so a removal must not end up in the other one.
func TestADiskSwappedBeforeARemoval(t *testing.T) {
	h := newHouse(t, 0)
	h.other()
	require.NoError(t, h.files.Choose(t.Context(), h.place(h.files, "new")))
	uri, _, err := h.files.Put(t.Context(), "k", strings.NewReader("x"), 1, "")
	require.NoError(t, err)
	h.swap()
	theirs := strings.TrimPrefix(uri, "file://")
	require.NoError(t, os.WriteFile(theirs, []byte("y"), 0o600))
	require.Error(t, h.files.Remove(t.Context(), uri))
	require.FileExists(t, theirs)
	_, _, err = h.files.OpenURI(t.Context(), uri, 0, -1)
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrNotFound, "it is on the disk that is away")
}

// forget leaves the database as it was before there were places.
func (h *house) forget() {
	h.Helper()
	h.exec(`DELETE FROM storage_choice`)
	h.exec(`DELETE FROM storage_places`)
	_ = os.Remove(filepath.Join(h.old, markName))
}

// An upgrade needs one of the files that sessions name.
func TestAnUpgradeFindsItsFiles(t *testing.T) {
	h := newHouse(t, 5)
	h.forget()
	require.NoError(t, os.Remove(strings.TrimPrefix(h.text(`SELECT raw_uri FROM sessions ORDER BY md5(id) LIMIT 1`), "file://")))
	files := h.open()
	require.Equal(t, "file://"+h.old+"/", h.place(files, "main").Base())
	require.True(t, h.held(files, "s000"))
	require.FileExists(t, filepath.Join(h.old, markName))
}

// refusing is a place that refuses to open its mark, or to say that it has none.
type refusing struct{ Backend }

var errNo = &Problem{Kind: Denied, Say: "no", Err: errors.New("AccessDenied")}

func (r refusing) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if key == markName {
		return nil, errNo
	}
	return r.Backend.Open(ctx, key, offset, length)
}

// A key that may write everything and read all but the mark proves nothing: the mark
// may be the one of another prosa.
func TestAMarkThatCannotBeReadStays(t *testing.T) {
	h := newHouse(t, 2)
	mark := []byte(`{"id":"somebodyelse"}`)
	at := filepath.Join(h.old, markName)
	require.NoError(t, os.WriteFile(at, mark, 0o600))
	p := h.files.places[0]
	p.backend, p.joined = refusing{p.backend}, false
	check := func() {
		t.Helper()
		_, refused := p.Accept(t.Context())
		for _, err := range []error{p.join(t.Context()), refused} {
			require.Equal(t, Denied, AsProblem(err).Kind)
			require.ErrorContains(t, err, "the right to list")
		}
		_, _, err := p.put(t.Context(), "", "k", strings.NewReader("x"), 1, "")
		require.Equal(t, Denied, AsProblem(err).Kind)
		after, err := os.ReadFile(at)
		require.NoError(t, err)
		require.Equal(t, mark, after)
	}
	check()
	h.forget() // the same on an upgrade, with every file there
	require.NoError(t, os.WriteFile(at, mark, 0o600))
	check()
	require.Equal(t, "0", h.text(`SELECT count(*)::text FROM storage_places WHERE name = 'main'`))
}

// The mark of another prosa closes a place, whatever else is in it.
func TestTheMarkOfAnotherProsa(t *testing.T) {
	t.Parallel()
	mark := []byte(`{"id":"somebodyelse"}`)
	for name, prepare := range map[string]func(h *house){
		"known, with its files": func(*house) {},
		"known, without them":   func(h *house) { require.NoError(h, os.RemoveAll(filepath.Join(h.old, "dev"))) },
		"known, never used":     func(h *house) { h.exec(`DELETE FROM sessions`) },
		"an upgrade":            func(h *house) { h.forget() },
		"a new address":         func(h *house) { h.exec(`DELETE FROM sessions`); h.forget() },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHouse(t, 2)
			prepare(h)
			require.NoError(t, os.RemoveAll(filepath.Join(h.old, partDir)))
			require.NoError(t, os.WriteFile(filepath.Join(h.old, markName), mark, 0o600))
			before := h.text(`SELECT count(*)::text FROM storage_places`)
			f, err := Open(t.Context(), h.pool, h.settings()[:1])
			if strings.HasPrefix(name, "known") {
				require.NoError(t, err, "it worked before, so the server starts")
				t.Cleanup(f.Close)
				main := f.places[0]
				require.Equal(t, Stranger, main.Health().Problem.Kind)
				_, err = main.Accept(t.Context())
				require.Error(t, err)
				_, _, err = f.ReadURI(t.Context(), main.Base()+"dev/x", 0, -1)
				require.Equal(t, Stranger, AsProblem(err).Kind)
				_, _, err = f.Put(t.Context(), "k", strings.NewReader("x"), 1, "")
			}
			require.Equal(t, Stranger, AsProblem(err).Kind)
			require.Equal(t, before, h.text(`SELECT count(*)::text FROM storage_places`))
			after, err := os.ReadFile(filepath.Join(h.old, markName))
			require.NoError(t, err)
			require.Equal(t, mark, after)
			require.NoDirExists(t, filepath.Join(h.old, partDir))
		})
	}
}

// An upgrade on a folder or bucket without a single one of the recorded files.
func TestAnUpgradeThatFindsNoFileAsks(t *testing.T) {
	h := newHouse(t, 3)
	h.forget()
	require.NoError(t, os.Rename(h.old, h.old+"-away"))
	require.NoError(t, os.Mkdir(h.old, 0o700))
	files := h.open()
	main := h.place(files, "main")
	require.Equal(t, Unmarked, main.Health().Problem.Kind)
	left, err := os.ReadDir(h.old)
	require.NoError(t, err)
	require.Empty(t, left, "nothing is written before the owner decides")
	require.False(t, h.held(files, "s000"))
	for _, read := range []func(context.Context, string, int64, int64) (io.ReadCloser, int64, error){files.OpenURI, files.ReadURI} {
		_, _, err = read(t.Context(), h.text(`SELECT raw_uri FROM sessions LIMIT 1`), 0, -1)
		require.Equal(t, Unmarked, AsProblem(err).Kind)
	}
	_, _, err = files.Put(t.Context(), "k", strings.NewReader("x"), 1, "")
	require.Equal(t, Unmarked, AsProblem(err).Kind)

	// Put back, they are found again.
	require.NoError(t, os.RemoveAll(h.old))
	require.NoError(t, os.Rename(h.old+"-away", h.old))
	files = h.open()
	require.Equal(t, "file://"+h.old+"/", h.place(files, "main").Base())
	h.requireWhole(files)

	// Or the owner says that this is the place.
	h.forget()
	require.NoError(t, os.Rename(h.old, h.old+"-away"))
	require.NoError(t, os.Mkdir(h.old, 0o700))
	files = h.open()
	_, err = h.place(files, "main").Accept(t.Context())
	require.NoError(t, err)
	require.False(t, h.held(files, "s000"))
	_, _, err = files.Put(t.Context(), "k", strings.NewReader("x"), 1, "")
	require.NoError(t, err)
	job, err := files.Active(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, 3, h.run(files, job).Failed)
}

// The files that a new main place does not have may be in the one after it.
func TestTheNextSettingMayHaveTheFiles(t *testing.T) {
	h := newHouse(t, 2)
	h.forget()
	main, next := &Place{Address: "a", Setting: Setting{Name: "main"}}, &Place{Address: "b", Setting: Setting{Name: "next"}}
	files := &Files{pool: h.pool, log: slog.Default(), places: []*Place{main, next}}
	for i, p := range files.places {
		dir := []string{t.TempDir(), h.old}[i]
		p.backend, p.base0, p.Kind, p.Where, p.files = &folder{dir: dir}, "file://"+h.old+"/", "Folder", dir, files
		_ = p.join(t.Context())
	}
	require.Equal(t, Unmarked, main.Health().Problem.Kind)
	require.Equal(t, "file://"+h.old+"/", next.Base())
	h.requireWhole(files)
	require.NoError(t, main.join(t.Context()))
	require.Contains(t, main.Base(), "~")
}

// Whoever deleted the mark may have done so by mistake, or it is another folder.
func TestAPlaceWithoutItsMarkIsReadOnly(t *testing.T) {
	h := newHouse(t, 2)
	require.NoError(t, os.Remove(filepath.Join(h.old, markName)))
	require.NoError(t, os.Remove(strings.TrimPrefix(h.path("s001"), "file://")))
	files := h.open()
	main := h.place(files, "main")
	require.Equal(t, Unmarked, main.Health().Problem.Kind)
	uri := h.text(`SELECT raw_uri FROM sessions WHERE id = 's000'`)

	rc, _, err := files.ReadURI(t.Context(), uri, 0, -1)
	require.NoError(t, err)
	body, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.NoError(t, rc.Close())
	require.Equal(t, h.bodies["s000"], string(body))
	_, _, err = files.ReadURI(t.Context(), h.text(`SELECT raw_uri FROM sessions WHERE id = 's001'`), 0, -1)
	require.Equal(t, Unmarked, AsProblem(err).Kind, "nobody knows that it is lost")

	hash := h.text(`SELECT raw_hash FROM sessions WHERE id = 's000'`)
	_, err = files.Confirm(t.Context(), "s000", hash)
	require.Equal(t, Unmarked, AsProblem(err).Kind)
	require.False(t, h.held(files, "s000"))
	require.Error(t, files.Remove(t.Context(), uri))
	_, _, err = files.Put(t.Context(), "k", strings.NewReader("x"), 1, "")
	require.Equal(t, Unmarked, AsProblem(err).Kind)
	require.Equal(t, 1, inside(t, h.old))
	require.NoFileExists(t, filepath.Join(h.old, markName))

	id := main.ID()
	_, err = main.Accept(t.Context())
	require.NoError(t, err)
	require.Equal(t, id, main.ID())
	require.False(t, h.held(files, "s000"), "no check has read it yet")
	job, err := files.Active(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, 1, h.run(files, job).Failed)
	require.True(t, h.held(files, "s000"))
	require.False(t, h.held(files, "s001"))
	_, err = main.Accept(t.Context())
	require.Error(t, err, "there is nothing to accept")
}

// The mark goes while the server uses the place.
func TestAMarkThatGoesWhileAFileIsConfirmed(t *testing.T) {
	h := newHouse(t, 1)
	hash := h.text(`SELECT raw_hash FROM sessions`)
	held, err := h.files.Confirm(t.Context(), "s000", hash)
	require.NoError(t, err)
	require.True(t, held)
	require.NoError(t, os.Remove(filepath.Join(h.old, markName)))
	held, err = h.files.Confirm(t.Context(), "s000", hash)
	require.Equal(t, Unmarked, AsProblem(err).Kind)
	require.False(t, held)
}

// A bucket gets the mark of another prosa while the server uses it.
func TestAMarkThatChangesStopsTheNextWrite(t *testing.T) {
	h := newHouse(t, 0)
	p := h.files.places[0]
	p.backend = struct{ Backend }{p.backend} // not a disk
	require.NoError(t, os.WriteFile(filepath.Join(h.old, markName), []byte(`{"id":"somebodyelse"}`), 0o600))
	_, _, err := h.files.Put(t.Context(), "k", strings.NewReader("x"), 1, "")
	require.Equal(t, Stranger, AsProblem(err).Kind)
	require.Zero(t, inside(t, h.old))
}

// The first start of a place that may not be written leaves nothing behind.
func TestAFirstStartThatFailsCanBeTriedAgain(t *testing.T) {
	h := newHouse(t, 0)
	h.forget()
	p := h.files.places[0]
	right := p.backend
	p.backend, p.joined = failing{Backend: right}, false
	require.Equal(t, Denied, AsProblem(p.join(t.Context())).Kind)
	require.Equal(t, "0", h.text(`SELECT count(*)::text FROM storage_places`))
	// The answer to the write is lost, and the mark is there.
	p.backend = failing{Backend: right, after: true}
	require.NoError(t, p.join(t.Context()))
	require.Equal(t, p.ID(), h.text(`SELECT id FROM storage_places`))
}

// failing is a place whose writes fail, also after they have worked.
type failing struct {
	Backend
	after bool
}

func (f failing) Create(ctx context.Context, key string, body []byte) error {
	if f.after {
		_ = f.Backend.Create(ctx, key, body)
	}
	return errNo
}

// crowded is a place where another prosa writes its mark at the same moment.
type crowded struct {
	Backend
	theirs string
}

func (c crowded) Create(ctx context.Context, key string, body []byte) error {
	if err := c.Backend.Create(ctx, key, []byte(c.theirs)); err != nil {
		return err
	}
	return c.Backend.Create(ctx, key, body)
}

func TestTwoProsasThatStartTogether(t *testing.T) {
	h := newHouse(t, 0)
	h.forget()
	p := h.files.places[0]
	p.backend, p.joined = crowded{p.backend, `{"id":"somebodyelse"}`}, false
	require.Equal(t, Stranger, AsProblem(p.join(t.Context())).Kind)
	after, err := os.ReadFile(filepath.Join(h.old, markName))
	require.NoError(t, err)
	require.Equal(t, `{"id":"somebodyelse"}`, string(after))
	require.Equal(t, "0", h.text(`SELECT count(*)::text FROM storage_places`))
}

// Some services speak S3 and refuse a write with a condition.
func TestCreateWithoutConditions(t *testing.T) {
	t.Parallel()
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.Header.Get("If-None-Match") == "" {
			t.Errorf("%s without a condition", r.Method)
		}
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = w.Write([]byte("<Error><Code>NotImplemented</Code></Error>"))
	}))
	t.Cleanup(service.Close)
	b := mustOpen(t, subject{setting: Setting{Var: "PROSA_STORAGE", Address: "s3://bucket?region=us-east-1&endpoint=" + service.URL, Key: "k", Secret: "s"}})
	require.ErrorIs(t, b.Create(t.Context(), "mark", []byte("x")), errNoCreate)
}

type plain struct{ Backend }

func (plain) Create(context.Context, string, []byte) error { return errNoCreate }

func TestAPlaceWithoutConditionsWaitsForTheOwner(t *testing.T) {
	h := newHouse(t, 0)
	h.forget()
	p := h.files.places[0]
	p.backend, p.joined = plain{p.backend}, false
	for range 2 {
		require.Equal(t, Unclaimed, AsProblem(p.join(t.Context())).Kind)
		require.NoFileExists(t, filepath.Join(h.old, markName))
		require.Equal(t, "0", h.text(`SELECT count(*)::text FROM storage_places`))
	}
	// No session is there, so there is nothing to check, and another job is no obstacle.
	other, err := h.files.Check(t.Context(), true)
	require.NoError(t, err)
	require.NoError(t, h.files.SetState(t.Context(), other.ID, Paused))
	check, err := p.Accept(t.Context())
	require.NoError(t, err)
	require.Nil(t, check)
	_, _, err = h.files.Put(t.Context(), "k", strings.NewReader("x"), 1, "")
	require.NoError(t, err)
}

// That the mark was missing a moment ago says nothing about what is there now.
func TestReadingLooksForTheMarkAnew(t *testing.T) {
	h := newHouse(t, 1)
	at := filepath.Join(h.old, markName)
	require.NoError(t, os.Remove(at))
	uri := h.text(`SELECT raw_uri FROM sessions`)
	rc, _, err := h.files.ReadURI(t.Context(), uri, 0, -1)
	require.NoError(t, err)
	require.NoError(t, rc.Close())
	require.NoError(t, os.WriteFile(at, []byte(`{"id":"somebodyelse"}`), 0o600))
	_, _, err = h.files.ReadURI(t.Context(), uri, 0, -1)
	require.Error(t, err)
}

// slow is a place whose mark takes a while to be written.
type slow struct {
	Backend
	reached, goOn chan struct{}
}

func (s slow) Create(ctx context.Context, key string, body []byte) error {
	close(s.reached)
	<-s.goOn
	return s.Backend.Create(ctx, key, body)
}

// The check of an accepted place can be claimed before its mark is there.
func TestTheCheckWaitsForTheAcceptedPlace(t *testing.T) {
	h := newHouse(t, 70)
	h.forget()
	require.NoError(t, os.Rename(filepath.Join(h.old, "dev"), h.old+"-dev"))
	files := h.open()
	main := h.place(files, "main")
	require.Equal(t, Unmarked, main.Health().Problem.Kind)
	s := slow{main.backend, make(chan struct{}), make(chan struct{})}
	main.backend = s
	accepted := make(chan error, 1)
	go func() { _, err := main.Accept(t.Context()); accepted <- err }()
	<-s.reached
	require.NoError(t, os.Rename(h.old+"-dev", filepath.Join(h.old, "dev")))
	ctx, stop := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	files.Work(ctx)
	stop()
	job, err := files.Active(t.Context())
	require.NoError(t, err)
	require.NotNil(t, job, "it is still waiting")
	require.Zero(t, job.Failed)
	close(s.goOn)
	require.NoError(t, <-accepted)
	job = h.run(files, job)
	require.Equal(t, Done, job.State)
	require.Zero(t, job.Failed)
	require.True(t, h.held(files, "s000"))
}

// losing is a place that loses its mark while a file is read.
type losing struct {
	Backend
	mark string
}

func (l losing) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if key != markName {
		_ = os.Remove(l.mark)
	}
	return l.Backend.Open(ctx, key, offset, length)
}

// The same files without the mark can be a backup that will be unmounted again.
func TestAJobGoesByFilesOnlyWithTheMark(t *testing.T) {
	h := newHouse(t, 2)
	h.do(h.files.Move(t.Context(), h.place(h.files, "new"), false))
	h.exec(`INSERT INTO storage_problems(session_id, kind, uri, detail) SELECT id, 'damaged', raw_uri, '' FROM sessions`)
	at := filepath.Join(h.new, markName)
	mark, err := os.ReadFile(at)
	require.NoError(t, err)
	p := h.place(h.files, "new")
	right := p.backend
	for _, backend := range []Backend{right, losing{right, at}} { // it is gone before, or goes meanwhile
		for _, start := range []func(context.Context) (*Job, error){h.files.Clean, func(ctx context.Context) (*Job, error) { return h.files.Check(ctx, true) }} {
			require.NoError(t, os.WriteFile(at, mark, 0o600))
			require.NoError(t, p.join(t.Context()))
			p.backend = backend
			if backend == right {
				require.NoError(t, os.Remove(at))
			}
			job, err := start(t.Context())
			require.NoError(t, err)
			ctx, stop := context.WithTimeout(t.Context(), 1200*time.Millisecond)
			h.files.Work(ctx)
			stop()
			require.Equal(t, 2, inside(t, h.old), "the old copies are the last ones with a mark")
			require.Equal(t, "2", h.text(`SELECT count(*)::text FROM storage_problems`))
			require.NoError(t, h.files.SetState(t.Context(), job.ID, Stopped))
			p.backend = right
		}
	}
}

// The check is a part of accepting, so it cannot be left out without a word.
func TestAcceptWaitsForItsTurn(t *testing.T) {
	h := newHouse(t, 2)
	job, err := h.files.Clean(t.Context())
	require.NoError(t, err)
	require.NoError(t, h.files.SetState(t.Context(), job.ID, Paused))
	require.NoError(t, os.Remove(filepath.Join(h.old, markName)))
	files := h.open()
	main := h.place(files, "main")
	_, err = main.Accept(t.Context())
	require.ErrorIs(t, err, ErrBusy)
	require.Equal(t, Unmarked, main.Health().Problem.Kind)
	require.NoFileExists(t, filepath.Join(h.old, markName))
	require.Equal(t, "0", h.text(`SELECT count(*)::text FROM storage_problems`))
	require.NoError(t, files.SetState(t.Context(), job.ID, Stopped))
	_, err = main.Accept(t.Context())
	require.NoError(t, err)
	job, err = files.Active(t.Context())
	require.NoError(t, err)
	require.True(t, job.Whole)
	require.Equal(t, Done, h.run(files, job).State)
	require.True(t, h.held(files, "s000"))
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
	h.other()
	job, err := h.files.Move(t.Context(), h.place(h.files, "new"), true)
	require.NoError(t, err)
	h.swap()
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
	require.Equal(t, Unmarked, f.places[0].Health().Problem.Kind)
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
	require.Equal(t, Unmarked, fresh.Health().Problem.Kind)
	left, err := os.ReadDir(h.new)
	require.NoError(t, err)
	require.Empty(t, left, "it may be the mount point of a disk that is away")
	_, err = files.Move(t.Context(), fresh, true)
	require.Equal(t, Unmarked, AsProblem(err).Kind)
	require.Zero(t, inside(t, h.new))
	_, err = h.place(files, "main").Accept(t.Context())
	require.Error(t, err)
	id := fresh.ID()
	other, err := files.Check(t.Context(), true)
	require.NoError(t, err)
	require.NoError(t, files.SetState(t.Context(), other.ID, Paused))
	check, err := fresh.Accept(t.Context())
	require.NoError(t, err)
	require.Nil(t, check, "no session has a file there, and the other job is no obstacle")
	require.NoError(t, files.SetState(t.Context(), other.ID, Stopped))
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
	require.Equal(t, Unmarked, AsProblem(err).Kind)
	require.False(t, h.held(files, "s000"))
	_, err = main.Accept(t.Context())
	require.NoError(t, err)
	require.False(t, h.held(files, "s000"), "also when the check never comes")
	job, err := files.Active(t.Context())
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

// The answer to a removal was lost, and the next try was refused. The first one can still
// arrive after a repair.
func TestARemovalThatArrivesLateTakesNoRepairedFile(t *testing.T) {
	h := newHouse(t, 1)
	old := h.path("s000")
	h.do(h.files.Move(t.Context(), h.place(h.files, "new"), false))
	p := h.files.places[0]
	right := p.backend
	for _, answer := range []Kind{Unreachable, Denied} {
		p.backend = answering{right, answer}
		uri := h.text(`SELECT raw_uri FROM sessions`)
		_, err := h.files.discard(t.Context(), "s000", h.text(`SELECT uri FROM storage_copies`), uri)
		require.Equal(t, answer, AsProblem(err).Kind)
	}
	p.backend = right
	h.spoil(h.path("s000"))
	require.NoError(t, h.files.Choose(t.Context(), p), "the old copy is where new files go")
	require.EqualValues(t, 1, h.do(h.files.Check(t.Context(), true)).Fixed)
	require.NoError(t, os.Remove(old))
	h.requireWhole(h.files)
}

// answering answers a removal with trouble of a kind.
type answering struct {
	Backend
	kind Kind
}

func (a answering) Remove(context.Context, string) error { return &Problem{Kind: a.kind, Say: "No."} }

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

// The version before 0050 reads one bucket. Going back must not cost a file.
func TestGoingBackKeepsTheFiles(t *testing.T) {
	h := newHouse(t, 0)
	down, err := fs.ReadFile(migrations.FS, "0050_storage.down.sql")
	require.NoError(t, err)
	back := func() error {
		tx, err := h.pool.Begin(t.Context())
		require.NoError(t, err)
		defer func() { _ = tx.Rollback(t.Context()) }()
		_, err = tx.Exec(t.Context(), string(down))
		return err
	}
	require.NoError(t, back(), "nothing is stored")
	h.exec(`INSERT INTO sessions(id, agent, device_id, started_at, last_activity_at, raw_uri, raw_hash, raw_size) VALUES ('a', 'codex', 'dev', now(), now(), 's3://raw/dev/a.jsonl', '', 1), ('b', 'codex', 'dev', now(), now(), 's3://raw/dev/b.jsonl', '', 1)`)
	require.NoError(t, back(), "as before 0050")
	for _, uri := range []string{"file:///data/b.jsonl", "s3://raw/dev/b.jsonl.zst", "s3://other/dev/b.jsonl", "postgres:dev/b.jsonl"} {
		h.exec(`UPDATE sessions SET raw_uri = $1 WHERE id = 'b'`, uri)
		require.ErrorContains(t, back(), "cannot read them", uri)
	}
	h.exec(`UPDATE sessions SET raw_uri = 's3://raw/dev/b.jsonl' WHERE id = 'b'`)
	h.exec(`INSERT INTO storage_blobs(key, part, size, data) VALUES ($1, 0, 1, 'x')`, markName)
	h.exec(`INSERT INTO storage_places(id, base, address, name) VALUES ('m', 's3://raw/', 's3://raw?endpoint=http%3A%2F%2Fminio%3A9000', 's3')`)
	require.NoError(t, back(), "every file is in the bucket again")
	h.exec(`UPDATE storage_places SET address = 's3://restored/raw?endpoint=http%3A%2F%2Fminio%3A9000' WHERE id = 'm'`)
	require.ErrorContains(t, back(), "cannot read them", "raw_uri says where the files were")
	h.exec(`UPDATE storage_places SET address = 's3://raw/dev/a?endpoint=one', base = 's3://raw/dev/a' WHERE id = 'm'`)
	h.exec(`INSERT INTO storage_places(id, base, address, name) VALUES ('n', 's3://raw/dev/b', 's3://raw/dev/b?endpoint=two', 's4')`)
	h.exec(`UPDATE sessions SET raw_uri = 's3://raw/dev/' || id || '/x.jsonl'`)
	h.exec(`UPDATE storage_places SET base = base || '/'`)
	require.ErrorContains(t, back(), "cannot read them", "two services with a bucket of that name")
	h.exec(`UPDATE storage_places SET address = replace(address, 'two', 'one')`)
	require.NoError(t, back(), "one service")
	h.exec(`INSERT INTO storage_blobs(key, part, size, data) VALUES ('left', 0, 1, 'x')`)
	require.ErrorContains(t, back(), "cannot read them")
}

// The mark stays in its place, so the next upgrade has to know it.
func TestGoingBackAndForthKeepsThePlaces(t *testing.T) {
	h := newHouse(t, 0)
	id := h.place(h.files, "main").ID()
	for _, name := range []string{"0050_storage.down.sql", "0050_storage.up.sql"} {
		sql, err := fs.ReadFile(migrations.FS, name)
		require.NoError(t, err)
		h.exec(string(sql))
	}
	p := h.place(h.open(), "main")
	require.Equal(t, id, p.ID())
	require.Nil(t, p.Health().Problem)
}

// A copy that prosa may not delete is still there, so it can stand in for a damaged file.
func TestACopyThatStaysCanRepair(t *testing.T) {
	h := newHouse(t, 1)
	theirs := filepath.Join(filepath.Dir(h.path("s000")), "copied.jsonl")
	require.NoError(t, os.Rename(h.path("s000"), theirs))
	h.exec(`UPDATE sessions SET raw_uri = $1`, "file://"+theirs)
	h.do(h.files.Move(t.Context(), h.place(h.files, "new"), false))
	require.EqualValues(t, 1, h.do(h.files.Clean(t.Context())).Kept)
	h.spoil(h.path("s000"))
	job := h.do(h.files.Check(t.Context(), true))
	require.EqualValues(t, 1, job.Fixed)
	h.requireWhole(h.files)
}

func TestAnUpgradeWithoutConditionsCanBeRead(t *testing.T) {
	h := newHouse(t, 2)
	h.forget()
	p := h.files.places[0]
	p.backend, p.joined = plain{p.backend}, false
	require.Equal(t, Unclaimed, AsProblem(p.join(t.Context())).Kind)
	rc, _, err := h.files.ReadURI(t.Context(), h.text(`SELECT raw_uri FROM sessions WHERE id = 's001'`), 0, -1)
	require.NoError(t, err)
	got, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.NoError(t, rc.Close())
	require.Equal(t, h.bodies["s001"], string(got))
	held, err := h.files.Holdings(t.Context())
	require.NoError(t, err)
	require.Len(t, held, 1)
	require.Same(t, p, held[0].Place)
	require.EqualValues(t, 2, held[0].Files)

	job, err := p.Accept(t.Context())
	require.Equal(t, Done, h.do(job, err).State)
	require.True(t, h.held(h.files, "s000"))
}

// The check that belongs to an accepted place does not stand in the way of the next try.
func TestAcceptCanBeTriedAgain(t *testing.T) {
	h := newHouse(t, 2)
	require.NoError(t, os.Remove(filepath.Join(h.old, markName)))
	p := h.files.places[0]
	p.look(t.Context())
	right := p.backend
	p.backend = failing{Backend: right}
	_, err := p.Accept(t.Context())
	require.ErrorIs(t, err, errNo)
	p.backend = right
	job, err := p.Accept(t.Context())
	require.Equal(t, Done, h.do(job, err).State)
	require.True(t, h.held(h.files, "s001"))
}

// flaky answers the first questions about a file with the errors that it has, and
// breaks off in the middle of it for the last one.
type flaky struct {
	Backend
	errs *[]error
}

func (f flaky) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	rc, err := f.Backend.Open(ctx, key, offset, length)
	if key == markName || err != nil || len(*f.errs) == 0 {
		return rc, err
	}
	next := (*f.errs)[0]
	*f.errs = (*f.errs)[1:]
	return limited{io.MultiReader(io.LimitReader(rc, 3), iotest.ErrReader(next)), rc}, nil
}

func TestAConnectionThatBreaksOffIsWaitedOut(t *testing.T) {
	h := newHouse(t, 1)
	p := h.files.places[0]
	p.backend = flaky{p.backend, &[]error{syscall.ECONNRESET, sftp.ErrSSHFxConnectionLost, io.ErrUnexpectedEOF}}
	job := h.do(h.files.Check(t.Context(), true))
	require.Equal(t, Done, job.State, job.Note)
	require.Zero(t, job.Failed)
}

// keeping is a bucket that lets nobody delete.
type keeping struct{ Backend }

func (keeping) Remove(context.Context, string) error { return &Problem{Kind: Denied, Say: "No."} }

func TestAPlaceThatKeepsEverythingTakesNewFiles(t *testing.T) {
	h := newHouse(t, 0)
	p := h.files.places[0]
	p.backend = keeping{p.backend}
	for range 3 {
		_ = p.failed(errNo)
		p.look(t.Context())
		require.Nil(t, p.Health().Problem)
		require.False(t, p.stuck)
	}
	require.Equal(t, 1, inside(t, h.old), "the next test uses the same name")
	require.Equal(t, "1", h.text(`SELECT count(*)::text FROM storage_copies WHERE starts_with(uri, $1)`, p.Base()+p.ID()+"-"), "clean knows it")
	steps := p.Test(t.Context())
	require.Equal(t, Denied, steps[len(steps)-1].Err.Kind)
	require.NoError(t, h.files.Choose(t.Context(), p), "it takes new files")
}

// lazy takes its time to remove a file.
type lazy struct{ *folder }

func (l lazy) Hold() (Backend, error) {
	held, err := l.folder.Hold()
	if err != nil {
		return nil, err
	}
	return lazy{held.(*folder)}, nil
}

func (l lazy) Remove(ctx context.Context, key string) error {
	time.Sleep(10 * time.Millisecond)
	return l.folder.Remove(ctx, key)
}

func TestAPauseKeepsTheNumbers(t *testing.T) {
	h := newHouse(t, 60)
	h.do(h.files.Move(t.Context(), h.place(h.files, "new"), false))
	p := h.files.places[0]
	p.backend = lazy{p.backend.(*folder)}
	job, err := h.files.Clean(t.Context())
	require.NoError(t, err)
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { h.files.Work(ctx); close(ended) }()
	require.Eventually(t, func() bool { return h.text(`SELECT (count(*) < 40)::text FROM storage_copies`) == "true" }, 10*time.Second, time.Millisecond)
	require.NoError(t, h.files.SetState(t.Context(), job.ID, Paused))
	time.Sleep(2 * jobTick)
	stop()
	<-ended
	job, err = h.files.Job(t.Context(), job.ID)
	require.NoError(t, err)
	require.Equal(t, Paused, job.State)
	require.Equal(t, h.text(`SELECT (60 - count(*))::text FROM storage_copies`), strconv.FormatInt(job.DoneFiles, 10))
	require.NoError(t, h.files.SetState(t.Context(), job.ID, Running))
	require.EqualValues(t, 60, h.run(h.files, job).DoneFiles)
}

// A clean that dies between two savings has removed more than its row says.
func TestACleanCountsWhatADeadServerRemoved(t *testing.T) {
	h := newHouse(t, 8)
	h.do(h.files.Move(t.Context(), h.place(h.files, "new"), false))
	job, err := h.files.Clean(t.Context())
	require.NoError(t, err)
	h.exec(`DELETE FROM storage_copies WHERE session_id < 's003'`)
	job = h.run(h.files, job)
	require.EqualValues(t, 8, job.DoneFiles)
	require.Equal(t, job.TotalBytes, job.DoneBytes)
}

func TestAReportThatIsTriedAgainCountsOnce(t *testing.T) {
	h := newHouse(t, 2)
	h.spoil(h.path("s000"))
	h.exec(`CREATE SEQUENCE hiccup`)
	h.exec(`CREATE FUNCTION hiccup() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF nextval('hiccup') = 1 THEN RAISE EXCEPTION 'hiccup'; END IF; RETURN NEW; END $$`)
	h.exec(`CREATE TRIGGER hiccup BEFORE INSERT ON storage_problems FOR EACH ROW EXECUTE FUNCTION hiccup()`)
	job := h.do(h.files.Check(t.Context(), true))
	require.Equal(t, Done, job.State)
	require.EqualValues(t, 1, job.Failed)
	require.EqualValues(t, 2, job.DoneFiles)
}

// One place can be a folder inside another, also one with the name of a device.
func TestAPlaceInsideAnother(t *testing.T) {
	outer := func(h *house) Setting {
		return Setting{Name: "outer", Var: "PROSA_STORAGE_OUTER", Address: "file://" + h.new}
	}
	inner := func(h *house) Setting {
		return Setting{Name: "inner", Var: "PROSA_STORAGE_INNER", Address: "file://" + h.new + "/dev"}
	}
	for first, order := range map[string][]func(*house) Setting{"outer first": {outer, inner}, "inner first": {inner, outer}} {
		t.Run(first, func(t *testing.T) {
			h := newHouse(t, 1)
			h.new += "-shared"
			require.NoError(t, os.MkdirAll(h.new+"/dev", 0o700))
			for n := range order { // the second one may come later
				settings := []Setting{h.settings()[0]}
				for _, one := range order[:n+1] {
					settings = append(settings, one(h))
				}
				files, err := Open(t.Context(), h.pool, settings)
				require.NoError(t, err)
				t.Cleanup(files.Close)
				h.files = files
			}
			for _, name := range []string{"outer", "inner"} {
				p := h.place(h.files, name)
				require.Nil(t, p.Health().Problem)
				require.NoError(t, h.files.Choose(t.Context(), p))
				h.push("s000", "in "+name)
				uri := h.text(`SELECT raw_uri FROM sessions`)
				require.NoError(t, pgx.BeginFunc(t.Context(), h.pool, func(tx pgx.Tx) error {
					current, err := h.files.StillCurrent(t.Context(), tx, uri)
					require.True(t, current, uri)
					return err
				}))
				held, err := h.files.Holdings(t.Context())
				require.NoError(t, err)
				require.Same(t, p, held[0].Place)
				h.requireWhole(h.files)
			}
		})
	}
}

func TestAPartThatIsGoneFromPostgres(t *testing.T) {
	h := newHouse(t, 0)
	h.push("s000", string(noise(4<<20)))
	files, err := Open(t.Context(), h.pool, append(h.settings(), Setting{Name: "db", Var: "PROSA_STORAGE_DB", Address: "postgres:"}))
	require.NoError(t, err)
	t.Cleanup(files.Close)
	h.files = files
	h.do(files.Move(t.Context(), h.place(files, "db"), false))
	h.exec(`DELETE FROM storage_blobs WHERE part = 2`)
	job := h.do(files.Check(t.Context(), true))
	require.Equal(t, Done, job.State)
	require.EqualValues(t, 1, job.Fixed)
	h.requireWhole(files)
}

// The outer one may hold files from before there were places, so it keeps its base.
func TestTheInnerPlaceMakesRoomForTheOuterOne(t *testing.T) {
	h := newHouse(t, 0)
	require.NoError(t, os.MkdirAll(h.old+"-shared/dev", 0o700))
	files, err := Open(t.Context(), h.pool, []Setting{
		{Name: "inner", Var: "PROSA_STORAGE", Main: true, Address: "file://" + h.old + "-shared/dev"},
		{Name: "outer", Var: "PROSA_STORAGE_OUTER", Address: "file://" + h.old + "-shared"},
	})
	require.NoError(t, err)
	t.Cleanup(files.Close)
	require.Contains(t, h.place(files, "inner").Base(), "/dev/~")
	require.Equal(t, "file://"+h.old+"-shared/", h.place(files, "outer").Base())
}

// One file that the server may not read, or on a bad part of a disk.
func TestAFileThatCannotBeReadIsReported(t *testing.T) {
	bad := map[string]func(h *house){
		"rights": func(h *house) { require.NoError(h, os.Chmod(h.path("s001"), 0)) },
		"disk": func(h *house) {
			p := h.files.places[0]
			p.backend = scratched{p.backend, "/s001/"}
		},
	}
	for name, spoil := range bad {
		t.Run(name, func(t *testing.T) {
			if name == "rights" && os.Getuid() == 0 {
				t.Skip("root may read everything")
			}
			h := newHouse(t, 4)
			spoil(h)
			for _, whole := range []bool{true, false} {
				job := h.do(h.files.Check(t.Context(), whole))
				require.Equal(t, Done, job.State, job.Note)
				require.EqualValues(t, 1, job.Failed)
				require.EqualValues(t, 4, job.DoneFiles)
			}
			list, _, err := h.files.Troubles(t.Context())
			require.NoError(t, err)
			require.Len(t, list, 1)
			require.Equal(t, "unreadable", list[0].Kind)
			require.Contains(t, list[0].Detail, "It could not be read. ")
			require.False(t, h.held(h.files, "s001"), "its device keeps its own and sends it again")

			job := h.do(h.files.Move(t.Context(), h.place(h.files, "new"), true))
			require.Equal(t, Done, job.State, job.Note)
			require.EqualValues(t, 1, job.Failed)
			require.EqualValues(t, 3, job.DoneFiles)
			require.Equal(t, 3, inside(t, h.new))
			h.push("s001", h.bodies["s001"])
			require.Equal(t, 4, inside(t, h.new))
		})
	}
}

// scratched is a disk that cannot read the files with a part in their key.
type scratched struct {
	Backend
	part string
}

func (s scratched) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if strings.Contains(key, s.part) {
		return nil, &os.PathError{Op: "read", Path: key, Err: syscall.EIO}
	}
	return s.Backend.Open(ctx, key, offset, length)
}

// The disk for temporary files says nothing about the file that is read.
func TestTroubleWithStoringIsNotBlamedOnTheFile(t *testing.T) {
	h := newHouse(t, 1)
	var o one
	require.NoError(t, h.pool.QueryRow(t.Context(), `SELECT id, raw_uri, raw_hash, raw_size FROM sessions`).Scan(&o.id, &o.uri, &o.hash, &o.size))
	tries := 0
	err := h.files.patiently(t.Context(), o.uri, func() error {
		tries++
		return h.files.copyOut(t.Context(), o, fullUp{})
	})
	require.ErrorIs(t, err, errNo)
	require.Equal(t, 1, tries)
}

type fullUp struct{}

func (fullUp) Write([]byte) (int, error) { return 0, errNo }

// halting is a place that stops in the middle of a file, or takes nothing.
type halting struct{ Backend }

func (s halting) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	rc, err := s.Backend.Open(ctx, key, offset, length)
	if err != nil || key == markName {
		return rc, err
	}
	return limited{io.MultiReader(io.LimitReader(rc, 3), readerFunc(func([]byte) (int, error) {
		<-ctx.Done()
		return 0, ctx.Err()
	})), rc}, nil
}

func (halting) Put(ctx context.Context, _ string, _ io.ReadSeeker, _ int64) error {
	<-ctx.Done()
	return ctx.Err()
}

// obedient reads no further once it is given up.
type obedient struct{ Backend }

func (o obedient) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	rc, err := o.Backend.Open(ctx, key, offset, length)
	if err != nil {
		return nil, err
	}
	return limited{reading(ctx, rc), rc}, nil
}

func TestAPlaceThatHaltsIsGivenUp(t *testing.T) {
	h := newHouse(t, 1)
	h.files.stall = 200 * time.Millisecond
	p := h.files.places[0]
	right := p.backend
	uri := h.text(`SELECT raw_uri FROM sessions`)
	p.backend = obedient{right}
	rc, _, err := h.files.OpenURI(t.Context(), uri, 0, -1)
	require.NoError(t, err)
	time.Sleep(8 * h.files.stall) // whoever reads takes their time
	begun := make([]byte, 1)
	_, err = io.ReadFull(rc, begun)
	require.NoError(t, err)
	time.Sleep(2 * h.files.stall)
	got, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.Equal(t, h.bodies["s000"], string(begun)+string(got))
	require.NoError(t, rc.Close())

	p.backend = halting{right}
	rc, _, err = h.files.OpenURI(t.Context(), uri, 0, -1)
	require.NoError(t, err)
	got, err = io.ReadAll(rc)
	require.Len(t, got, 3)
	require.Equal(t, Unreachable, AsProblem(err).Kind, err)
	require.NoError(t, rc.Close())
	_, _, err = h.files.Put(t.Context(), "dev/codex/2026/01/x/y.jsonl", strings.NewReader("x"), 1, "")
	require.Equal(t, Unreachable, AsProblem(err).Kind, err)
	require.Equal(t, Unreachable, AsProblem(h.files.Choose(t.Context(), p)).Kind)
}

// breakingOff sends the first bytes of a file and then fails.
type breakingOff struct{}

func (breakingOff) Fileread(*sftp.Request) (io.ReaderAt, error) { return breakingOff{}, nil }

func (breakingOff) ReadAt(b []byte, offset int64) (int, error) {
	if offset > 0 {
		return 0, sftp.ErrSSHFxFailure
	}
	return copy(b, "abc"), nil
}

func (breakingOff) Filelist(*sftp.Request) (sftp.ListerAt, error) {
	return sized{}, nil
}

// sized says that a file has a megabyte.
type sized struct{ os.FileInfo }

func (sized) ListAt(to []os.FileInfo, _ int64) (int, error) {
	to[0] = sized{}
	return 1, nil
}
func (sized) Name() string       { return "k" }
func (sized) Size() int64        { return 1 << 20 }
func (sized) Mode() os.FileMode  { return 0o600 }
func (sized) ModTime() time.Time { return time.Time{} }
func (sized) IsDir() bool        { return false }
func (sized) Sys() any           { return nil }

func TestSFTPThatBreaksOffIsTheTroubleOfItsPlace(t *testing.T) {
	t.Parallel()
	setting := startSFTP(t, &sftp.Handlers{FileGet: breakingOff{}, FileList: breakingOff{}})
	setting.Address += "&compress=off"
	files, err := Fixed(setting)
	require.NoError(t, err)
	defer files.Close()
	rc, _, err := files.OpenURI(t.Context(), files.places[0].Base()+"k", 0, -1)
	require.NoError(t, err)
	_, err = io.ReadAll(rc)
	require.Equal(t, Unreachable, AsProblem(err).Kind, err)
	require.NoError(t, rc.Close())
}

// A disk that turned read-only and has no work folder yet.
func TestADiskWithoutAWorkFolderCanBeRead(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root may write everywhere")
	}
	d := newDisks(t, true)
	require.NoError(t, d.files.Choose(t.Context(), d.place))
	d.push("s000", "abc")
	parts := filepath.Join(d.dir, partDir)
	require.NoError(t, os.Remove(parts))
	require.NoError(t, os.Chmod(d.dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(d.dir, 0o700) })
	d.place.joined = false
	require.NoError(t, d.place.join(t.Context()))
	require.Equal(t, Denied, d.place.Health().Problem.Kind)
	d.requireWhole(d.files)
	require.NoError(t, os.Chmod(d.dir, 0o700))
	d.place.look(t.Context())
	require.Nil(t, d.place.Health().Problem)
	d.push("s001", "def")
	d.requireWhole(d.files)
}

// endless is a backend whose corner is never ready.
type endless struct{ Backend }

func (endless) Tidy(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestAPlaceThatNeverGetsReadyIsLeft(t *testing.T) {
	h := newHouse(t, 0)
	p := h.files.places[0]
	p.backend, p.joined = endless{p.backend}, false
	started := time.Now()
	require.NoError(t, p.join(t.Context()))
	require.Equal(t, Unreachable, p.Health().Problem.Kind)
	require.Less(t, time.Since(started), 2*joinTimeout)
}

func TestFilesOfAPlaceThatWasNeverRegistered(t *testing.T) {
	h := newHouse(t, 3)
	h.exec(`UPDATE sessions SET raw_uri = 's3://bucket/' || id WHERE id > 's000'`)
	held, err := h.files.Holdings(t.Context())
	require.NoError(t, err)
	require.Len(t, held, 2)
	require.Nil(t, held[0].Place)
	require.Equal(t, "s3://bucket", held[0].Address)
	require.EqualValues(t, 2, held[0].Files)
}

// A move that a restart interrupts after its last file has nothing left that failed.
func TestAMoveThatGoesOnForgetsWhatCameOver(t *testing.T) {
	h := newHouse(t, 2)
	to := h.place(h.files, "new")
	h.do(h.files.Move(t.Context(), to, false))
	job, err := h.files.Move(t.Context(), to, false)
	require.NoError(t, err)
	h.exec(`UPDATE storage_jobs SET failed_files = 1 WHERE id = $1`, job.ID)
	require.Zero(t, h.run(h.files, job).Failed)
}

// replacing is a place where a push replaces a file while it is read.
type replacing struct {
	Backend
	push *func()
}

func (r replacing) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if push := *r.push; push != nil && key != markName {
		*r.push = nil
		push()
		return nil, ErrNotFound
	}
	return r.Backend.Open(ctx, key, offset, length)
}

func TestACleanLooksAtTheFileThatCameMeanwhile(t *testing.T) {
	h := newHouse(t, 1)
	to := h.place(h.files, "new")
	h.do(h.files.Move(t.Context(), to, false))
	push := func() { h.push("s000", "another version") }
	to.backend = replacing{to.backend, &push}
	job := h.do(h.files.Clean(t.Context()))
	require.Zero(t, job.Failed)
	require.EqualValues(t, 1, job.DoneFiles)
	require.Equal(t, "0", h.text(`SELECT count(*)::text FROM storage_copies`))
	h.requireWhole(h.files)
}

// The files that are there already belong to the outer place.
func TestAPlaceInsideAnotherThatHasFiles(t *testing.T) {
	h := newHouse(t, 2)
	files, err := Open(t.Context(), h.pool, append(h.settings(), Setting{Name: "inner", Var: "PROSA_STORAGE_INNER", Address: "file://" + h.old + "/dev"}))
	require.NoError(t, err)
	t.Cleanup(files.Close)
	inner := h.place(files, "inner")
	require.Nil(t, inner.Health().Problem)
	require.Contains(t, inner.Base(), "/dev/~")
	h.files = files
	h.push("s002", "a file for the outer one")
	require.NoError(t, pgx.BeginFunc(t.Context(), h.pool, func(tx pgx.Tx) error {
		current, err := files.StillCurrent(t.Context(), tx, h.text(`SELECT raw_uri FROM sessions WHERE id = 's002'`))
		require.True(t, current)
		return err
	}))
	held, err := files.Holdings(t.Context())
	require.NoError(t, err)
	require.Len(t, held, 1)
	require.Same(t, files.places[0], held[0].Place)
	h.requireWhole(files)
}

// marking does something when the mark is read for the first time.
type marking struct {
	Backend
	do *func()
}

func (m marking) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if do := *m.do; do != nil && key == markName {
		*m.do = nil
		do()
	}
	return m.Backend.Open(ctx, key, offset, length)
}

// The file that was read is not the one that the session has when the old copy goes.
func TestACleanAnswersForTheFileOfTheMoment(t *testing.T) {
	h := newHouse(t, 1)
	old := h.path("s000")
	h.do(h.files.Move(t.Context(), h.place(h.files, "new"), false))
	push := func() {
		h.push("s000", "another version")
		h.spoil(h.path("s000"))
	}
	p := h.files.places[0]
	p.backend = marking{p.backend, &push}
	job := h.do(h.files.Clean(t.Context()))
	require.Equal(t, Done, job.State)
	require.EqualValues(t, 1, job.Failed)
	require.Zero(t, job.DoneFiles)
	require.FileExists(t, old)
}

func TestACleanLeavesTheCopiesThatCameAfterIt(t *testing.T) {
	h := newHouse(t, 3)
	h.do(h.files.Move(t.Context(), h.place(h.files, "new"), false))
	job, err := h.files.Clean(t.Context())
	require.NoError(t, err)
	h.exec(`INSERT INTO storage_copies(uri, session_id, raw_hash, size) VALUES ($1, 's000', '', 5)`, h.files.places[0].Base()+"dev/later")
	job = h.run(h.files, job)
	require.EqualValues(t, 3, job.DoneFiles)
	require.Equal(t, job.TotalBytes, job.DoneBytes)
	require.Equal(t, "1", h.text(`SELECT count(*)::text FROM storage_copies`))
}

// The time of a row is the one at which its transaction began.
func TestACleanLeavesACopyThatIsCommittedLater(t *testing.T) {
	h := newHouse(t, 3)
	h.do(h.files.Move(t.Context(), h.place(h.files, "new"), false))
	tx, err := h.pool.Begin(t.Context())
	require.NoError(t, err)
	_, err = tx.Exec(t.Context(), `INSERT INTO storage_copies(uri, session_id, raw_hash, size) VALUES ($1, 's000', '', 5)`, h.files.places[0].Base()+"dev/later")
	require.NoError(t, err)
	job, err := h.files.Clean(t.Context())
	require.NoError(t, err)
	require.NoError(t, tx.Commit(t.Context()))
	job = h.run(h.files, job)
	require.EqualValues(t, 3, job.TotalFiles)
	require.EqualValues(t, 3, job.DoneFiles)
	require.Equal(t, "1", h.text(`SELECT count(*)::text FROM storage_copies`))
}

// Somebody cleared the hidden folder.
func TestAWorkFolderThatIsGoneIsMadeAgain(t *testing.T) {
	t.Parallel()
	for _, far := range []bool{true, false} {
		d := newDisks(t, far)
		require.NoError(t, d.files.Choose(t.Context(), d.place))
		gone := func() { require.NoError(t, os.RemoveAll(filepath.Join(d.dir, partDir))) }
		gone()
		_, _, err := d.files.Put(t.Context(), "dev/k", strings.NewReader("x"), 1, "")
		require.Error(t, err)
		d.place.look(t.Context())
		d.push("s000", "abc")
		gone()
		for _, step := range d.place.Test(t.Context()) {
			require.Nil(t, step.Err, step.Name)
		}
		require.Equal(t, "0", d.text(`SELECT count(*)::text FROM storage_copies`), "nothing was left behind")
		d.requireWhole(d.files)
	}
}

// The place goes away right after it was found.
func TestATestThatLosesThePlaceDoesNotPass(t *testing.T) {
	h := newHouse(t, 1)
	p := h.place(h.files, "new")
	at := filepath.Join(h.new, markName)
	mark, err := os.ReadFile(at)
	require.NoError(t, err)
	right := p.backend
	lose := func() {
		require.NoError(t, os.WriteFile(at, mark, 0o600))
		require.NoError(t, p.join(t.Context()))
		var next func()
		next = func() { next = func() { require.NoError(t, os.Remove(at)) } }
		p.backend = marking{right, &next}
	}
	lose()
	steps := p.Test(t.Context())
	require.NotNil(t, steps[len(steps)-1].Err)
	lose()
	_, err = h.files.Move(t.Context(), p, false)
	require.Error(t, err)
	require.Zero(t, inside(t, h.new))
}

// A place that lets nobody delete does not hold up the job.
func TestACleanGoesOnWhenACopyCannotBeDeleted(t *testing.T) {
	h := newHouse(t, 3)
	h.do(h.files.Move(t.Context(), h.place(h.files, "new"), false))
	p := h.files.places[0]
	p.backend = keeping{p.backend}
	job := h.do(h.files.Clean(t.Context()))
	require.Equal(t, Done, job.State, job.Note)
	require.EqualValues(t, 3, job.Kept)
	require.Zero(t, job.DoneFiles)
	require.Equal(t, 3, inside(t, h.old))
	require.Equal(t, "3", h.text(`SELECT count(*)::text FROM storage_copies`), "the next one tries again")
	h.spoil(h.path("s001"))
	require.EqualValues(t, 1, h.do(h.files.Check(t.Context(), true)).Fixed, "a copy that stays can repair")
	h.requireWhole(h.files)
}

func TestAMoveLooksAgainWhenAPushCameMeanwhile(t *testing.T) {
	h := newHouse(t, 1)
	to := h.place(h.files, "new")
	h.do(h.files.Move(t.Context(), to, false))
	job, err := h.files.Move(t.Context(), to, true)
	require.NoError(t, err)
	h.exec(`UPDATE storage_copies SET copied_at = NOW()`)
	push := func() { h.push("s000", "another version") }
	p := h.files.places[0]
	p.backend = marking{p.backend, &push}
	job = h.run(h.files, job)
	require.Equal(t, Done, job.State)
	require.Zero(t, job.Kept)
	require.Zero(t, inside(t, h.old))
	h.requireWhole(h.files)
}
