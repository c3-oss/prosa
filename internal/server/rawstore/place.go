package rawstore

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"
)

// markName is the file that tells a place apart from any other. Without it a
// folder whose disk is not mounted looks like an empty place.
const markName = "prosa-place.json"

type mark struct {
	About string    `json:"about"`
	ID    string    `json:"id"`
	Made  time.Time `json:"made"`
}

// Place is one setting with its backend.
type Place struct {
	Setting
	Kind, Where, Address string
	Pack                 bool

	backend Backend
	base0   string // the base that the address asks for
	files   *Files

	mu     sync.Mutex
	id     string // empty until the place was found once
	base   string
	joined bool
	tried  time.Time
	health Health
	stuck  bool // the last write failed, so looking at it means writing

	searched time.Time // when every recorded file was last looked for
	refusal  *Problem  // what kept that search from an answer
	vacant   bool      // the owner said that they are not here
}

const (
	lookEvery   = 30 * time.Second
	lookSick    = 5 * time.Second
	joinTimeout = 20 * time.Second
	rejoinAfter = 2 * time.Second
	searchFor   = 10 * time.Minute
	searchAgain = time.Hour
	testSize    = 1 << 20
)

// ID and Base are empty for a place that has never answered.
func (p *Place) ID() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.id
}

func (p *Place) Base() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.base
}

func (p *Place) Health() Health {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.health
}

// Title names the place in a sentence: "Folder /var/lib/prosa/raw".
func (p *Place) Title() string { return p.Kind + ", " + p.Where }

// subject begins a sentence: "Bucket raw at s3.example.com".
func (p *Place) subject() string { return strings.ToUpper(p.Where[:1]) + p.Where[1:] }

func (p *Place) readMark(ctx context.Context) (mark, error) {
	var m mark
	rc, err := p.backend.Open(ctx, markName, 0, -1)
	if err != nil {
		return m, err
	}
	defer func() { _ = rc.Close() }()
	body, err := io.ReadAll(io.LimitReader(rc, 64<<10))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(body, &m); err != nil || m.ID == "" {
		return m, &Problem{Kind: Stranger, Say: "The file " + markName + " at " + p.Where + " cannot be read.", Fix: "If the raw files are there, delete it and prosa writes a new one.", Err: err}
	}
	return m, nil
}

func (p *Place) writeMark(ctx context.Context, id string) error {
	if err := p.backend.Prepare(ctx, true); err != nil {
		return err
	}
	body, _ := json.MarshalIndent(mark{About: "prosa keeps the raw files of sessions here and knows the place by this file. Leave it.", ID: id, Made: time.Now().UTC()}, "", "  ")
	return p.backend.Put(ctx, markName, bytes.NewReader(append(body, '\n')), int64(len(body)+1))
}

// ready joins the place when that has not happened yet.
func (p *Place) ready(ctx context.Context) error {
	p.mu.Lock()
	joined, recent, known := p.joined, time.Since(p.tried) < rejoinAfter, p.health.Problem
	p.mu.Unlock()
	if joined {
		return nil
	}
	if recent && known != nil {
		return known
	}
	return p.join(ctx)
}

