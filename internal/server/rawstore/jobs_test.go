package rawstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// house is a database with two folders to keep files in.
type house struct {
	*testing.T
	pool     *pgxpool.Pool
	old, new string
	files    *Files
	bodies   map[string]string
}

func newHouse(t *testing.T, sessions int) *house {
	t.Helper()
	t.Parallel()
	return newHouseHere(t, sessions)
}

func newHouseHere(t *testing.T, sessions int) *house {
	t.Helper()
	pool := testPool(t)
	if pool == nil {
		t.Skip("PROSA_TEST_PG_URL is not set")
	}
	dir := t.TempDir()
	h := &house{T: t, pool: pool, old: filepath.Join(dir, "old"), new: filepath.Join(dir, "new"), bodies: map[string]string{}}
	h.exec(`INSERT INTO devices(id, hostname, machine_id, friendly_name, fingerprinted_at) VALUES ('dev', 'h', 'm', 'f', now())`)
	h.files = h.open()
	for i := range sessions {
		h.push(fmt.Sprintf("s%03d", i), strings.Repeat(fmt.Sprintf(`{"n":%d}`, i), 50*(i+1)))
	}
	return h
}

func (h *house) exec(sql string, args ...any) {
	h.Helper()
	_, err := h.pool.Exec(h.Context(), sql, args...)
	require.NoError(h, err)
}

func (h *house) text(sql string, args ...any) (out string) {
	h.Helper()
	require.NoError(h, h.pool.QueryRow(h.Context(), sql, args...).Scan(&out))
	return out
}

func (h *house) settings() []Setting {
	return []Setting{
		{Name: "main", Var: "PROSA_STORAGE", Main: true, Address: "file://" + h.old + "?compress=off"},
		{Name: "new", Var: "PROSA_STORAGE_NEW", Address: "file://" + h.new},
	}
}

func (h *house) open() *Files {
	h.Helper()
	f, err := Open(h.Context(), h.pool, h.settings())
	require.NoError(h, err)
	f.retry = 10 * time.Millisecond
	h.Cleanup(f.Close)
	return f
}

// push writes a file and its row as the handler does. The file before stays and is not noted.
func (h *house) push(id, body string) {
	h.Helper()
	uri, stored, err := h.files.Put(h.Context(), NewKey("dev", "codex", id, time.Now()), strings.NewReader(body), int64(len(body)), "", unlisted)
	require.NoError(h, err)
	sum := sha256.Sum256([]byte(body))
	hash := hex.EncodeToString(sum[:])
	h.exec(`INSERT INTO sessions(id, agent, device_id, started_at, last_activity_at, raw_uri, raw_hash, raw_size, raw_stored) VALUES ($1, 'codex', 'dev', now(), now(), $2, $3, $4, $5)
		ON CONFLICT (id) DO UPDATE SET raw_uri = $2, raw_hash = $3, raw_size = $4, raw_stored = $5`, id, uri, hash, len(body), stored)
	h.exec(`INSERT INTO sync_state(session_id, last_hash, last_synced_at) VALUES ($1, $2, now()) ON CONFLICT (session_id) DO UPDATE SET last_hash = $2`, id, hash)
	h.bodies[id] = body
}

// run works until the job is no longer running.
func (h *house) run(f *Files, job *Job) *Job {
	h.Helper()
	ctx, stop := context.WithCancel(h.Context())
	ended := make(chan struct{})
	go func() { f.Work(ctx); close(ended) }()
	defer func() { stop(); <-ended }()
	require.Eventually(h, func() bool {
		var err error
		job, err = f.Job(h.Context(), job.ID)
		require.NoError(h, err)
		return job.State != Running
	}, time.Minute, 20*time.Millisecond)
	return job
}

func (h *house) requireWhole(f *Files) {
	h.Helper()
	for id, body := range h.bodies {
		rc, total, err := f.OpenURI(h.Context(), h.text(`SELECT raw_uri FROM sessions WHERE id = $1`, id), int64(len(body)), 0, -1)
		require.NoError(h, err)
		got, err := io.ReadAll(rc)
		require.NoError(h, err)
		require.NoError(h, rc.Close())
		require.Equal(h, body, string(got))
		require.EqualValues(h, len(body), total)
	}
}

