package rawstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Files is every place that the settings name. New files go to one of them, and
// each file is read from where its raw_uri says it is.
type Files struct {
	pool   *pgxpool.Pool
	places []*Place
	log    *slog.Logger

	stall time.Duration // how long a place may send nothing in the middle of a file
	retry time.Duration // the first wait before a file that cannot be read is tried again
}

func newFiles(pool *pgxpool.Pool) *Files {
	return &Files{pool: pool, log: slog.Default(), stall: time.Minute, retry: time.Second}
}

// Open connects to every place. Settings that cannot be read are an error, and
// so is a main place that has never worked. One that worked before may be away
// for now: the server starts without it.
func Open(ctx context.Context, pool *pgxpool.Pool, settings []Setting) (*Files, error) {
	f := newFiles(pool)
	for _, s := range settings {
		a, err := s.parse(pool)
		if err != nil {
			return nil, err
		}
		b, err := a.open()
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("%s: %w", s.Var, err)
		}
		f.places = append(f.places, &Place{Setting: s, Kind: a.Kind, Where: a.Where, Address: a.Clean, Pack: a.Pack, Unproven: a.Unproven, base0: a.Base, backend: b, files: f, health: Health{Free: -1}})
	}
	// One after the other, so that two settings of one place always end the same way.
	for i, p := range f.places {
		err := p.join(ctx)
		if err != nil && i == 0 && p.ID() == "" && !AsProblem(err).Kind.unsure() {
			f.Close()
			return nil, fmt.Errorf("%s: %w", p.Var, err)
		}
	}
	for _, p := range f.places { // the files that one misses may be in one after it
		if h := p.Health(); p.ID() == "" && h.Problem != nil && h.Problem.Kind.unsure() {
			_ = p.join(ctx)
		}
	}
	return f, nil
}

// Fixed is a single place with nothing about it in Postgres, for tests.
func Fixed(s Setting) (*Files, error) {
	a, err := s.parse(nil)
	if err != nil {
		return nil, err
	}
	b, err := a.open()
	if err != nil {
		return nil, err
	}
	f := newFiles(nil)
	f.places = []*Place{{Setting: s, Kind: a.Kind, Where: a.Where, Address: a.Clean, Pack: a.Pack, Unproven: a.Unproven, backend: b, files: f, id: "fixed", base: a.Base, joined: true}}
	return f, nil
}

// Watch looks at every place now and then until ctx ends, and more often at one
// that has a problem.
func (f *Files) Watch(ctx context.Context) {
	var g sync.WaitGroup
	for _, p := range f.places {
		g.Go(func() { // one that takes long does not hold up the others
			for {
				select {
				case <-ctx.Done():
					return
				case <-time.After(lookSick):
				}
				if h := p.Health(); h.Problem != nil || time.Since(h.Checked) >= lookEvery {
					p.look(ctx)
				}
			}
		})
	}
	g.Wait()
}

func (f *Files) Close() {
	for _, p := range f.places {
		_ = p.backend.Close()
	}
}

// Places are in the order of the settings, the main one first.
func (f *Files) Places() []*Place { return f.places }

func (f *Files) byID(id string) *Place {
	for _, p := range f.places {
		if id != "" && p.ID() == id {
			return p
		}
	}
	return nil
}

// Named finds a place by its name.
func (f *Files) Named(name string) (*Place, error) {
	names := make([]string, 0, len(f.places))
	for _, p := range f.places {
		if p.Name == name {
			return p, nil
		}
		names = append(names, p.Name)
	}
	return nil, fmt.Errorf("there is no place called %q. There is: %s", name, strings.Join(names, ", "))
}