// join finds out which place is at the address, and gives a new one its mark.
func (p *Place) join(ctx context.Context) error {
	started := time.Now()
	id, base, isNew, err := p.identify(ctx)
	if err == nil && isNew {
		base, err = p.register(ctx, id)
	}
	if t, ok := p.backend.(tidier); ok && err == nil {
		err = t.Tidy(ctx)
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	p.mu.Lock()
	p.tried = time.Now()
	if err == nil {
		p.id, p.base, p.joined = id, base, true
	}
	p.mu.Unlock()
	p.saw(err, time.Since(started))
	if err != nil {
		return AsProblem(err)
	}
	return nil
}

// identify returns isNew for a place that is not in Postgres under its address.
// It writes nothing before it is clear that the place is the right one.
func (p *Place) identify(whole context.Context) (id, base string, isNew bool, err error) {
	fail := func(err error) (string, string, bool, error) { return "", "", false, err }
	ctx, cancel := context.WithTimeout(whole, joinTimeout)
	defer cancel()
	var known bool
	err = p.files.pool.QueryRow(ctx, `SELECT id, base FROM storage_places WHERE address = $1 ORDER BY seen_at DESC LIMIT 1`, p.Address).Scan(&id, &base)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fail(fmt.Errorf("read storage_places: %w", err))
	}
	if known = err == nil; known {
		p.mu.Lock()
		p.id, p.base = id, base // so that its files are not taken for lost
		p.mu.Unlock()
	} else {
		base = p.base0
	}
	all, err := p.named(ctx, base, known)
	if err != nil {
		return fail(err)
	}
	if err := p.backend.Prepare(ctx, !known && all == 0); err != nil {
		return fail(err)
	}
	m, err := p.readMark(ctx)
	// Without the right to list a bucket, S3 says "denied" for a file that is not there.
	missing := func(err error) bool {
		return errors.Is(err, ErrNotFound) || (err != nil && AsProblem(err).Kind == Denied)
	}
	if err != nil && !missing(err) {
		return fail(err)
	}
	registered := known
	if err == nil {
		if e := p.files.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM storage_places WHERE id = $1)`, m.ID).Scan(&registered); e != nil {
			return fail(fmt.Errorf("read storage_places: %w", e))
		}
	}
	// Its files may be here all the same, but under another mark they would get
	// another base, and the sessions that name them would lose them.
	if known && err == nil && !registered {
		return fail(&Problem{
			Kind: Stranger, Say: p.subject() + " has the mark of another prosa.",
			Fix: "Put the right one back. If this one should be used from now on, delete " + markName + " in it.",
		})
	}
	if all > 0 && (err != nil || !registered) {
		there, e := p.find(whole, base, all)
		if e != nil {
			return fail(e)
		}
		if !there {
			gone := &Problem{
				Kind: Emptied, Say: fmt.Sprintf("%s answers, but none of the %s that sessions have there is in it.", p.subject(), count(all, "file")),
				Fix: "Check that the address leads to the right one, or put the files back. Nothing is written until then, or until you say that it is meant to be empty.",
			}
			if known {
				gone.Say = fmt.Sprintf("%s is there, but the %s that prosa keeps in it %s missing.", p.subject(), count(all, "file"), are(all))
				gone.Fix = emptiedFix
			}
			return fail(gone)
		}
		var stop context.CancelFunc // the search may have taken long
		ctx, stop = context.WithTimeout(whole, joinTimeout)
		defer stop()
	}
	if err != nil && known {
		if all == 0 && p.onDisk() {
			if !errors.Is(err, ErrNotFound) {
				return fail(err)
			}
			return fail(&Problem{Kind: Emptied, Say: fmt.Sprintf("%s is there, but the file %s that prosa left in it is missing.", p.subject(), markName), Fix: emptiedFix})
		}
		if !errors.Is(err, ErrNotFound) {
			if e := p.try(ctx, nil); e != nil { // it is not only the mark that cannot be read
				return fail(err)
			}
		}
		return id, base, false, p.writeMark(ctx, id)
	}
	if err != nil {
		if m, err = p.firstMark(ctx); err != nil {
			return fail(err)
		}
	}
	id = m.ID
	if twin := p.files.byID(id); twin != nil && twin != p {
		return fail(&Problem{
			Kind: Stranger, Say: fmt.Sprintf("%s and %s are the same place.", twin.Var, p.Var),
			Fix: "Remove one of the two. If this is a copy that should be a place of its own, delete " + markName + " in it.",
		})
	}
	return id, "", true, nil
}

const emptiedFix = "If it is on another disk, check that the disk is mounted. Nothing is written until the files are back, or until you say that it is meant to be empty."

// firstMark gives a new place its mark. Two servers that start together would each
// write one of their own, so they take turns.
func (p *Place) firstMark(ctx context.Context) (m mark, err error) {
	conn, err := pgx.ConnectConfig(ctx, p.files.pool.Config().ConnConfig.Copy())
	if err != nil {
		return m, fmt.Errorf("connect to postgres: %w", err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(3, 0)`); err != nil {
		return m, fmt.Errorf("lock the mark of the place: %w", err)
	}
	m, err = p.readMark(ctx)
	if err == nil {
		return m, nil
	}
	if !errors.Is(err, ErrNotFound) {
		if AsProblem(err).Kind != Denied {
			return m, err
		}
		if e := p.try(ctx, nil); e != nil { // it is not only the mark that cannot be read
			return m, err
		}
	}
	m.ID = strings.ToLower(rand.Text())
	return m, p.writeMark(ctx, m.ID)
}

// underBase leaves out the files of a place with a longer base under the same address.
const underBase = `starts_with(s.raw_uri, $1) AND NOT EXISTS (SELECT 1 FROM storage_places q WHERE length(q.base) > length($1) AND starts_with(s.raw_uri, q.base))`