// inside counts the files of sessions in a folder.
func inside(t *testing.T, dir string) (n int) {
	t.Helper()
	require.NoError(t, filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() != markName {
			n++
		}
		return err
	}))
	return n
}

func (h *house) path(id string) string {
	h.Helper()
	uri := h.text(`SELECT raw_uri FROM sessions WHERE id = $1`, id)
	return strings.TrimPrefix(uri, "file://")
}

func (h *house) place(f *Files, name string) *Place {
	h.Helper()
	p, err := f.Named(name)
	require.NoError(h, err)
	return p
}

func TestMoveKeepsEveryByte(t *testing.T) {
	for _, removeOld := range []bool{false, true} {
		t.Run(fmt.Sprintf("remove old %v", removeOld), func(t *testing.T) {
			h := newHouse(t, 150)
			plan, err := h.files.PlanMove(t.Context(), h.place(h.files, "new"))
			require.NoError(t, err)
			require.EqualValues(t, 150, plan.Files)
			require.Nil(t, plan.Why)
			require.False(t, plan.NewFilesThere)
			require.Zero(t, inside(t, h.new), "a plan changes nothing")

			job, err := h.files.Move(t.Context(), h.place(h.files, "new"), removeOld)
			require.NoError(t, err)
			_, err = h.files.Check(t.Context(), ReadAll)
			require.ErrorIs(t, err, ErrBusy)
			job = h.run(h.files, job)
			require.Equal(t, Done, job.State, job.Note)
			require.EqualValues(t, 150, job.DoneFiles)
			require.Zero(t, job.Failed)
			h.requireWhole(h.files)
			require.Equal(t, 150, inside(t, h.new))

			left, _, err := h.files.Copies(t.Context())
			require.NoError(t, err)
			if removeOld {
				require.Zero(t, left)
				require.Zero(t, inside(t, h.old))
				return
			}
			require.EqualValues(t, 150, left)
			require.Equal(t, 150, inside(t, h.old), "the old files stay until someone asks")
			job, err = h.files.Clean(t.Context())
			require.NoError(t, err)
			require.Equal(t, Done, h.run(h.files, job).State)
			require.Zero(t, inside(t, h.old))
			h.requireWhole(h.files)
		})
	}
}

