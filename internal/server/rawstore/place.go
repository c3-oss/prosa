package rawstore

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path"
	"slices"
	"strings"
	"sync"
	"syscall"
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

	trying sync.Mutex // one test at a time, because they use the same name
	trial  string
}

const (
	lookEvery   = 30 * time.Second
	lookSick    = 5 * time.Second
	joinTimeout = 20 * time.Second
	rejoinAfter = 2 * time.Second
	testSize    = 1 << 20
	testExt     = ".test"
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

// who is the id and the base that belong together.
func (p *Place) who() (id, base string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.id, p.base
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

// readMark returns errHalf for a mark that has no ID.
func readMark(r io.Reader) (m mark, err error) {
	body, err := io.ReadAll(io.LimitReader(r, 64<<10))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(body, &m); err != nil || m.ID == "" {
		return m, errHalf
	}
	return m, nil
}

func (p *Place) markIn(ctx context.Context, b Backend) (mark, error) {
	var m mark
	ctx, cancel := context.WithTimeout(ctx, p.files.stall)
	defer cancel()
	rc, err := b.Open(ctx, markName, 0, -1)
	if err != nil {
		return m, err
	}
	defer func() { _ = rc.Close() }()
	m, err = readMark(rc)
	if errors.Is(err, errHalf) {
		return m, &Problem{Kind: Stranger, Say: "The file " + markName + " at " + p.Where + " cannot be read.", Fix: useThisOne, Err: errHalf}
	}
	return m, err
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
	ctx, cancel := context.WithTimeout(ctx, joinTimeout)
	defer cancel()
	started := time.Now()
	id, base, err := p.identify(ctx, accept)
	found := err == nil
	if found {
		err = p.tidy(ctx, id)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, ErrBusy) {
		return err
	}
	p.mu.Lock()
	p.tried = time.Now()
	if found { // without a corner to write in it can still be read
		p.id, p.base, p.joined, p.stuck = id, base, true, err != nil
	}
	p.mu.Unlock()
	p.saw(err, time.Since(started))
	if !found {
		return AsProblem(err)
	}
	return nil
}

// tidy gets the place with this id ready to write.
func (p *Place) tidy(ctx context.Context, id string) error {
	b := p.backend
	if h, ok := b.(holder); ok {
		held, err := h.Hold()
		if err != nil {
			return err
		}
		defer func() { _ = held.Close() }()
		if m, err := p.markIn(ctx, held); errors.Is(err, ErrNotFound) || (err == nil && m.ID != id) {
			return p.swapped()
		} else if err != nil {
			return err
		}
		b = held
	}
	if t, ok := b.(tidier); ok {
		return t.Tidy(ctx)
	}
	return nil
}

// identify says which place is at the address. Its mark decides. One that this
// database knows opens the place that it names. Any other, and one that cannot be
// read, closes it, and stays as it is. Without a mark, only a new place gets one by
// itself. Where files are expected, the owner has to accept it once.
func (p *Place) identify(ctx context.Context, accept *acceptance) (id, base string, err error) {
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
// For a new address these are the ones that no registered place has: a file in the folder
// of a place belongs to that one, also when a place inside it is set up later.
func (p *Place) expected(ctx context.Context) (known bool, all int64, err error) {
	var id, base string
	err = p.files.pool.QueryRow(ctx, `SELECT id, base FROM storage_places WHERE address = $1 ORDER BY seen_at DESC LIMIT 1`, p.Address).Scan(&id, &base)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, 0, fmt.Errorf("read storage_places: %w", err)
	}
	mine := inPlace + ` = $1`
	who := id
	if known = err == nil; !known {
		base, mine, who = p.base0, unowned, p.base0
	}
	err = p.files.pool.QueryRow(ctx, `SELECT count(*) FROM sessions s WHERE `+mine, who).Scan(&all)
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
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(8, 0)`); err != nil {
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
			shared := slices.ContainsFunc(p.files.places, func(q *Place) bool { return q.base0 != base && strings.HasPrefix(base, q.base0) })
			if !shared { // no file of a place may look like one of another that is inside it
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM storage_places WHERE starts_with($1, base) OR (starts_with(base, $1) AND base NOT LIKE '%/~______/'))`, base).Scan(&shared); err != nil {
					return err
				}
			}
			if shared && all == 0 {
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
		if err := p.files.endCheck(ctx, tx, `TRUE`); err != nil {
			return err // it may wait for this place, or be past some of its files
		}
		accept.check, err = p.files.check(ctx, tx, ReadAll, ByAccept) // it waits until the mark is there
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
		say := p.subject() + " is new, and its service"
		if all > 0 {
			say = p.subject() + " has files of sessions but no mark of prosa yet, and its service"
		}
		wrote = &Problem{
			Kind: Unclaimed, Say: say + " cannot keep two installations of prosa from starting in it at once.",
			Fix: "Make sure that no other prosa uses it or starts in it now, and then accept it. Until then prosa writes nothing there.",
		}
	}
	if err == nil {
		wrote = &Problem{Kind: Stranger, Say: p.subject() + " has the mark of another prosa.", Fix: useThisOne}
	}
	return "", "", cmpErr(wrote, err)
}