// named counts the files that sessions have under base. For a new place they only
// matter when no other place owns that base and the owner has not said that they are
// not here.
func (p *Place) named(ctx context.Context, base string, known bool) (all int64, err error) {
	p.mu.Lock()
	vacant := p.vacant
	p.mu.Unlock()
	if !known && vacant {
		return 0, nil
	}
	err = p.files.pool.QueryRow(ctx, `SELECT count(*) FROM sessions s WHERE `+underBase+` AND ($2 OR NOT EXISTS (SELECT 1 FROM storage_places WHERE base = $1))`, base, known).Scan(&all)
	if err != nil {
		return 0, fmt.Errorf("count the files of the place: %w", err)
	}
	return all, nil
}

// AcceptEmpty takes a place whose files are gone for the same place, when the owner
// says that this is right: the disk was replaced, or was emptied on purpose.
func (p *Place) AcceptEmpty(ctx context.Context) error {
	p.mu.Lock()
	p.searched = time.Time{}
	p.mu.Unlock()
	if err := p.join(ctx); err == nil || AsProblem(err).Kind != Emptied {
		return cmpErr(err, errors.New(p.subject()+" has its files, so there is nothing to accept"))
	}
	if p.ID() == "" { // the sessions keep naming the place that has their files
		p.mu.Lock()
		p.vacant = true
		p.mu.Unlock()
		return p.join(ctx)
	}
	// Devices have to keep what was here before the place counts again.
	err := pgx.BeginFunc(ctx, p.files.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO storage_problems(session_id, kind, uri, detail)
			SELECT s.id, 'missing', s.raw_uri, 'Its place was emptied.' FROM sessions s WHERE raw_uri <> '' AND `+inPlace+` = $1
			ON CONFLICT (session_id) DO UPDATE SET kind = EXCLUDED.kind, uri = EXCLUDED.uri, detail = EXCLUDED.detail`, p.ID()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE sync_state SET last_hash = '' WHERE session_id IN (SELECT s.id FROM sessions s WHERE raw_uri <> '' AND `+inPlace+` = $1)`, p.ID())
		return err
	})
	if err != nil {
		return fmt.Errorf("note the files that are gone: %w", err)
	}
	if err := p.writeMark(ctx, p.ID()); err != nil {
		return AsProblem(err)
	}
	return p.join(ctx)
}

// register writes the place down and settles how the raw_uri of its files begins.
func (p *Place) register(ctx context.Context, id string) (base string, err error) {
	ctx, cancel := context.WithTimeout(ctx, joinTimeout)
	defer cancel()
	p.mu.Lock()
	vacant := p.vacant
	p.mu.Unlock()
	err = pgx.BeginFunc(ctx, p.files.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('storage_places'))`); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `UPDATE storage_places SET address = $2, name = $3, seen_at = NOW() WHERE id = $1 RETURNING base`, id, p.Address, p.Name).Scan(&base)
		if err == nil || !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		base = p.base0
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM storage_places WHERE base = $1)`, base).Scan(&taken); err != nil {
			return err
		}
		// Files from before there were places are in this one, unless they are elsewhere.
		if taken || vacant {
			base += "~" + id[:min(6, len(id))] + "/"
		}
		_, err = tx.Exec(ctx, `INSERT INTO storage_places(id, base, address, name) VALUES ($1, $2, $3, $4)`, id, base, p.Address, p.Name)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("register the place: %w", err)
	}
	return base, nil
}

// find looks for any of the files that sessions have under base: first for a few, and
// then, now and then, for every one. Its error is that some could not be asked for.
func (p *Place) find(ctx context.Context, base string, all int64) (bool, error) {
	there, err := p.ask(ctx, base, `ORDER BY md5(id) LIMIT 64`)
	if there || all <= 64 || (err != nil && AsProblem(err).Kind != Denied) {
		return there, err
	}
	p.mu.Lock()
	search := time.Since(p.searched) > searchAgain
	if search { // one search is enough for all who ask meanwhile
		p.searched = time.Now()
		p.refusal = &Problem{Kind: Other, Say: "prosa is looking for its files in " + p.Where + ".", Fix: "Wait until it has asked for all of them."}
	}
	refusal := p.refusal
	p.mu.Unlock()
	if !search {
		if refusal != nil {
			return false, refusal
		}
		return false, err
	}
	p.files.log.Info("storage: looking for the files of all sessions", "place", p.Name, "at", p.Address, "files", all)
	there, err = p.ask(ctx, base, ``)
	p.mu.Lock()
	p.refusal = AsProblem(err)
	if there || (err != nil && p.refusal.Kind != Denied) {
		p.searched, p.refusal = time.Time{}, nil
	}
	p.mu.Unlock()
	return there, err
}