// A server that goes down in the middle leaves the job to the next one.
func TestMoveGoesOnAfterARestart(t *testing.T) {
	h := newHouse(t, 300)
	job, err := h.files.Move(t.Context(), h.place(h.files, "new"), true)
	require.NoError(t, err)
	ctx, crash := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { h.files.Work(ctx); close(ended) }()
	require.Eventually(t, func() bool { return inside(t, h.new) > 20 }, 10*time.Second, time.Millisecond)
	crash()
	<-ended
	h.requireWhole(h.files)
	job, err = h.files.Job(t.Context(), job.ID)
	require.NoError(t, err)
	require.Equal(t, Running, job.State)

	// The worst moment: the record names the new file, and the old one was not removed.
	var left one
	require.NoError(t, h.files.pool.QueryRow(t.Context(), `SELECT id, raw_uri, raw_hash, raw_size FROM sessions WHERE starts_with(raw_uri, $1) LIMIT 1`, "file://"+h.new).
		Scan(&left.id, &left.uri, &left.hash, &left.size))
	name := h.place(h.files, "main").ID() + "-behind"
	stale := h.place(h.files, "main").Base() + "left/" + name
	require.NoError(t, os.MkdirAll(filepath.Join(h.old, "left"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(h.old, "left", name), []byte("x"), 0o600))
	_, err = h.files.pool.Exec(t.Context(), `INSERT INTO storage_copies(uri, session_id, raw_hash, size) VALUES ($1, $2, $3, 1)`, stale, left.id, left.hash)
	require.NoError(t, err)

	next := h.open()
	now, err := next.Current(t.Context())
	require.NoError(t, err)
	require.Equal(t, "new", now.Name, "the choice outlives the server")
	job = h.run(next, job)
	require.Equal(t, Done, job.State)
	require.EqualValues(t, 300, job.DoneFiles)
	h.requireWhole(next)
	require.Equal(t, 300, inside(t, h.new), "nothing half done stays behind")
	h.exec(`UPDATE raw_removals SET next_at = NOW()`) // what the crash interrupted waits a minute
	next.removals().Due(t.Context())
	require.Zero(t, inside(t, h.old))
}

func TestPushesDuringAMove(t *testing.T) {
	h := newHouse(t, 200)
	job, err := h.files.Move(t.Context(), h.place(h.files, "new"), true)
	require.NoError(t, err)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go h.files.Work(ctx)
	for i := range 60 { // some moved already, some not, some new
		h.push(fmt.Sprintf("s%03d", i*4), fmt.Sprintf("replaced %d", i))
	}
	require.Eventually(t, func() bool {
		job, err = h.files.Job(t.Context(), job.ID)
		return err == nil && job.State == Done
	}, 20*time.Second, 20*time.Millisecond)
	require.EqualValues(t, 200, job.DoneFiles, "a file that a push replaced is not left out")
	h.requireWhole(h.files)
	require.Equal(t, "0", h.text(`SELECT count(*)::text FROM sessions WHERE starts_with(raw_uri, $1)`, "file://"+h.old))
}

func TestPauseAndStop(t *testing.T) {
	h := newHouse(t, 5)
	job, err := h.files.Move(t.Context(), h.place(h.files, "new"), false)
	require.NoError(t, err)
	require.NoError(t, h.files.SetState(t.Context(), job.ID, Paused))
	ctx, stop := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	h.files.Work(ctx)
	stop()
	require.Zero(t, inside(t, h.new))
	require.NoError(t, h.files.SetState(t.Context(), job.ID, Running))
	require.Equal(t, Done, h.run(h.files, job).State)
	require.Error(t, h.files.SetState(t.Context(), job.ID, Stopped), "it has ended")
}

// What is damaged stays where it is, and the device is asked for it again.
func TestDamagedFilesAreReported(t *testing.T) {
	h := newHouse(t, 6)
	damage := func(id string) {
		body, err := os.ReadFile(h.path(id))
		require.NoError(t, err)
		body[len(body)/2] ^= 1 // the same size
		require.NoError(t, os.WriteFile(h.path(id), body, 0o600))
	}
	damage("s001")
	require.NoError(t, os.Remove(h.path("s002")))

	job, err := h.files.Check(t.Context(), ReadNone)
	require.NoError(t, err)
	job = h.run(h.files, job)
	require.EqualValues(t, 1, job.Failed, "the quick check sees what is missing")
	job, err = h.files.Check(t.Context(), ReadAll)
	require.NoError(t, err)
	job = h.run(h.files, job)
	require.EqualValues(t, 6, job.DoneFiles)
	require.EqualValues(t, 2, job.Failed)
	kinds := func() string {
		return h.text(`SELECT COALESCE(string_agg(session_id || ' ' || kind, ', ' ORDER BY session_id), '') FROM storage_problems`)
	}
	require.Equal(t, "s001 damaged, s002 missing", kinds())
	require.Equal(t, "2", h.text(`SELECT count(*)::text FROM sync_state WHERE last_hash = ''`), "a device keeps its own file and sends it again")

	job, err = h.files.Check(t.Context(), ReadNone)
	require.NoError(t, err)
	h.run(h.files, job)
	require.Equal(t, "s001 damaged, s002 missing", kinds(), "a quick check does not clear what it cannot see")

	job, err = h.files.Move(t.Context(), h.place(h.files, "new"), true)
	require.NoError(t, err)
	job = h.run(h.files, job)
	require.Equal(t, Done, job.State)
	require.EqualValues(t, 4, job.DoneFiles)
	require.EqualValues(t, 2, job.Failed)
	require.Equal(t, 1, inside(t, h.old), "the damaged file is not removed")

	damage("s001") // the same bit again: it is whole now
	job, err = h.files.Check(t.Context(), ReadAll)
	require.NoError(t, err)
	h.run(h.files, job)
	require.Equal(t, "s002 missing", kinds())
	require.Equal(t, "1", h.text(`SELECT count(*)::text FROM sync_state WHERE last_hash = ''`))
}

func TestAnOldCopyRepairs(t *testing.T) {
	h := newHouse(t, 3)
	job, err := h.files.Move(t.Context(), h.place(h.files, "new"), false)
	require.NoError(t, err)
	h.run(h.files, job)
	require.NoError(t, os.WriteFile(h.path("s001"), []byte("rubbish"), 0o600))
	require.NoError(t, os.Remove(h.path("s002")))

	// Copies are not removed while they are the only good ones.
	job, err = h.files.Clean(t.Context())
	require.NoError(t, err)
	job = h.run(h.files, job)
	require.EqualValues(t, 2, job.Failed)
	require.Equal(t, 2, inside(t, h.old))

	job, err = h.files.Check(t.Context(), ReadAll)
	require.NoError(t, err)
	job = h.run(h.files, job)
	require.EqualValues(t, 2, job.Fixed)
	require.Zero(t, job.Failed)
	h.requireWhole(h.files)
	require.Equal(t, "3", h.text(`SELECT count(*)::text FROM sessions WHERE raw_uri LIKE '%/new/%'`), "they are back in the new place")
	require.Equal(t, 3, inside(t, h.new))
}

// The folder of a disk that is not mounted is there, and it is empty.
func TestADiskThatIsNotMounted(t *testing.T) {
	h := newHouse(t, 3)
	require.NoError(t, os.Rename(h.old, h.old+"-disk"))
	require.NoError(t, os.Mkdir(h.old, 0o700))

	put := func(f *Files) error {
		_, _, err := f.Put(t.Context(), "k", strings.NewReader("x"), 1, "", unlisted)
		return err
	}
	require.Equal(t, Unmarked, AsProblem(put(h.files)).Kind)
	_, _, err := h.files.OpenURI(t.Context(), h.text(`SELECT raw_uri FROM sessions LIMIT 1`), 1, 0, -1)
	require.Equal(t, Unmarked, AsProblem(err).Kind, "the file is not lost")
	require.False(t, h.held(h.files, "s000"), "a device keeps its file meanwhile")

	job, err := h.files.Check(t.Context(), ReadAll)
	require.NoError(t, err)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	next := h.open() // it worked before, so the server starts
	go next.Work(ctx)
	require.Eventually(t, func() bool {
		job, err = next.Job(t.Context(), job.ID)
		return err == nil && strings.Contains(job.Note, "mounted")
	}, 10*time.Second, 20*time.Millisecond)
	require.Equal(t, "0", h.text(`SELECT count(*)::text FROM storage_problems`))
	require.Zero(t, inside(t, h.old))

	require.NoError(t, os.RemoveAll(h.old))
	require.NoError(t, os.Rename(h.old+"-disk", h.old))
	require.Eventually(t, func() bool {
		job, err = next.Job(t.Context(), job.ID)
		return err == nil && job.State == Done
	}, 25*time.Second, 50*time.Millisecond, "it goes on by itself")
	require.Zero(t, job.Failed)
	require.True(t, h.held(next, "s000"))
	require.Eventually(t, func() bool { return put(next) == nil }, 5*time.Second, 100*time.Millisecond)
	h.requireWhole(next)
}

// A check that goes on looks at some files again, and counts them once.
func TestACheckThatGoesOnCountsOnce(t *testing.T) {
	h := newHouse(t, 1)
	h.spoil(h.path("s000"))
	require.NoError(t, h.files.Choose(t.Context(), h.place(h.files, "new")))
	h.push("s001", "in the other place")
	require.NoError(t, os.Rename(h.new, h.new+"-away"))
	job, err := h.files.Check(t.Context(), ReadAll)
	require.NoError(t, err)
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
	h.files.Work(ctx)
	stop()
	require.Equal(t, "1", h.text(`SELECT count(*)::text FROM storage_problems`), "it was found and noted")
	require.NoError(t, h.files.SetState(t.Context(), job.ID, Paused))
	require.NoError(t, os.Rename(h.new+"-away", h.new))
	require.NoError(t, h.files.SetState(t.Context(), job.ID, Running))
	job = h.run(h.files, job)
	require.Equal(t, Done, job.State)
	require.EqualValues(t, 1, job.Failed)
	require.EqualValues(t, 2, job.DoneFiles)
}

// The cursor and the number of failed files are always of the same moment.
func TestProgressIsSavedAsOne(t *testing.T) {
	h := newHouse(t, 0)
	job, err := h.files.Check(t.Context(), ReadAll)
	require.NoError(t, err)
	h.exec(`UPDATE storage_jobs SET runner = 'me'`)
	r := &run{f: h.files, me: "me", job: job}
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		for n := 1; ctx.Err() == nil; n++ {
			r.failed.Add(1)
			r.reached(strconv.Itoa(n))
		}
	}()
	for range 200 {
		require.NoError(t, r.store(t.Context(), Running))
		require.Equal(t, "true", h.text(`SELECT (cursor = failed_files::text OR cursor = '')::text FROM storage_jobs`))
	}
	stop()
	<-ended
}