// unowned are the files under a base that are in no registered place.
const unowned = `starts_with(s.raw_uri, $1) AND NOT EXISTS (SELECT 1 FROM storage_places q WHERE starts_with(s.raw_uri, q.base))`

// Accept takes a place without its mark for the right one, because the owner says so.
// Nothing in it counts before a check has read it whole, and that check begins with
// it. It takes the place of another check. While a move or a clean is active, both are
// refused. There is no check when no session has a file there.
func (p *Place) Accept(ctx context.Context) (check *Job, err error) {
	if err := p.join(ctx); err == nil || !AsProblem(err).Kind.unsure() {
		return nil, cmpErr(err, &Problem{Kind: InUse, Say: p.subject() + " is in use, so there is nothing to accept."})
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
	rows, err := p.files.pool.Query(ctx, `SELECT raw_uri FROM sessions s WHERE `+unowned+` ORDER BY md5(id) LIMIT 64`, p.base0)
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

// far is a cloud. A place that this server does not know is not.
func (p *Place) far() bool {
	if p == nil {
		return false
	}
	_, cloud := p.backend.(lister)
	return cloud
}

// list tells the size of every file whose key begins with prefix, in the place with this
// base. It says nothing for certain about a file that it leaves out.
func (p *Place) list(ctx context.Context, base, prefix string, tell func(key string, size int64)) error {
	cloud, ok := p.backend.(lister)
	if !ok {
		return nil
	}
	if err := p.ready(ctx); err != nil {
		return err
	}
	if err := p.still(ctx, base); err != nil {
		return err
	}
	listing, w := p.watch(ctx)
	defer w.end()
	if err := w.why(cloud.List(listing, prefix, func(key string, size int64) {
		w.timer.Reset(startStalls * p.files.stall)
		tell(key, size)
	})); err != nil {
		return err
	}
	return p.still(ctx, base)
}

// onDisk is a folder. An unmounted disk leaves an empty one behind, and there is no
// connection to lose.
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

// grip is a place to work on. A sure one changes only the disk that has the mark, whatever
// comes to its address meanwhile.
type grip struct {
	Backend
	sure bool
}

// Size and Open do not take the word of the place, which may leave out a size or send more
// than it was asked for.
func (g grip) Size(ctx context.Context, key string) (int64, error) {
	size, err := g.Backend.Size(ctx, key)
	if err == nil && size < 0 {
		return 0, fmt.Errorf("there is no size for %s", key)
	}
	return size, err
}

func (g grip) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	rc, err := g.Backend.Open(ctx, key, offset, length)
	if err != nil {
		return nil, err
	}
	return limit(rc, length), nil
}

func (g grip) release() {
	if g.sure {
		_ = g.Close()
	}
}

// take gets hold of the place with this base, after a look at its mark.
func (p *Place) take(ctx context.Context, base string) (grip, error) {
	h, ok := p.backend.(holder)
	if ok = ok && p.files.pool != nil; !ok {
		return grip{Backend: p.backend}, p.still(ctx, base)
	}
	for range 2 {
		if id, now := p.who(); now == base {
			if held, err := h.Hold(); err == nil {
				if m, err := p.markIn(ctx, held); err == nil && m.ID == id {
					return grip{held, true}, nil
				}
				_ = held.Close()
			}
		}
		if err := p.still(ctx, base); err != nil {
			return grip{}, err
		}
	}
	return grip{}, p.swapped()
}

// hold does something with a grip on the place.
func (p *Place) hold(ctx context.Context, base string, do func(grip) error) error {
	g, err := p.take(ctx, base)
	if err != nil {
		return err
	}
	defer g.release()
	return do(g)
}

func (p *Place) swapped() error {
	return &Problem{Kind: Other, Say: "Another place of prosa came to " + p.Where + " meanwhile.", Fix: "Put the right one back, or try again to use this one."}
}

// expecting is told of a file before it is stored, see Removals.Expect.
type expecting func(ctx context.Context, uri string) error

// put stores a file, packed when the place wants that.
// It fails when body is not what size and hash say. An empty hash is not compared.
// With want, it also fails when the place has another base.
func (p *Place) put(ctx context.Context, want, key string, body io.ReadSeeker, size int64, hash string, expect expecting) (uri string, stored int64, err error) {
	if err := p.ready(ctx); err != nil {
		return "", 0, err
	}
	id, base := p.who()
	if want != "" && base != want {
		return "", 0, &Problem{Kind: Stranger, Say: p.subject() + " is another place of prosa now, not the one that the files go to.", Fix: "Put the right disk back, or stop the move."}
	}
	key = path.Join(path.Dir(key), id+"-"+path.Base(key))
	listed := true
	defer func() {
		if err != nil && listed && !errors.Is(err, context.Canceled) && !errors.Is(err, errOther) {
			err = p.failed(err)
		}
	}()
	if p.Pack {
		var s spool
		defer s.Close()
		sum := newHashing()
		if err := pack(&s, io.TeeReader(body, sum), size); err != nil {
			return "", 0, err
		}
		if sum.n != size || (hash != "" && sum.Hex() != hash) {
			return "", 0, errOther
		}
		key, body, size = key+packExt, s.Reader(), s.size
	}
	if err := expect(ctx, base+key); err != nil {
		listed = false
		return "", 0, fmt.Errorf("list the new file: %w", err)
	}
	// A write is not tried again under the same key: a removal of the first one may be on its way.
	if err := p.hold(ctx, base, func(g grip) error {
		sending, w := p.watch(ctx)
		defer w.end()
		err := w.why(g.Put(sending, key, w.body(body), size))
		if err != nil && unclear(err) {
			_ = p.undo(ctx, g, base, key) // it is on the list for a day, since the write may still be on its way
		}
		return err
	}); err != nil {
		return "", 0, err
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

// unclear is a write that may have worked all the same.
func unclear(err error) bool {
	kind := AsProblem(err).Kind
	return kind == Unreachable || kind == Other
}

// undo removes a file that may have been stored although its write failed.
func (p *Place) undo(ctx context.Context, g grip, base, key string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := g.Remove(ctx, key)
	if err == nil && !g.sure {
		err = p.still(ctx, base)
	}
	return err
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

// open reads a range of the original file under key, in the place with this base. The
// database says that it has raw bytes.
// With doubt, it also reads from one that has no mark.
func (p *Place) open(ctx context.Context, base, key string, raw, offset, length int64, doubt bool) (rc io.ReadCloser, total int64, err error) {
	var g grip
	unsure := p.ready(ctx)
	if unsure == nil {
		g, unsure = p.take(ctx, base)
	}
	if unsure != nil && (!doubt || !AsProblem(unsure).Kind.unsure()) {
		return nil, 0, unsure
	}
	if unsure != nil { // that may be some seconds old, and another place there by now
		if err := p.is(base); err != nil {
			return nil, 0, err
		}
		g = grip{Backend: p.backend}
		if h, ok := p.backend.(holder); ok {
			held, err := h.Hold()
			if err != nil {
				return nil, 0, err
			}
			g = grip{held, true}
		}
	}
	defer g.release() // a file that is open stays so
	if unsure != nil {
		if _, err := p.markIn(ctx, g); !errors.Is(err, ErrNotFound) {
			return nil, 0, cmpErr(err, unsure)
		}
	}
	// The connection of a file that is read goes on after this returns.
	asked := ctx
	ctx, w := p.watch(ctx)
	defer func() {
		if err != nil || rc == nil {
			w.end()
		}
	}()
	g.Backend = timed{g.Backend, w}
	if strings.HasSuffix(key, packExt) {
		rc, total, err = openPacked(ctx, g, key, raw, offset, length)
	} else if total, err = g.Size(ctx, key); err == nil {
		if offset >= total {
			w.end()
			return io.NopCloser(bytes.NewReader(nil)), total, nil
		}
		if length >= 0 {
			length = min(length, total-offset)
		}
		rc, err = g.Open(ctx, key, offset, length)
	}
	if errors.Is(err, ErrNotFound) {
		if unsure != nil {
			return nil, 0, unsure
		}
		if g.sure {
			return nil, 0, err
		}
		if err := p.still(asked, base); err != nil {
			return nil, 0, err
		}
	}
	if err = w.why(err); err != nil {
		if !p.onDisk() && broken(err) {
			err = p.brokeOff(err)
		}
		return nil, 0, ofFile{err}
	}
	body := rc
	rc = limited{p.reading(body, w), closerFunc(func() error {
		defer w.end()
		return body.Close()
	})}
	return rc, total, nil
}

// ofFile is an error of reading or removing one file in a place that is there. It is neither
// one of the place nor one of storing what was read.
type ofFile struct{ error }

func (o ofFile) Unwrap() error { return o.error }

// watched ends the work with a place that neither takes nor sends anything for too long.
type watched struct {
	p     *Place
	ctx   context.Context
	stop  context.CancelCauseFunc
	timer *time.Timer
}

var errStalled = errors.New("nothing came for too long")

// startStalls is how many times longer a request may take to begin or to end, because
// some are sent again by themselves.
const startStalls = 5

func (p *Place) watch(ctx context.Context) (context.Context, *watched) {
	ctx, stop := context.WithCancelCause(ctx)
	return ctx, &watched{p, ctx, stop, time.AfterFunc(startStalls*p.files.stall, func() { stop(errStalled) })}
}

func (w *watched) end() {
	w.timer.Stop()
	w.stop(nil)
}

// why names the real reason of an error that comes from giving up.
func (w *watched) why(err error) error {
	if err != nil && context.Cause(w.ctx) == errStalled {
		return w.p.brokeOff(errStalled)
	}
	return err
}

// body is what is sent. Each part of it that is taken is a sign of life.
func (w *watched) body(r io.ReadSeeker) io.ReadSeeker { return &sent{r, w} }

type sent struct {
	io.ReadSeeker
	w *watched
}

func (s *sent) Read(b []byte) (int, error) {
	s.w.timer.Reset(startStalls * s.w.p.files.stall)
	return s.ReadSeeker.Read(b)
}

// timed runs the clock while a file is opened or closed and while a part of it is awaited,
// and not while whoever reads it takes their time.
type timed struct {
	Backend
	w *watched
}

func (t timed) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	stall := t.w.p.files.stall
	t.w.timer.Reset(startStalls * stall)
	rc, err := t.Backend.Open(ctx, key, offset, length)
	t.w.timer.Stop()
	if err != nil {
		return nil, err
	}
	return limited{readerFunc(func(b []byte) (int, error) {
		t.w.timer.Reset(stall)
		defer t.w.timer.Stop()
		return rc.Read(b)
	}), closerFunc(func() error {
		t.w.timer.Reset(stall)
		defer t.w.timer.Stop()
		return rc.Close()
	})}, nil
}

// reading tells a connection that ends in the middle of a file from trouble with the
// file itself.
func (p *Place) reading(r io.Reader, w *watched) readerFunc {
	return func(b []byte) (int, error) {
		n, err := r.Read(b)
		if err == nil || err == io.EOF {
			return n, err
		}
		err = w.why(err)
		var known *Problem
		if !p.onDisk() && !errors.As(err, &known) && !errors.Is(err, ErrDamaged) && !errors.Is(err, ErrNotFound) && !errors.Is(err, context.Canceled) {
			err = p.brokeOff(err)
		}
		return n, ofFile{err}
	}
}

func (p *Place) brokeOff(err error) *Problem {
	return &Problem{Kind: Unreachable, Say: p.subject() + " stopped answering in the middle of a file.", Fix: "Check the connection to it.", Err: err}
}

// broken is an error of the connection.
func broken(err error) bool {
	var known *Problem
	var wire net.Error
	return !errors.As(err, &known) && !errors.Is(err, context.Canceled) && !errors.Is(err, ErrNotFound) &&
		(errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) || errors.As(err, &wire))
}

// removable says why a file may not be removed now, if anything speaks against it.
func (p *Place) removable(ctx context.Context, base, key string) error {
	ctx, cancel := context.WithTimeout(ctx, startStalls*p.files.stall)
	defer cancel()
	if err := p.ready(ctx); err != nil {
		return err
	}
	if err := p.still(ctx, base); err != nil {
		return err
	}
	id, now := p.who()
	if now != base {
		return p.swapped()
	}
	if !p.onDisk() || strings.HasPrefix(path.Base(key), id) {
		return nil
	}
	_, err := p.backend.Size(ctx, key)
	if err == nil {
		return &Problem{
			Kind: Foreign, Say: "The file " + key + " came to " + p.Where + " without prosa, so prosa does not delete it.",
			Fix: "Delete it by hand.",
		}
	}
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// remove deletes a file of the place with this base. Another disk can come to the
// address at any moment, and may be a copy of this one with the same files.
func (p *Place) remove(ctx context.Context, base, key string) error {
	if strings.HasSuffix(key, testExt) { // a test may be using it again
		p.trying.Lock()
		defer p.trying.Unlock()
	}
	if err := p.removable(ctx, base, key); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, startStalls*p.files.stall)
	defer cancel()
	return p.hold(ctx, base, func(g grip) error {
		if err := g.Remove(ctx, key); err != nil {
			return ofFile{err}
		}
		return nil
	})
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
		if err = p.tidy(ctx, p.ID()); err == nil { // what it needs may be gone
			err = p.try(ctx, nil)
		}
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
	ctx, cancel := context.WithTimeout(ctx, p.files.stall)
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
		if err = p.tidy(ctx, p.ID()); err == nil {
			err = p.try(ctx, &steps)
		}
	}
	if last := &steps[len(steps)-1]; last.Err == nil {
		last.Err = AsProblem(err) // it went away between two steps
	}
	if err == nil {
		p.mu.Lock()
		p.stuck = false
		p.mu.Unlock()
	}
	p.saw(err, steps[0].Took)
	return steps
}

// try writes and reads a file. With steps it is a test, and has to remove it too. A
// place that keeps it still takes new files.
func (p *Place) try(ctx context.Context, steps *[]Step) error {
	ctx, cancel := context.WithTimeout(ctx, p.files.stall)
	defer cancel()
	p.trying.Lock()
	defer p.trying.Unlock()
	id, base := p.who()
	if !strings.HasPrefix(p.trial, id+"-") {
		p.trial = id + "-" + strings.ToLower(rand.Text()) + testExt
	}
	return p.hold(ctx, base, func(g grip) error { return p.tryOn(ctx, g, base, steps) })
}

func (p *Place) tryOn(ctx context.Context, g grip, base string, steps *[]Step) error {
	key, body := p.trial, make([]byte, testSize)
	_, _ = rand.Read(body)
	read := func(offset, length int64) error {
		rc, err := g.Open(ctx, key, offset, length)
		if err != nil {
			return err
		}
		defer func() { _ = rc.Close() }()
		got, err := io.ReadAll(io.LimitReader(rc, testSize+1))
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
	wrote, removed := false, false
	defer func() {
		if !wrote || removed || p.undo(ctx, g, base, key) == nil || p.files.pool == nil {
			return
		}
		noting, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := ToRemove(noting, p.files.pool, base+key); err != nil {
			p.files.log.Warn("storage: a file stays behind", "uri", base+key, "err", err)
		}
	}()
	for _, step := range []struct {
		name string
		do   func() error
	}{
		{"Write 1 MB", func() error {
			err := g.Put(ctx, key, bytes.NewReader(body), testSize)
			wrote = err == nil || unclear(err)
			return err
		}},
		{"Read it back", func() error { return read(0, -1) }},
		{"Read a part", func() error { return read(testSize/2, 64<<10) }},
		{"Remove it", func() error {
			err := g.Remove(ctx, key)
			removed = err == nil
			if steps == nil {
				return nil
			}
			return err
		}},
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