// ask asks for the files of some sessions until one is there. A refusal ends nothing:
// without the right to list, S3 refuses a missing file and shows the others.
func (p *Place) ask(ctx context.Context, base, some string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, searchFor)
	defer cancel()
	rows, err := p.files.pool.Query(ctx, `SELECT raw_uri FROM sessions s WHERE `+underBase+` `+some, base)
	if err != nil {
		return false, err
	}
	uris, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return false, err
	}
	var refused atomic.Pointer[Problem]
	errFound := errors.New("found")
	g, each := errgroup.WithContext(ctx)
	g.SetLimit(16)
	for _, uri := range uris {
		if each.Err() != nil {
			break
		}
		g.Go(func() error {
			_, err := p.backend.Size(each, strings.TrimPrefix(uri, base))
			switch {
			case err == nil:
				return errFound
			case errors.Is(err, ErrNotFound):
				return nil
			case each.Err() == nil && AsProblem(err).Kind == Denied:
				refused.Store(AsProblem(err))
				return nil
			}
			return err
		})
	}
	if err := cmpErr(g.Wait(), ctx.Err()); err != nil {
		if errors.Is(err, errFound) {
			return true, nil
		}
		return false, err
	}
	if p := refused.Load(); p != nil {
		return false, p
	}
	return false, nil
}

// onDisk is a place where an unmounted disk leaves an empty folder behind.
func (p *Place) onDisk() bool {
	_, disk := p.backend.(roomer)
	return disk
}

// confirm checks that it is still the same place. Its error is the problem.
func (p *Place) confirm(ctx context.Context) error {
	if p.files.pool == nil {
		return nil
	}
	m, err := p.readMark(ctx)
	if err == nil && m.ID == p.ID() {
		return nil
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	p.mu.Lock()
	p.joined = false
	p.mu.Unlock()
	return p.join(ctx)
}

// put stores a file, packed when the place wants that.
// It fails when body is not what size and hash say. An empty hash is not compared.
func (p *Place) put(ctx context.Context, key string, body io.ReadSeeker, size int64, hash string) (uri string, stored int64, err error) {
	if err := p.ready(ctx); err != nil {
		return "", 0, err
	}
	defer func() {
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, errOther) {
			err = p.failed(err)
		}
	}()
	if p.Pack {
		var s spool
		defer s.Close()
		sum := newHashing()
		if err := pack(&s, io.TeeReader(body, sum)); err != nil {
			return "", 0, err
		}
		if sum.n != size || (hash != "" && sum.Hex() != hash) {
			return "", 0, errOther
		}
		key, body, size = key+packExt, s.Reader(), s.size
	}
	if p.onDisk() {
		if err := p.confirm(ctx); err != nil {
			return "", 0, err
		}
	}
	id, base := p.ID(), p.Base()
	if err := p.backend.Put(ctx, key, body, size); err != nil {
		p.undo(ctx, key, err)
		return "", 0, err
	}
	if p.onDisk() { // it may have been swapped during the write
		if err := p.confirm(ctx); err != nil {
			return "", 0, err
		}
		if p.ID() != id {
			return "", 0, &Problem{Kind: Other, Say: "Another disk came to " + p.Where + " while a file was written.", Fix: "Send it again."}
		}
	}
	p.mu.Lock()
	sick := p.health.Problem != nil
	p.stuck = false
	p.mu.Unlock()
	if sick {
		p.saw(nil, 0)
	}
	return base + key, size, nil
}

// errOther says that a file changed after its hash was taken.
var errOther = errors.New("the raw file changed while it was being stored")

// undo removes a file that may have been stored before its write failed.
func (p *Place) undo(ctx context.Context, key string, err error) {
	switch AsProblem(err).Kind {
	case Unreachable, Other:
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := p.backend.Remove(ctx, key); err != nil {
			p.files.log.Warn("storage: a file may stay behind", "place", p.Name, "key", key, "err", err)
		}
	}
}

// failed keeps the reason of a write that did not work.
func (p *Place) failed(err error) error {
	problem := AsProblem(err)
	p.mu.Lock()
	p.stuck = true
	p.mu.Unlock()
	p.saw(problem, 0)
	return problem
}