// The database goes away for a moment right when the check wants to say what it found.
func TestAJobEndsWithItsLastNumbers(t *testing.T) {
	h := newHouse(t, 1)
	h.spoil(h.path("s000"))
	h.exec(`CREATE SEQUENCE hiccup`)
	h.exec(`CREATE FUNCTION hiccup() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF NEW.failed_files > 0 AND nextval('hiccup') = 1 THEN RAISE EXCEPTION 'hiccup'; END IF; RETURN NEW; END $$`)
	h.exec(`CREATE TRIGGER hiccup BEFORE UPDATE ON storage_jobs FOR EACH ROW EXECUTE FUNCTION hiccup()`)
	job := h.do(h.files.Check(t.Context(), ReadAll))
	require.Equal(t, Done, job.State)
	require.EqualValues(t, 1, job.Failed)
	require.NotNil(t, job.Finished)
}

// panicking is a backend that panics from the call of Open with this number on.
type panicking struct {
	Backend
	at     int64
	opened *atomic.Int64
}

func (p panicking) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if key != markName && p.opened.Add(1) >= p.at {
		panic("a size below zero")
	}
	return p.Backend.Open(ctx, key, offset, length)
}

func TestAPanicEndsTheJobAndNotTheServer(t *testing.T) {
	for name, at := range map[string]int64{"with a file": 1, "after the files": 3} {
		t.Run(name, func(t *testing.T) {
			h := newHouse(t, 1)
			next := h.place(h.files, "new")
			job, err := h.files.Move(t.Context(), next, true)
			require.NoError(t, err)
			// An old copy from before an interruption, so that the move looks at the file again in its end.
			h.exec(`INSERT INTO storage_copies(uri, session_id, raw_hash, size) SELECT raw_uri || '.before', id, raw_hash, raw_size FROM sessions`)
			right := next.backend
			next.backend = panicking{struct{ Backend }{right}, at, new(atomic.Int64)}
			job = h.run(h.files, job)
			require.Equal(t, Paused, job.State)
			require.Contains(t, job.Note, "prosa itself failed: a size below zero.")
			h.requireWhole(h.open())

			next.backend = right
			require.NoError(t, h.files.SetState(t.Context(), job.ID, Running))
			require.Equal(t, Done, h.run(h.files, job).State)
		})
	}
}