// Current is the place for new files: the one that the owner chose, or the main one
// when there is no choice. It is a Problem when this server does not know the place.
func (f *Files) Current(ctx context.Context) (*Place, error) {
	if f.pool == nil {
		return f.places[0], nil
	}
	return f.current(ctx, f.pool)
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func (f *Files) current(ctx context.Context, q querier) (*Place, error) {
	var id, address string
	err := q.QueryRow(ctx, `SELECT place_id, address FROM storage_choice JOIN storage_places ON id = place_id`).Scan(&id, &address)
	if errors.Is(err, pgx.ErrNoRows) {
		return f.places[0], nil
	}
	if err != nil {
		return nil, fmt.Errorf("read storage_choice: %w", err)
	}
	if p := f.byID(id); p != nil {
		return p, nil
	}
	// Another server may know that place, and may have moved everything there.
	return nil, &Problem{
		Kind: Unset, Say: "New files go to " + address + ", and the settings of this server do not name it.",
		Fix: "Add it to the settings again, or send new files to another place.",
	}
}

// Held answers whether the file under a raw_uri can be counted on. It cannot when its
// place is not set up, or is there without its mark. A device may delete its own copy only
// when it is proven too.
func (f *Files) Held(ctx context.Context, q querier) (func(uri string) (held, proven bool), error) {
	if f.pool == nil {
		return func(string) (bool, bool) { return true, true }, nil
	}
	rows, err := q.Query(ctx, `SELECT id, base FROM storage_places ORDER BY length(base) DESC`)
	if err != nil {
		return nil, fmt.Errorf("read storage_places: %w", err)
	}
	type known struct {
		base         string
		well, proven bool
	}
	places, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (k known, err error) {
		var id string
		if err := r.Scan(&id, &k.base); err != nil {
			return k, err
		}
		if p := f.byID(id); p != nil {
			problem := p.Health().Problem
			k.well = problem == nil || (!problem.Kind.unsure() && problem.Kind != Gone && problem.Kind != Stranger)
			k.proven = k.well && !p.Unproven
		}
		return k, nil
	})
	if err != nil {
		return nil, fmt.Errorf("read storage_places: %w", err)
	}
	return func(uri string) (held, proven bool) {
		for _, k := range places {
			if strings.HasPrefix(uri, k.base) {
				return k.well, k.proven
			}
		}
		return uri == "", uri == ""
	}, nil
}

// ErrUnproven says why a file stays although another one took its place.
var ErrUnproven = &Problem{
	Kind: Unproven, Say: "An old copy stays while the file in use is kept over SFTP. A disk there can be swapped without prosa noticing, so prosa deletes nothing because of a file there.",
	Fix: "Move the files to another kind of place first.",
}

// proven is ErrUnproven for a file that is no reason to delete another one.
func (f *Files) proven(ctx context.Context, uri string) error {
	if uri == "" {
		return nil // a session that is gone
	}
	p, _, err := f.find(ctx, uri)
	if err == nil && p.Unproven {
		return ErrUnproven
	}
	return err
}

// Outlives says whether the file that a push replaced stays as an old copy. It does when the
// newer one is kept over SFTP and the old one is not, and when that cannot be found out.
func (f *Files) Outlives(ctx context.Context, old, now string) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := f.proven(ctx, now)
	return err != nil && (!errors.Is(err, ErrUnproven) || !errors.Is(f.proven(ctx, old), ErrUnproven))
}

// unproven are the ids of the places whose files are no such reason.
func (f *Files) unproven() []string {
	ids := []string{}
	for _, p := range f.places {
		if id := p.ID(); p.Unproven && id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// Choose sends new files to p from now on, when it takes them.
func (f *Files) Choose(ctx context.Context, p *Place) error {
	if err := p.ready(ctx); err != nil {
		return err
	}
	if err := p.try(ctx, nil); err != nil {
		return p.failed(err)
	}
	return pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error { return f.choose(ctx, tx, p) })
}

// choose waits for the pushes that are committing, and those after it see p.
func (f *Files) choose(ctx context.Context, tx pgx.Tx, p *Place) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(2, 0)`); err != nil {
		return fmt.Errorf("lock the choice: %w", err)
	}
	_, err := tx.Exec(ctx, `INSERT INTO storage_choice(place_id) VALUES ($1) ON CONFLICT (one) DO UPDATE SET place_id = EXCLUDED.place_id`, p.ID())
	if err != nil {
		return fmt.Errorf("save the choice: %w", err)
	}
	return nil
}

// StillCurrent reports whether uri is where new files go, and keeps that so until
// tx ends. A push asks before it commits: a move that began during its upload
// would not see its file.
func (f *Files) StillCurrent(ctx context.Context, tx pgx.Tx, uri string) (bool, error) {
	if f.pool == nil {
		return true, nil
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(2, 0)`); err != nil {
		return false, fmt.Errorf("lock the choice: %w", err)
	}
	now, err := f.current(ctx, tx)
	if err != nil {
		return false, err
	}
	var in *Place
	for _, p := range f.places {
		if base := p.Base(); base != "" && strings.HasPrefix(uri, base) && (in == nil || len(base) > len(in.Base())) {
			in = p
		}
	}
	return in == now, nil
}

