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
}

const (
	lookEvery   = 30 * time.Second
	lookSick    = 5 * time.Second
	joinTimeout = 20 * time.Second
	rejoinAfter = 2 * time.Second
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

func (p *Place) readMark(ctx context.Context) (mark, error) { return p.markIn(ctx, p.backend) }

func (p *Place) markIn(ctx context.Context, b Backend) (mark, error) {
	var m mark
	rc, err := b.Open(ctx, markName, 0, -1)
	if err != nil {
		return m, err
	}
	defer func() { _ = rc.Close() }()
	body, err := io.ReadAll(io.LimitReader(rc, 64<<10))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(body, &m); err != nil || m.ID == "" {
		return m, &Problem{Kind: Stranger, Say: "The file " + markName + " at " + p.Where + " cannot be read.", Fix: useThisOne, Err: errHalf}
	}
	return m, nil
}

// errHalf is a mark that says nothing. It may be one that is being written.
var errHalf = errors.New("it has no ID")

// writeMark never replaces a mark. A service that cannot promise that needs the word of
// the owner, who then answers for it that nobody else begins there.
func (p *Place) writeMark(ctx context.Context, id string, accept bool) error {
	body, _ := json.MarshalIndent(mark{About: "prosa keeps the raw files of sessions here and knows the place by this file. Leave it.", ID: id, Made: time.Now().UTC()}, "", "  ")
	body = append(body, '\n')
	err := p.backend.Create(ctx, markName, body)
	if accept && errors.Is(err, errNoCreate) {
		return p.backend.Put(ctx, markName, bytes.NewReader(body), int64(len(body)))
	}
	return err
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
func (p *Place) join(ctx context.Context) error { return p.arrive(ctx, nil) }

// acceptance is the word of the owner that a place is the right one.
type acceptance struct {
	check *Job // of the files that sessions have there, when there are any
}

func (p *Place) arrive(ctx context.Context, accept *acceptance) error {
	started := time.Now()
	id, base, err := p.identify(ctx, accept)
	if t, ok := p.backend.(tidier); ok && err == nil {
		err = t.Tidy(ctx)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, ErrBusy) {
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

// identify says which place is at the address. Its mark decides. One that this
// database knows opens the place that it names. Any other, and one that cannot be
// read, closes it, and stays as it is. Without a mark, only a new place gets one by
// itself. Where files are expected, the owner has to accept it once.
func (p *Place) identify(ctx context.Context, accept *acceptance) (id, base string, err error) {
	ctx, cancel := context.WithTimeout(ctx, joinTimeout)
	defer cancel()
	var known bool
	var all int64
	for alone := false; ; alone = true {
		if known, all, err = p.expected(ctx); err != nil {
			return "", "", err
		}
		if err = p.backend.Prepare(ctx, false); err == nil {
			id, base, err = p.byMark(ctx)
			if wait := errors.Is(err, errHalf) && !alone; !wait && !errors.Is(err, ErrNotFound) {
				return id, base, err
			}
		} else if known || all > 0 || AsProblem(err).Kind != Gone { // a new one is made below
			return "", "", err
		}
		if alone {
			break
		}
		// Of two servers that start together, one writes the mark and the other reads it.
		unlock, err := p.lock(ctx)
		if err != nil {
			return "", "", err
		}
		defer unlock()
	}
	doubt := known || all > 0
	if doubt && accept == nil {
		there := false
		if !known {
			if there, err = p.sample(ctx); err != nil {
				return "", "", err
			}
		}
		if !there {
			return "", "", p.unmarked(known, all)
		}
	}
	if err := p.backend.Prepare(ctx, true); err != nil {
		return "", "", err
	}
	if id, base, err = p.byMark(ctx); !errors.Is(err, ErrNotFound) {
		return id, base, err // it was not there a moment ago
	}
	return p.begin(ctx, known, all, accept)
}

const useThisOne = "Put the right one back. If this one should be used, delete " + markName + " in it."

// expected says whether the address is known, and how many files sessions have there.
// For a new address these only matter when no other place owns its base.
func (p *Place) expected(ctx context.Context) (known bool, all int64, err error) {
	var id, base string
	err = p.files.pool.QueryRow(ctx, `SELECT id, base FROM storage_places WHERE address = $1 ORDER BY seen_at DESC LIMIT 1`, p.Address).Scan(&id, &base)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, 0, fmt.Errorf("read storage_places: %w", err)
	}
	if known = err == nil; !known {
		base = p.base0
	}
	err = p.files.pool.QueryRow(ctx, `SELECT count(*) FROM sessions s WHERE `+underBase+` AND ($2 OR NOT EXISTS (SELECT 1 FROM storage_places WHERE base = $1))`, base, known).Scan(&all)
	if err != nil {
		return false, 0, fmt.Errorf("count the files of the place: %w", err)
	}
	if !known && all == 0 {
		base = ""
	}
	p.mu.Lock()
	p.id, p.base = id, base // so that its files are not taken for lost
	p.mu.Unlock()
	return known, all, nil
}

// byMark returns the place that the mark names. Its error is ErrNotFound when it is
// certain that there is no mark.
func (p *Place) byMark(ctx context.Context) (id, base string, err error) {
	m, err := p.readMark(ctx)
	if problem := AsProblem(err); err != nil && problem.Kind == Denied && !p.onDisk() {
		return "", "", &Problem{Kind: Denied, Say: problem.Say, Fix: problem.Fix + " prosa needs the right to list too: without it, a place does not say that a file is missing.", Err: err}
	}
	if err != nil {
		return "", "", err
	}
	if twin := p.files.byID(m.ID); twin != nil && twin != p {
		return "", "", &Problem{
			Kind: Stranger, Say: fmt.Sprintf("%s and %s are the same place.", twin.Var, p.Var),
			Fix: "Remove one of the two. If this is a copy that should be a place of its own, delete " + markName + " in it.",
		}
	}
	err = p.files.pool.QueryRow(ctx, `UPDATE storage_places SET address = $2, name = $3, seen_at = NOW() WHERE id = $1 RETURNING base`, m.ID, p.Address, p.Name).Scan(&base)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", &Problem{Kind: Stranger, Say: p.subject() + " has the mark of another prosa.", Fix: useThisOne}
	}
	if err != nil {
		return "", "", fmt.Errorf("register the place: %w", err)
	}
	return m.ID, base, nil
}

func (p *Place) unmarked(known bool, all int64) error {
	check := "Check that the address leads to the right one."
	if p.onDisk() {
		check = "If it is on another disk, check that the disk is mounted."
	}
	if known {
		return &Problem{
			Kind: Unmarked, Say: fmt.Sprintf("%s is there, but the file %s that prosa left in it is missing.", p.subject(), markName),
			Fix: check + " prosa writes nothing there until that file is back, or until you say that this is the right place and that no other prosa uses it.",
		}
	}
	return &Problem{
		Kind: Unmarked, Say: fmt.Sprintf("%s answers, but prosa looked for some of the %s that sessions have there and found none.", p.subject(), count(all, "file")),
		Fix: check + " prosa writes nothing there until they are back, or until you say that this is the right place and that no other prosa uses it.",
	}
}

// lock waits for its turn to give a place its mark. It has a connection of its own,
// because the place may be the database and need the ones of the pool.
func (p *Place) lock(ctx context.Context) (unlock func(), err error) {
	conn, err := pgx.ConnectConfig(ctx, p.files.pool.Config().ConnConfig.Copy())
	if err != nil {
		return nil, fmt.Errorf("connect to postgres: %w", err)
	}
	unlock = func() { _ = conn.Close(context.WithoutCancel(ctx)) }
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(3, 0)`); err != nil {
		unlock()
		return nil, fmt.Errorf("lock the mark of the place: %w", err)
	}
	return unlock, nil
}

// begin registers a place and then gives it its mark, so that a mark is never one
// that the database does not know.
func (p *Place) begin(ctx context.Context, known bool, all int64, accept *acceptance) (id, base string, err error) {
	accepted := all > 0 && accept != nil
	id, base = p.ID(), p.Base()
	err = pgx.BeginFunc(ctx, p.files.pool, func(tx pgx.Tx) error {
		if !known {
			id, base = strings.ToLower(rand.Text()), p.base0
			var taken bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM storage_places WHERE base = $1)`, base).Scan(&taken); err != nil {
				return err
			}
			if taken {
				base += "~" + id[:6] + "/"
			}
			if _, err := tx.Exec(ctx, `INSERT INTO storage_places(id, base, address, name) VALUES ($1, $2, $3, $4)`, id, base, p.Address, p.Name); err != nil {
				return err
			}
		}
		if !accepted {
			return nil
		}
		// Devices keep their files until a check has read the ones that are here.
		if _, err := tx.Exec(ctx, `INSERT INTO storage_problems(session_id, kind, uri, detail)
			SELECT s.id, 'missing', s.raw_uri, 'Its place lost its mark, and no check has found the file since.' FROM sessions s WHERE raw_uri <> '' AND `+inPlace+` = $1
			ON CONFLICT (session_id) DO UPDATE SET kind = EXCLUDED.kind, uri = EXCLUDED.uri, detail = EXCLUDED.detail`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE sync_state SET last_hash = '' WHERE session_id IN (SELECT s.id FROM sessions s WHERE raw_uri <> '' AND `+inPlace+` = $1)`, id); err != nil {
			return err
		}
		accept.check, err = p.files.check(ctx, tx, true) // it waits until the mark is there
		return err
	})
	if errors.Is(err, ErrBusy) {
		return "", "", ErrBusy
	}
	if err != nil {
		return "", "", fmt.Errorf("register the place: %w", err)
	}
	wrote := p.writeMark(ctx, id, accept != nil)
	m, err := p.readMark(ctx) // the answer to the write may have been lost
	switch {
	case err == nil && m.ID == id:
		return id, base, nil
	case (err == nil || errors.Is(err, ErrNotFound)) && !known && !accepted:
		// It is still a place that prosa never used, and the next start begins anew.
		if _, e := p.files.pool.Exec(ctx, `DELETE FROM storage_places WHERE id = $1`, id); e != nil {
			p.files.log.Warn("storage: a place without its mark stays registered", "place", p.Name, "err", e)
		}
	}
	if errors.Is(wrote, errNoCreate) {
		wrote = &Problem{
			Kind: Unclaimed, Say: p.subject() + " is new, and its service cannot keep two installations of prosa from starting in it at once.",
			Fix: "Make sure that no other prosa uses it or starts in it now, and then accept it. Until then prosa writes nothing there.",
		}
	}
	if err == nil {
		wrote = &Problem{Kind: Stranger, Say: p.subject() + " has the mark of another prosa.", Fix: useThisOne}
	}
	return "", "", cmpErr(wrote, err)
}

// underBase leaves out the files of a place with a longer base under the same address.
const underBase = `starts_with(s.raw_uri, $1) AND NOT EXISTS (SELECT 1 FROM storage_places q WHERE length(q.base) > length($1) AND starts_with(s.raw_uri, q.base))`

// Accept takes a place without its mark for the right one, because the owner says so.
// Nothing in it counts before a check has read it whole, and that check begins with
// it. While another job is active, both are refused. There is no check when no
// session has a file there.
func (p *Place) Accept(ctx context.Context) (check *Job, err error) {
	if err := p.join(ctx); err == nil || !AsProblem(err).Kind.unsure() {
		return nil, cmpErr(err, errors.New(p.subject()+" is in use, so there is nothing to accept"))
	}
	var word acceptance
	if err := p.arrive(ctx, &word); err != nil {
		return nil, err
	}
	return word.check, nil
}

// unsure is a place that waits for the owner to accept it.
func (k Kind) unsure() bool { return k == Unmarked || k == Unclaimed }

// sample looks for a few of the files that sessions have at a new address, as on an
// upgrade from before there were marks. One is enough.
func (p *Place) sample(ctx context.Context) (bool, error) {
	rows, err := p.files.pool.Query(ctx, `SELECT raw_uri FROM sessions s WHERE `+underBase+` ORDER BY md5(id) LIMIT 64`, p.base0)
	if err != nil {
		return false, err
	}
	uris, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return false, err
	}
	errFound := errors.New("found")
	g, each := errgroup.WithContext(ctx)
	g.SetLimit(16)
	for _, uri := range uris {
		g.Go(func() error {
			if each.Err() != nil {
				return nil
			}
			_, err := p.backend.Size(each, strings.TrimPrefix(uri, p.base0))
			if err == nil {
				return errFound
			}
			if errors.Is(err, ErrNotFound) {
				return nil
			}
			return err
		})
	}
	err = g.Wait()
	if errors.Is(err, errFound) {
		return true, nil
	}
	return false, cmpErr(err, ctx.Err())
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

// still checks that the place with this base is the one that is there.
func (p *Place) still(ctx context.Context, base string) error {
	if err := p.confirm(ctx); err != nil {
		return err
	}
	return p.is(base)
}

func (p *Place) is(base string) error {
	if p.Base() == base {
		return nil
	}
	return p.swapped()
}

func (p *Place) swapped() error {
	return &Problem{Kind: Other, Say: "Another place of prosa came to " + p.Where + " meanwhile.", Fix: "Put the right one back, or try again to use this one."}
}

// put stores a file, packed when the place wants that.
// It fails when body is not what size and hash say. An empty hash is not compared.
func (p *Place) put(ctx context.Context, key string, body io.ReadSeeker, size int64, hash string) (uri string, stored int64, err error) {
	if err := p.ready(ctx); err != nil {
		return "", 0, err
	}
	base := p.Base()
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
	if err := p.still(ctx, base); err != nil {
		return "", 0, err
	}
	b, done, err := p.pin(ctx)
	if err != nil {
		return "", 0, err
	}
	defer done()
	if err := b.Put(ctx, key, body, size); err != nil {
		p.undo(ctx, b, key, err)
		return "", 0, err
	}
	if p.onDisk() { // it may have been swapped during the write
		if err := p.still(ctx, base); err != nil {
			p.undo(ctx, b, key, nil) // no other file has this key
			return "", 0, err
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

// undo removes a file whose write failed, also when it may have been stored.
func (p *Place) undo(ctx context.Context, b Backend, key string, err error) {
	if err != nil {
		if kind := AsProblem(err).Kind; kind != Unreachable && kind != Other {
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := b.Remove(ctx, key); err != nil {
		p.files.log.Warn("storage: a file may stay behind", "place", p.Name, "key", key, "err", err)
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

// open reads a range of the original file under key, in the place with this base.
// With doubt, it also reads from one that has lost its mark.
func (p *Place) open(ctx context.Context, base, key string, offset, length int64, doubt bool) (rc io.ReadCloser, total int64, err error) {
	unsure := p.ready(ctx)
	if unsure == nil {
		unsure = p.still(ctx, base)
	}
	if unsure != nil && (!doubt || AsProblem(unsure).Kind != Unmarked) {
		return nil, 0, unsure
	}
	if unsure != nil { // that may be some seconds old, and another place there by now
		if _, err := p.readMark(ctx); !errors.Is(err, ErrNotFound) {
			return nil, 0, cmpErr(err, unsure)
		}
	}
	if err := p.is(base); err != nil {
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
		if unsure != nil {
			return nil, 0, unsure
		}
		if err := p.still(ctx, base); err != nil {
			return nil, 0, err
		}
	}
	return rc, total, err
}

// remove deletes a file of the place with this base, and never one with the same key
// on a disk that took its path meanwhile.
func (p *Place) remove(ctx context.Context, base, key string) error {
	if err := p.ready(ctx); err != nil {
		return err
	}
	if err := p.still(ctx, base); err != nil {
		return err
	}
	b, done, err := p.pin(ctx)
	if err != nil {
		return err
	}
	defer done()
	r, ok := b.(renamer)
	if !ok {
		return b.Remove(ctx, key)
	}
	// The name is new, so on another disk there is nothing under it to delete.
	aside := key + ".removing-" + strings.ToLower(rand.Text())
	if err := r.Rename(ctx, key, aside); errors.Is(err, ErrNotFound) {
		return p.still(ctx, base)
	} else if err != nil {
		return err
	}
	if err := p.still(ctx, base); err != nil {
		if e := r.Rename(context.WithoutCancel(ctx), aside, key); e != nil && !errors.Is(e, ErrNotFound) {
			p.files.log.Error("storage: a file keeps the name it had for its removal", "place", p.Name, "key", aside, "err", e)
		}
		return err
	}
	return b.Remove(ctx, aside)
}

// pin returns the backend for work that has to stay on one disk, after it has looked
// at the mark there.
func (p *Place) pin(ctx context.Context) (b Backend, done func(), err error) {
	on, ok := p.backend.(pinner)
	if !ok {
		return p.backend, func() {}, nil
	}
	if b, err = on.Pin(ctx); err != nil {
		return nil, nil, err
	}
	if m, err := p.markIn(ctx, b); err != nil || m.ID != p.ID() {
		_ = b.Close()
		return nil, nil, p.swapped()
	}
	return b, func() { _ = b.Close() }, nil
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

// grouped writes 12345 as 12,345.
func grouped(n int64) string {
	s := itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