func TestAMoveSaysWhatItCouldNotRemove(t *testing.T) {
	h := newHouse(t, 3)
	dir := filepath.Dir(h.path("s001"))
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	job := h.do(h.files.Move(t.Context(), h.place(h.files, "new"), true))
	require.Equal(t, Done, job.State)
	require.EqualValues(t, 1, job.Kept)
	require.Zero(t, job.Failed)
	require.EqualValues(t, 3, job.DoneFiles)
	require.Equal(t, 1, inside(t, h.old))
	h.requireWhole(h.files)
}

// Unmounting can also take the folder itself away.
func TestAFolderThatIsGoneSaysNothingAboutItsFiles(t *testing.T) {
	h := newHouse(t, 3)
	away := h.old + "-disk"
	require.NoError(t, os.Rename(h.old, away))
	_, err := h.files.Confirm(t.Context(), "s000", h.text(`SELECT raw_hash FROM sessions WHERE id = 's000'`))
	require.Equal(t, Gone, AsProblem(err).Kind)
	require.NotErrorIs(t, err, ErrNotFound)
	for _, reads := range []Reads{ReadAll, ReadNone} {
		job, err := h.files.Check(t.Context(), reads)
		require.NoError(t, err)
		ctx, stop := context.WithTimeout(t.Context(), 1500*time.Millisecond)
		h.files.Work(ctx)
		stop()
		job, err = h.files.Job(t.Context(), job.ID)
		require.NoError(t, err)
		require.Equal(t, Running, job.State)
		require.Contains(t, job.Note, "is not there")
		require.Equal(t, "0", h.text(`SELECT count(*)::text FROM storage_problems`))
		require.NoError(t, h.files.SetState(t.Context(), job.ID, Stopped))
	}
	require.NoError(t, os.Rename(away, h.old))
	job := h.do(h.files.Check(t.Context(), ReadAll))
	require.Zero(t, job.Failed)
}