// open reads a range of the original file under key.
func (p *Place) open(ctx context.Context, key string, offset, length int64) (rc io.ReadCloser, total int64, err error) {
	if err := p.ready(ctx); err != nil {
		return nil, 0, err
	}
	if strings.HasSuffix(key, packExt) {
		rc, total, err = openPacked(ctx, p.backend, key, offset, length)
	} else if total, err = p.backend.Size(ctx, key); err == nil {
		if offset >= total {
			return io.NopCloser(bytes.NewReader(nil)), total, nil
		}
		if length >= 0 {
			length = min(length, total-offset)
		}
		rc, err = p.backend.Open(ctx, key, offset, length)
	}
	if errors.Is(err, ErrNotFound) {
		if err := p.confirm(ctx); err != nil {
			return nil, 0, err
		}
	}
	return rc, total, err
}

func (p *Place) remove(ctx context.Context, key string) error {
	if err := p.ready(ctx); err != nil {
		return err
	}
	return p.backend.Remove(ctx, key)
}

// look asks the place how it is.
func (p *Place) look(ctx context.Context) {
	p.mu.Lock()
	joined, stuck := p.joined, p.stuck
	p.mu.Unlock()
	if !joined {
		_ = p.join(ctx) // it has limits of its own
		return
	}
	ctx, cancel := context.WithTimeout(ctx, joinTimeout)
	defer cancel()
	started := time.Now()
	err := p.confirm(ctx)
	took := time.Since(started)
	if err == nil && stuck {
		err = p.try(ctx, nil)
	}
	if ctx.Err() == nil || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		if err == nil {
			p.mu.Lock()
			p.stuck = false
			p.mu.Unlock()
		}
		p.saw(err, took)
	}
}

// saw records how the place is and logs when that changes.
func (p *Place) saw(err error, took time.Duration) {
	free := int64(-1)
	if r, ok := p.backend.(roomer); ok && err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if n, e := r.Room(ctx); e == nil {
			free = n
		}
		cancel()
	}
	problem := AsProblem(err)
	p.mu.Lock()
	before := p.health
	p.health = Health{Problem: problem, Latency: took, Checked: time.Now(), Free: free}
	p.mu.Unlock()
	switch {
	case problem != nil && (before.Problem == nil || before.Problem.Say != problem.Say):
		p.files.log.Error("storage: "+problem.Error(), "place", p.Name, "at", p.Address, "cause", problem.Err)
	case problem == nil && before.Problem != nil:
		p.files.log.Info("storage: the place answers again", "place", p.Name, "at", p.Address)
	}
}

// Step is one thing that a test did.
type Step struct {
	Name string
	Took time.Duration
	Err  *Problem
}

// Test writes a file, reads it whole and in part, and removes it.
func (p *Place) Test(ctx context.Context) []Step {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var steps []Step
	started := time.Now()
	p.mu.Lock()
	joined := p.joined
	p.mu.Unlock()
	var err error
	if joined {
		err = p.confirm(ctx)
	} else {
		err = p.join(ctx)
	}
	steps = append(steps, Step{Name: "Find it", Took: time.Since(started), Err: AsProblem(err)})
	if err == nil {
		err = p.try(ctx, &steps)
	}
	if err == nil {
		p.mu.Lock()
		p.stuck = false
		p.mu.Unlock()
	}
	p.saw(err, steps[0].Took)
	return steps
}

func (p *Place) try(ctx context.Context, steps *[]Step) error {
	key, body := "prosa-test-"+strings.ToLower(rand.Text()[:10]), make([]byte, testSize)
	_, _ = rand.Read(body)
	read := func(offset, length int64) error {
		rc, err := p.backend.Open(ctx, key, offset, length)
		if err != nil {
			return err
		}
		defer func() { _ = rc.Close() }()
		got, err := io.ReadAll(rc)
		if err != nil {
			return err
		}
		want := body[offset:]
		if length >= 0 {
			want = want[:length]
		}
		if !bytes.Equal(got, want) {
			return &Problem{Kind: Other, Say: "The file came back different from what was written.", Fix: "Do not use this place."}
		}
		return nil
	}
	defer func() { _ = p.backend.Remove(context.WithoutCancel(ctx), key) }()
	for _, step := range []struct {
		name string
		do   func() error
	}{
		{"Write 1 MB", func() error { return p.backend.Put(ctx, key, bytes.NewReader(body), testSize) }},
		{"Read it back", func() error { return read(0, -1) }},
		{"Read a part", func() error { return read(testSize/2, 64<<10) }},
		{"Remove it", func() error { return p.backend.Remove(ctx, key) }},
	} {
		started := time.Now()
		err := step.do()
		if steps != nil {
			*steps = append(*steps, Step{Name: step.name, Took: time.Since(started), Err: AsProblem(err)})
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func count(n int64, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return grouped(n) + " " + one + "s"
}

func are(n int64) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// grouped writes 12345 as 12,345.
func grouped(n int64) string {
	s := itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