// Put stores a new file in the current place.
func (f *Files) Put(ctx context.Context, key string, body io.ReadSeeker, size int64, hash string) (uri string, stored int64, err error) {
	p, err := f.Current(ctx)
	if err != nil {
		return "", 0, err
	}
	return p.put(ctx, "", key, body, size, hash)
}

// find returns the place that uri is in and its base.
func (f *Files) find(ctx context.Context, uri string) (*Place, string, error) {
	var id, base, address string
	err := pgx.ErrNoRows
	if f.pool != nil {
		err = f.pool.QueryRow(ctx, `SELECT id, base, address FROM storage_places WHERE starts_with($1, base) ORDER BY length(base) DESC LIMIT 1`, uri).Scan(&id, &base, &address)
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, "", fmt.Errorf("read storage_places: %w", err)
	}
	if err == nil {
		if p := f.byID(id); p != nil {
			return p, base, nil
		}
		for _, p := range f.places { // registered a moment ago, here or by another server
			if p.ID() == "" && p.Address == address {
				return p, base, nil
			}
		}
	} else {
		for _, p := range f.places { // one that is not registered yet, or a fixed one
			if b := p.Base(); b != "" && strings.HasPrefix(uri, b) {
				return p, b, nil
			}
		}
		address, _, _ = strings.Cut(uri, "?")
	}
	return nil, "", &Problem{
		Kind: Unset, Say: "The file is in " + address + ", which is not set up anymore.",
		Fix: "Add that place to the settings of the server again, as PROSA_STORAGE_OLD.",
	}
}

// OpenURI reads a range of a file, and says how long all of it is. A length
// below zero is the rest.
func (f *Files) OpenURI(ctx context.Context, uri string, offset, length int64) (io.ReadCloser, int64, error) {
	return f.open(ctx, uri, offset, length, false)
}

// ReadURI is OpenURI for showing a file to a person. It also reads from a place that
// has no mark. What it finds there is no reason to change or delete anything.
func (f *Files) ReadURI(ctx context.Context, uri string, offset, length int64) (io.ReadCloser, int64, error) {
	return f.open(ctx, uri, offset, length, true)
}

func (f *Files) open(ctx context.Context, uri string, offset, length int64, doubt bool) (io.ReadCloser, int64, error) {
	p, base, err := f.find(ctx, uri)
	if err != nil {
		return nil, 0, err
	}
	return p.open(ctx, base, strings.TrimPrefix(uri, base), offset, length, doubt)
}

// removable says why a file may not be removed now, if anything speaks against it.
func (f *Files) removable(ctx context.Context, uri string) error {
	p, base, err := f.find(ctx, uri)
	if err != nil {
		return err
	}
	return p.removable(ctx, base, strings.TrimPrefix(uri, base))
}

// Remove deletes a file. It is no error when there is none.
func (f *Files) Remove(ctx context.Context, uri string) error {
	p, base, err := f.find(ctx, uri)
	if err != nil {
		return err
	}
	return p.remove(ctx, base, strings.TrimPrefix(uri, base))
}

// still checks that the place of a file is the one that is there now.
func (f *Files) still(ctx context.Context, uri string) error {
	p, base, err := f.find(ctx, uri)
	if err != nil {
		return err
	}
	return p.still(ctx, base)
}