// The same files under another address are the same place.
func TestAPlaceThatGetsAnotherAddress(t *testing.T) {
	h := newHouse(t, 3)
	to := h.old + "-renamed"
	require.NoError(t, os.Rename(h.old, to))
	h.old = to
	next := h.open()
	require.Equal(t, h.files.places[0].ID(), next.places[0].ID())
	h.requireWhole(next)
}

func TestOnePlaceTwice(t *testing.T) {
	h := newHouse(t, 1)
	require.NoError(t, os.Symlink(h.old, h.old+"-link"))
	h.new = h.old + "-link"
	f := h.open()
	require.Contains(t, f.places[1].Health().Problem.Say, "the same place")
}

// Another place had the address before, as when two buckets have one name.
func TestTwoPlacesWithOneName(t *testing.T) {
	h := newHouse(t, 0)
	third := filepath.Join(filepath.Dir(h.old), "third")
	h.exec(`INSERT INTO storage_places(id, base, address, name) VALUES ('other', $1, 'elsewhere', 'other')`, "file://"+third+"/")
	h.new = third
	f := h.open()
	p := h.place(f, "new")
	require.Contains(t, p.Base(), "~")
	uri, _, err := p.put(t.Context(), "", "a/b.jsonl", strings.NewReader("mine"), 4, "", unlisted)
	require.NoError(t, err)
	rc, _, err := f.OpenURI(t.Context(), uri, 4, 0, -1)
	require.NoError(t, err)
	body, _ := io.ReadAll(rc)
	require.Equal(t, "mine", string(body))
	_, _, err = f.OpenURI(t.Context(), "file://"+third+"/a/b.jsonl", 4, 0, -1)
	require.Equal(t, Unset, AsProblem(err).Kind)
}

func TestWhereNewFilesGo(t *testing.T) {
	h := newHouse(t, 0)
	current := func(f *Files) string {
		p, err := f.Current(t.Context())
		require.NoError(t, err)
		return p.Name
	}
	require.Equal(t, "main", current(h.files))
	require.NoError(t, h.files.Choose(t.Context(), h.place(h.files, "new")))
	require.Equal(t, "new", current(h.files))
	require.Equal(t, "new", current(h.open()))
	// Servers may differ in their main place while the settings change.
	h.old += "-third"
	require.Equal(t, "new", current(h.open()))
}

func TestAMainPlaceThatNeverWorked(t *testing.T) {
	h := newHouse(t, 0)
	h.old = filepath.Join(h.old, "not", "there")
	_, err := Open(t.Context(), h.pool, h.settings())
	require.ErrorContains(t, err, "PROSA_STORAGE: The folder")
}

func TestSettings(t *testing.T) {
	read := func(env ...string) ([]Setting, error) {
		s, err := SettingsFromEnv(env)
		if err == nil {
			for _, one := range s {
				if _, err = one.parse(nil); err != nil {
					break
				}
			}
		}
		return s, err
	}
	older := []string{"PROSA_S3_ENDPOINT=minio:9000", "PROSA_S3_ACCESS_KEY=k", "PROSA_S3_SECRET_KEY=s"}
	s, err := read(older...)
	require.NoError(t, err)
	require.Equal(t, "s3://prosa-raw?compress=off&endpoint=http%3A%2F%2Fminio%3A9000&region=us-east-1", s[0].Address)
	require.True(t, s[0].Main)
	s, err = read(append(older, "PROSA_STORAGE=/srv/raw")...)
	require.NoError(t, err)
	require.Equal(t, []string{"main", "s3"}, []string{s[0].Name, s[1].Name})

	// Two folders of one bucket are told apart.
	for _, address := range []string{"s3://archive/team-a?endpoint=https://s3.example.com", "gs://archive/team-a", "azblob://account/archive/team-a"} {
		a, err := Setting{Address: address, Key: "k", Secret: "s"}.parse(nil)
		require.NoError(t, err)
		require.Contains(t, a.Where, "archive/team-a")
	}

	key := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(key, []byte("from a file\n"), 0o600))
	s, err = read("PROSA_STORAGE=file:///a", "PROSA_STORAGE_BOX=azblob://account/raw", "PROSA_STORAGE_BOX_SECRET_FILE="+key)
	require.NoError(t, err)
	require.Equal(t, "from a file", s[1].Secret)

	for _, c := range []struct{ say, env string }{
		{"PROSA_STORAGE is not set", ""},
		{"three slashes", "PROSA_STORAGE=file://raw"},
		{"not an address", "PROSA_STORAGE=raw"},
		{"cannot keep files in \"ftp\"", "PROSA_STORAGE=ftp://host/raw"},
		{"take the password out", "PROSA_STORAGE=s3://key:hunter2@bucket"},
		{"PROSA_STORAGE_SECRET", "PROSA_STORAGE=azblob://account/raw"},
		{"write # as %23", "PROSA_STORAGE=file:///mnt/disk#1/raw"},
		{"has no option \"reigon\"", "PROSA_STORAGE=s3://b?reigon=x"},
		{"needs both", "PROSA_STORAGE=s3://bucket PROSA_STORAGE_KEY=k"},
		{"has no container", "PROSA_STORAGE=azblob://account PROSA_STORAGE_SECRET=x"},
		{"PROSA_STORAGE_NAS is not", "PROSA_STORAGE=file:///a PROSA_STORAGE_NAS_SECRET=x"},
		{"a folder of their own", "PROSA_STORAGE=file:///"},
		{"two places are called \"main\"", "PROSA_STORAGE=file:///a PROSA_STORAGE_ARCHIVE=file:///b PROSA_STORAGE_MAIN=file:///c"},
		{"two places are called \"s3\"", strings.Join(older, " ") + " PROSA_STORAGE_ARCHIVE=file:///b PROSA_STORAGE_S3=file:///c"},
	} {
		_, err := read(strings.Fields(c.env)...)
		require.ErrorContains(t, err, c.say, c.env)
		require.NotContains(t, err.Error(), "hunter2")
	}
}

func TestPackedFileThatIsDamaged(t *testing.T) {
	f := newFolder(filepath.Join(t.TempDir(), "raw"))
	require.NoError(t, f.Prepare(t.Context(), true))
	var s spool
	require.NoError(t, pack(&s, bytes.NewReader(noise(600<<10)), 600<<10))
	whole, err := io.ReadAll(s.Reader())
	require.NoError(t, err)
	for name, body := range map[string][]byte{
		"cut": whole[:len(whole)-5], "empty": nil, "no table": whole[:1000], "changed": append(append([]byte{}, whole[:3000]...), append([]byte{whole[3000] ^ 1}, whole[3001:]...)...),
		"another checksum": append(append([]byte{}, whole[:len(whole)-26]...), append([]byte{whole[len(whole)-26] ^ 1}, whole[len(whole)-25:]...)...),
	} {
		require.NoError(t, f.Put(t.Context(), "x.zst", bytes.NewReader(body), int64(len(body))))
		rc, _, err := openPacked(t.Context(), f, "x.zst", 600<<10, 0, -1)
		if err == nil {
			_, err = io.Copy(io.Discard, rc)
		}
		require.ErrorIs(t, err, ErrDamaged, name)
	}
}

// unlisted stores a file that no session is to get.
func unlisted(context.Context, string) error { return nil }

// A table is not read before its length was compared with that of the original.
func TestPackedFileWithTooManyFrames(t *testing.T) {
	f := newFolder(filepath.Join(t.TempDir(), "raw"))
	require.NoError(t, f.Prepare(t.Context(), true))
	body := make([]byte, 8<<20)
	foot := body[len(body)-footSize:]
	binary.LittleEndian.PutUint32(foot, uint32(len(body)-footSize-8)/8)
	binary.LittleEndian.PutUint32(foot[5:], footMagic)
	require.NoError(t, f.Put(t.Context(), "x.zst", bytes.NewReader(body), int64(len(body))))
	read := 0
	b := through{f, func(r io.Reader) io.Reader {
		return readerFunc(func(p []byte) (int, error) {
			n, err := r.Read(p)
			read += n
			return n, err
		})
	}}
	_, _, err := openPacked(t.Context(), b, "x.zst", 100<<20, 0, -1)
	require.ErrorIs(t, err, ErrDamaged)
	require.LessOrEqual(t, read, tailGuess)
}

func TestPackingAFileThatChanged(t *testing.T) {
	for _, size := range []int64{0, 99, 101} {
		require.ErrorIs(t, pack(io.Discard, bytes.NewReader(noise(100)), size), errOther)
	}
}

// Agents write a picture into a session twice, megabytes apart.
func TestPackedFileKeepsAPictureOnce(t *testing.T) {
	picture := []byte(base64.StdEncoding.EncodeToString(noise(3 << 20)))
	var s spool
	defer s.Close()
	require.NoError(t, pack(&s, io.MultiReader(bytes.NewReader(picture), strings.NewReader("\n"), bytes.NewReader(picture)), int64(2*len(picture)+1)))
	require.Less(t, s.size, int64(len(picture)))
}

// through is a backend whose files come through a reader.
type through struct {
	Backend
	reader func(io.Reader) io.Reader
}

func (b through) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	rc, err := b.Backend.Open(ctx, key, offset, length)
	if err != nil {
		return nil, err
	}
	return limited{b.reader(rc), rc}, nil
}

func TestPackedFileIsReadAsFarAsNeeded(t *testing.T) {
	f := newFolder(filepath.Join(t.TempDir(), "raw"))
	require.NoError(t, f.Prepare(t.Context(), true))
	body := noise(packFrame)
	var s spool
	defer s.Close()
	require.NoError(t, pack(&s, bytes.NewReader(body), int64(len(body))))
	require.NoError(t, f.Put(t.Context(), "x.zst", s.Reader(), s.size))
	var read int64
	b := through{f, func(r io.Reader) io.Reader {
		return readerFunc(func(p []byte) (int, error) {
			n, err := r.Read(p)
			read += int64(n)
			return n, err
		})
	}}
	for range 50 { // each leaves a decoder in the middle of a frame
		rc, _, err := openPacked(t.Context(), b, "x.zst", packFrame, 0, 64<<10)
		require.NoError(t, err)
		got, err := io.ReadAll(rc)
		require.NoError(t, err)
		require.True(t, bytes.Equal(body[:64<<10], got))
		require.NoError(t, rc.Close())
	}
	require.Less(t, read/50, int64(1<<20))

	b.reader = func(r io.Reader) io.Reader { return io.LimitReader(r, 5<<20) } // enough for the table
	rc, _, err := openPacked(t.Context(), b, "x.zst", packFrame, 0, -1)
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, rc)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.NotErrorIs(t, err, ErrDamaged, "a connection that ends says nothing about the file")
	require.NoError(t, rc.Close())
}
