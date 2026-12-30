package rawstore

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"maps"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/sync/errgroup"
)

// A job works through many files: it moves them, checks them, or removes old
// copies. Its state is in Postgres, so it goes on after a restart, one runs at a
// time, and the panel and the command line see the same one. Whoever holds the
// lease runs it.
type Job struct {
	ID                    int64
	Kind, State           string
	PlaceID               string // where a move goes
	RemoveOld             bool
	Reads                 Reads // for a check
	Cause                 Cause
	TotalFiles, DoneFiles int64
	TotalBytes, DoneBytes int64
	Failed, Fixed         int64
	Kept                  int64  // old copies that a move or a clean could not remove
	Unread                int64  // files that are there, and that a check or a move did not read whole
	Lost                  int64  // files whose loss was accepted, which are in no other number
	Missed                int64  // files that a check could not look at, because their place was away
	Note, NoteKind        string // why it waits, and the Kind of that problem
	Created               time.Time
	Finished              *time.Time
	Busy                  time.Duration // time it has worked, without pauses

	cursor string
}

const (
	JobMove  = "move"
	JobCheck = "check"
	JobClean = "clean"

	Running = "running"
	Paused  = "paused"
	Done    = "done"
	Stopped = "stopped"
)

// Cause is why a job began.
type Cause string

const (
	ByPerson  Cause = "person"
	ByRoutine Cause = "routine"
	ByAccept  Cause = "accept" // of a place, whose files all count as missing until they are read
)

const (
	leaseTime  = 15 * time.Second
	jobTick    = 500 * time.Millisecond
	jobPoll    = time.Second
	jobWorkers = 4
	jobBatch   = 64
	jobTries   = 3
	listAge    = time.Hour // a list says nothing about what went after it
)

const jobColumns = `id, kind, state, COALESCE(place_id, ''), remove_old, reads, cause, cursor, total_files, total_bytes, done_files, done_bytes,
	failed_files, fixed_files, kept_files, unread_files, lost_files, missed_files, note, note_kind, created_at, finished_at, busy_seconds`

func scanJob(row pgx.Row) (*Job, error) {
	var j Job
	var busy float64
	err := row.Scan(&j.ID, &j.Kind, &j.State, &j.PlaceID, &j.RemoveOld, &j.Reads, &j.Cause, &j.cursor, &j.TotalFiles, &j.TotalBytes, &j.DoneFiles, &j.DoneBytes,
		&j.Failed, &j.Fixed, &j.Kept, &j.Unread, &j.Lost, &j.Missed, &j.Note, &j.NoteKind, &j.Created, &j.Finished, &busy)
	j.Busy = time.Duration(busy * float64(time.Second))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &j, err
}

// Active is the job that runs or is paused, or nil.
func (f *Files) Active(ctx context.Context) (*Job, error) {
	return scanJob(f.pool.QueryRow(ctx, `SELECT `+jobColumns+` FROM storage_jobs WHERE state IN ('running', 'paused')`))
}

// Last is the newest job of a kind that has ended, or nil.
func (f *Files) Last(ctx context.Context, kind string) (*Job, error) {
	return scanJob(f.pool.QueryRow(ctx, `SELECT `+jobColumns+` FROM storage_jobs WHERE kind = $1 AND state IN ('done', 'stopped') ORDER BY finished_at DESC LIMIT 1`, kind))
}

// Job reads one job, or nil.
func (f *Files) Job(ctx context.Context, id int64) (*Job, error) {
	return scanJob(f.pool.QueryRow(ctx, `SELECT `+jobColumns+` FROM storage_jobs WHERE id = $1`, id))
}

// ErrBusy says that another job runs or is paused.
var ErrBusy = &Problem{Kind: Busy, Say: "Another storage job is running or paused.", Fix: "Finish or stop it first."}

// start begins a job. It ends a check that runs and reads less than this job does. What a
// check has found by then stays. The check of a place that was accepted goes on: until its
// end, files that are well count as missing.
func (f *Files) start(ctx context.Context, tx pgx.Tx, j Job) (*Job, error) {
	if j.Kind != JobCheck {
		if err := f.endCheck(ctx, tx, `cause <> 'accept'`); err != nil {
			return nil, err
		}
	} else if j.Reads == ReadAll {
		if err := f.endCheck(ctx, tx, `reads <> 'all'`); err != nil {
			return nil, err
		}
	}
	job, err := scanJob(tx.QueryRow(ctx, `INSERT INTO storage_jobs(kind, place_id, remove_old, reads, total_files, total_bytes, unread_files, cause) VALUES ($1, NULLIF($2, ''), $3, $4, $5, $6, $7, $8)
		RETURNING `+jobColumns, j.Kind, j.PlaceID, j.RemoveOld, cmp.Or(j.Reads, ReadAll), j.TotalFiles, j.TotalBytes, j.Unread, cmp.Or(j.Cause, ByPerson)))
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.ConstraintName == "storage_jobs_one_at_a_time" {
		return nil, ErrBusy
	}
	return job, err
}

// endCheck stops a check that runs or is paused, if it is one of these.
func (f *Files) endCheck(ctx context.Context, tx pgx.Tx, which string) error {
	_, err := tx.Exec(ctx, `UPDATE storage_jobs SET state = 'stopped', note = '', note_kind = '', finished_at = NOW()
		WHERE kind = 'check' AND state IN ('running', 'paused') AND `+which)
	if err != nil {
		return fmt.Errorf("end the check that runs: %w", err)
	}
	return nil
}

// SetState pauses, continues or stops the active job.
func (f *Files) SetState(ctx context.Context, id int64, state string) error {
	tag, err := f.pool.Exec(ctx, `UPDATE storage_jobs SET state = $2, note = '', note_kind = '', lease_until = CASE WHEN $2 = 'running' THEN NOW() ELSE lease_until END,
		finished_at = CASE WHEN $2 = 'stopped' THEN NOW() END WHERE id = $1 AND state IN ('running', 'paused')`, id, state)
	if err == nil && tag.RowsAffected() == 0 {
		return &Problem{Kind: Ended, Say: "This job has already ended."}
	}
	return err
}

// inPlace finds the place of a session s: the one with the longest base that its
// raw_uri begins with.
const inPlace = `(SELECT p.id FROM storage_places p WHERE starts_with(s.raw_uri, p.base) ORDER BY length(p.base) DESC LIMIT 1)`

// Holding is how much is in one place.
type Holding struct {
	Place        *Place // nil when no setting names it
	Address      string
	Files, Bytes int64
	Stored       int64 // what the files take there
	Bad          int64 // files that are missing, damaged or cannot be read
	Lost         int64 // those of them whose loss the owner accepted, which no move tries
}

// Holdings counts the files of sessions by place, the fullest first.
func (f *Files) Holdings(ctx context.Context) ([]Holding, error) {
	bases := make([]string, len(f.places)) // of a place that is not registered yet
	for i, p := range f.places {
		if id, base := p.who(); id == "" {
			bases[i] = base
		}
	}
	rows, err := f.pool.Query(ctx, `
		WITH held AS (
			SELECT COALESCE(`+inPlace+`, (SELECT 'base ' || b FROM unnest($1::text[]) b WHERE b <> '' AND starts_with(s.raw_uri, b) ORDER BY length(b) DESC LIMIT 1), 'at ' || substring(s.raw_uri from '^[a-z0-9]+://[^/]*')) AS place, count(*) AS files, sum(raw_size)::bigint AS bytes, sum(COALESCE(raw_stored, raw_size))::bigint AS stored,
				count(l.session_id) AS bad, count(l.accepted_at) AS lost
			FROM sessions s LEFT JOIN storage_problems l ON l.session_id = s.id AND l.kind <> 'unset' WHERE raw_uri <> '' GROUP BY 1)
		SELECT COALESCE(place, ''), COALESCE(address, ''), files, bytes, stored, bad, lost FROM held LEFT JOIN storage_places ON id = place ORDER BY files DESC, place`, bases)
	if err != nil {
		return nil, fmt.Errorf("count the files: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (h Holding, err error) {
		var id string
		err = r.Scan(&id, &h.Address, &h.Files, &h.Bytes, &h.Stored, &h.Bad, &h.Lost)
		if base, ok := strings.CutPrefix(id, "base "); ok {
			h.Place = f.places[slices.Index(bases, base)]
		} else if at, ok := strings.CutPrefix(id, "at "); ok { // no place was ever registered there
			h.Address = at
		} else {
			h.Place = f.byID(id)
		}
		if h.Place != nil {
			h.Address = h.Place.Address
		}
		return h, err
	})
}

// Plan is what a move would do.
type Plan struct {
	To            *Place
	From          []Holding // what is elsewhere now
	Files, Bytes  int64     // Files is without the lost ones
	Need          int64     // what the files will take, about
	Free          int64     // -1 when unknown
	AlreadyThere  int64
	OutOfReach    int64    // files in places that are not set up
	Why           *Problem // why it cannot start
	NewFilesThere bool     // new files go there already
}

// packedShare is what packed files take of their size, before there are any to
// measure.
const packedShare = 0.3

// PlanMove looks at what moving everything to a place means, and changes nothing.
func (f *Files) PlanMove(ctx context.Context, to *Place) (*Plan, error) {
	held, err := f.Holdings(ctx)
	if err != nil {
		return nil, err
	}
	err = to.ready(ctx)
	plan := &Plan{To: to, Free: to.Health().Free, Why: AsProblem(err)}
	share := packedShare
	for _, h := range held { // what packed files elsewhere take is a better guess
		if h.Stored < h.Bytes {
			share = float64(h.Stored) / float64(h.Bytes)
		}
	}
	for _, h := range held {
		if h.Place == to {
			plan.AlreadyThere = h.Files - h.Lost
			if h.Stored < h.Bytes {
				share = float64(h.Stored) / float64(h.Bytes)
			}
			continue
		}
		plan.From = append(plan.From, h)
		plan.Files, plan.Bytes = plan.Files+h.Files-h.Lost, plan.Bytes+h.Bytes
		if h.Place == nil {
			plan.OutOfReach += h.Files
		}
	}
	plan.Need = plan.Bytes
	if to.Pack {
		plan.Need = int64(float64(plan.Bytes) * share)
	}
	if plan.Why == nil && plan.Free >= 0 && plan.Need > plan.Free {
		plan.Why = &Problem{Kind: Full, Say: "There is not enough room in " + to.Where + ".", Fix: "Free some space there first."}
	}
	now, err := f.Current(ctx)
	var away *Problem
	if err != nil && !errors.As(err, &away) {
		return nil, err
	}
	plan.NewFilesThere = now == to
	return plan, nil
}

// Move sends new files to a place and moves all the others there. A check that runs ends
// for it, because every file that moves is read whole.
func (f *Files) Move(ctx context.Context, to *Place, removeOld bool) (*Job, error) {
	if active, err := f.Active(ctx); err != nil || (active != nil && active.Kind != JobCheck) {
		return nil, cmpErr(err, ErrBusy)
	}
	for _, step := range to.Test(ctx) {
		if step.Err != nil {
			return nil, step.Err
		}
	}
	plan, err := f.PlanMove(ctx, to)
	if err != nil {
		return nil, err
	}
	if plan.Why != nil {
		return nil, plan.Why
	}
	var job *Job
	err = pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
		if err := f.choose(ctx, tx, to); err != nil {
			return err
		}
		job, err = f.start(ctx, tx, Job{Kind: JobMove, PlaceID: to.ID(), RemoveOld: removeOld, TotalFiles: plan.Files, TotalBytes: plan.Bytes, Unread: plan.AlreadyThere})
		return err
	})
	if err != nil {
		return nil, err
	}
	return job, nil
}

// Check looks for files that are missing or damaged.
func (f *Files) Check(ctx context.Context, reads Reads) (job *Job, err error) {
	return f.checkFor(ctx, reads, ByPerson)
}

func (f *Files) checkFor(ctx context.Context, reads Reads, cause Cause) (job *Job, err error) {
	err = pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
		job, err = f.check(ctx, tx, reads, cause)
		return err
	})
	if err != nil {
		return nil, err
	}
	return job, nil
}

func (f *Files) check(ctx context.Context, tx pgx.Tx, reads Reads, cause Cause) (*Job, error) {
	j := Job{Kind: JobCheck, Reads: reads, Cause: cause}
	if err := tx.QueryRow(ctx, `SELECT count(*), COALESCE(sum(raw_size), 0)::bigint FROM sessions WHERE raw_uri <> ''`).Scan(&j.TotalFiles, &j.TotalBytes); err != nil {
		return nil, fmt.Errorf("count the files: %w", err)
	}
	return f.start(ctx, tx, j)
}

// Copies counts the files that moves have left, which can still repair one.
func (f *Files) Copies(ctx context.Context) (files, bytes int64, err error) {
	err = f.pool.QueryRow(ctx, `SELECT count(*), COALESCE(sum(size), 0)::bigint FROM storage_copies`).Scan(&files, &bytes)
	return files, bytes, err
}

// Clean removes the old copies, and ends a check that runs. It takes the ones that are there now for its own. One whose
// transaction ends later is not among them, whatever its time says.
func (f *Files) Clean(ctx context.Context) (*Job, error) {
	var job *Job
	err := pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) (err error) {
		if job, err = f.start(ctx, tx, Job{Kind: JobClean}); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE storage_copies SET job_id = $1`, job.ID); err != nil {
			return fmt.Errorf("list the old copies: %w", err)
		}
		job, err = scanJob(tx.QueryRow(ctx, `UPDATE storage_jobs SET (total_files, total_bytes) = (SELECT count(*), COALESCE(sum(size), 0) FROM storage_copies WHERE job_id = $1)
			WHERE id = $1 RETURNING `+jobColumns, job.ID))
		if err != nil {
			return fmt.Errorf("count the old copies: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return job, nil
}

// Work runs jobs until ctx ends. Every server does this, and so does the command
// line while it follows a job.
func (f *Files) Work(ctx context.Context) {
	me := strings.ToLower(rand.Text())
	for {
		job, err := scanJob(f.pool.QueryRow(ctx, `UPDATE storage_jobs SET runner = $1, lease_until = NOW() + $2::interval
			WHERE state = 'running' AND lease_until <= NOW() RETURNING `+jobColumns, me, leaseTime))
		if err == nil && job != nil {
			err = f.run(ctx, me, job)
		}
		if err != nil && ctx.Err() == nil {
			f.log.Error("storage: job", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(jobPoll):
		}
	}
}

// errStop ends a run whose job was paused or stopped, or is no longer ours.
var errStop = errors.New("the job was paused or stopped")

// run is one stretch of work on a job.
type run struct {
	f    *Files
	me   string
	job  *Job
	to   *Place
	base string // of the place that the move was started for
	stop context.CancelCauseFunc

	doneFiles, doneBytes, failed, kept, unread, lost, missed atomic.Int64
	listedFiles, listedBytes                                 atomic.Int64 // copies that a clean could not delete, on the list of files to remove

	// The numbers from when the cursor was last moved. A job that goes on looks at the files
	// after the cursor again.
	settled tally

	// For a check, the sizes that the clouds gave, by raw_uri, and when.
	listed   map[string]int64
	listedAt time.Time

	stuck map[string]bool // for a move, the sessions whose file could not be read in this pass

	mu   sync.Mutex // for the settled ones, the cursor, stuck and these
	note *Problem
	last time.Time
	away map[string]time.Time // since when a place gives a check no answer, by its id
}

type tally struct{ failed, kept, unread, lost, missed int64 }

func (r *run) tally() tally {
	return tally{r.failed.Load(), r.kept.Load(), r.unread.Load(), r.lost.Load(), r.missed.Load()}
}

func (f *Files) run(ctx context.Context, me string, job *Job) error {
	working, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	r := &run{f: f, me: me, job: job, to: f.byID(job.PlaceID), stop: stop, last: time.Now(), away: map[string]time.Time{}}
	if r.to != nil {
		r.base = r.to.Base()
	}
	r.doneFiles.Store(job.DoneFiles)
	r.doneBytes.Store(job.DoneBytes)
	r.failed.Store(job.Failed)
	r.kept.Store(job.Kept)
	r.unread.Store(job.Unread)
	r.lost.Store(job.Lost)
	r.missed.Store(job.Missed)
	r.settled = r.tally()

	var beat sync.WaitGroup
	beat.Go(func() {
		for {
			select {
			case <-working.Done():
				return
			case <-time.After(jobTick):
			}
			if err := r.save(working); err != nil {
				stop(err)
				return
			}
		}
	})
	err := f.caught(func() error {
		switch job.Kind {
		case JobMove:
			return r.move(working)
		case JobCheck:
			return r.check(working)
		case JobClean:
			return r.clean(working)
		}
		return nil
	})
	cause := context.Cause(working)
	stop(nil)
	beat.Wait()

	// What follows is said also when the server is going down.
	ending, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	switch {
	case errors.Is(cause, errStop), ctx.Err() != nil: // the next one goes on from here
		return r.leave(ending)
	case err != nil:
		f.log.Error("storage: the "+job.Kind+" is paused", "err", err)
		r.say(AsProblem(err))
		return r.store(ending, Paused)
	}
	r.say(nil)
	if err := r.store(ending, Done); errors.Is(err, errStop) {
		return r.leave(ending)
	} else if err != nil { // the next one goes on from the cursor and says it again
		return cmpErr(r.leave(ending), err)
	}
	f.log.Info("storage: the "+job.Kind+" is done", "files", r.doneFiles.Load(), "failed", r.failed.Load())
	return nil
}

func (r *run) say(note *Problem) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.note = note
}

// save writes the progress, renews the lease, and finds out whether the job goes on.
func (r *run) save(ctx context.Context) error {
	err := r.store(ctx, Running)
	if err == nil || errors.Is(err, errStop) || ctx.Err() != nil {
		return cmpErr(ctx.Err(), err)
	}
	r.f.log.Warn("storage: progress was not saved", "err", err)
	return nil // the lease lasts longer than one failure
}

// leave writes the last progress and gives the job back, whatever its state is by now.
func (r *run) leave(ctx context.Context) error {
	cursor, n := r.reckon()
	_, err := r.f.pool.Exec(ctx, `UPDATE storage_jobs SET done_files = $3, done_bytes = $4, failed_files = $5, kept_files = $6, unread_files = $7, cursor = $8, lost_files = $9, missed_files = $10, lease_until = NOW()
		WHERE id = $1 AND runner = $2`, r.job.ID, r.me, r.doneFiles.Load(), r.doneBytes.Load(), n.failed, n.kept, n.unread, cursor, n.lost, n.missed)
	return err
}

// reckon is what belongs to the same moment as the cursor. A move has none and counts anew.
func (r *run) reckon() (cursor string, n tally) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.job.Kind == JobMove {
		return "", r.tally()
	}
	return r.job.cursor, r.settled
}

// store writes the progress and the state together, so that a job never ends with
// numbers from before its end.
func (r *run) store(ctx context.Context, state string) error {
	cursor, n := r.reckon()
	r.mu.Lock()
	note, worked := r.note, time.Since(r.last)
	var said, kind string
	if note != nil {
		worked, said, kind = 0, note.Error(), string(note.Kind) // waiting is not working
	}
	r.last = time.Now()
	r.mu.Unlock()
	tag, err := r.f.pool.Exec(ctx, `UPDATE storage_jobs SET done_files = $3, done_bytes = $4, failed_files = $5, kept_files = $6, note = $7, cursor = $8,
		busy_seconds = busy_seconds + $9, lease_until = NOW() + $10::interval, note_kind = $11,
		state = $12, finished_at = CASE WHEN $12 = 'done' THEN NOW() END, unread_files = $13, lost_files = $14, missed_files = $15 WHERE id = $1 AND runner = $2 AND state = 'running'`,
		r.job.ID, r.me, r.doneFiles.Load(), r.doneBytes.Load(), n.failed, n.kept, said, cursor, worked.Seconds(), leaseTime, kind, state, n.unread, n.lost, n.missed)
	if err != nil {
		return fmt.Errorf("save the progress: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return errStop
	}
	return nil
}

func (r *run) reached(cursor string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.job.cursor = cursor
	r.settled = r.tally()
}

// one is the file of a session, as its row names it.
type one struct {
	id, uri, hash, device, agent string
	size, stored                 int64
	started                      time.Time
}

func scanOne(row pgx.CollectableRow) (o one, err error) {
	return o, row.Scan(&o.id, &o.uri, &o.hash, &o.size, &o.stored, &o.device, &o.agent, &o.started)
}

const oneColumns = `s.id, s.raw_uri, s.raw_hash, s.raw_size, COALESCE(s.raw_stored, s.raw_size), s.device_id, s.agent, s.started_at`

// caught makes an error of a panic, so that it ends a job and not the server.
func (f *Files) caught(do func() error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			f.log.Error("storage: a job panicked", "panic", p, "stack", string(debug.Stack()))
			err = &Problem{Kind: Other, Say: fmt.Sprintf("prosa itself failed: %v.", p), Fix: "The log of the server says where. Please report it."}
		}
	}()
	return do()
}

// each runs do on several files at a time. Trouble with a place is waited out,
// because it says nothing about the file. What fails for another reason ends the
// job after a few tries.
func each[T any](ctx context.Context, r *run, items []T, do func(context.Context, T) error) error {
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(jobWorkers)
	for _, item := range items {
		g.Go(func() error {
			wait := time.Second
			for tries := 0; ; {
				err := r.f.caught(func() error { return do(ctx, item) })
				if err == nil {
					r.say(nil)
					return nil
				}
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if p := AsProblem(err); p.Kind != Other {
					r.say(p)
				} else if tries++; tries >= jobTries {
					return err
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(wait):
				}
				wait = min(2*wait, 15*time.Second)
			}
		})
	}
	return g.Wait()
}

// fault is what is wrong with one file, whatever the state of its place.
type fault struct{ kind, detail string }

func (e *fault) Error() string { return e.detail }

// patiently repeats do until it says something about the file under uri. A file that alone
// cannot be read or removed, while its place answers, does not hold up the others: after a
// few tries that is a fault too.
func (f *Files) patiently(ctx context.Context, uri string, do func() error) error {
	for wait := f.retry; ; wait *= 2 {
		err := do()
		var no ofFile
		if !errors.As(err, &no) || ctx.Err() != nil || f.still(ctx, uri) != nil {
			return err
		}
		problem := AsProblem(err)
		if wait > 8*f.retry || (problem.Kind == Denied && wait > f.retry) { // waiting does not change rights
			return &fault{"unreadable", "It could not be read. " + problem.Error()}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// copyOut reads a file whole and compares it with its hash.
func (f *Files) copyOut(ctx context.Context, o one, w io.Writer) error {
	rc, _, err := f.OpenURI(ctx, o.uri, o.size, 0, -1)
	if err == nil {
		sum := newHashing()
		_, err = io.Copy(io.MultiWriter(w, sum), io.LimitReader(reading(ctx, rc), o.size+1))
		_ = rc.Close()
		if err == nil && sum.n > o.size {
			err = &fault{"damaged", fmt.Sprintf("It has more than the %s bytes that it should have.", grouped(o.size))}
		}
		if err == nil && sum.n != o.size {
			err = &fault{"damaged", fmt.Sprintf("It has %s bytes and should have %s.", grouped(sum.n), grouped(o.size))}
		}
		if err == nil && sum.Hex() != o.hash {
			err = &fault{"damaged", "Its content is not what the agent wrote."}
		}
	}
	return f.sure(ctx, o.uri, err)
}

// sure takes what was found out about a file only when its place has kept its mark
// meanwhile. Other jobs go by the answer, and remove a copy because of it.
func (f *Files) sure(ctx context.Context, uri string, found error) error {
	found = asFault(found)
	var bad *fault
	if found != nil && (!errors.As(found, &bad) || bad.kind == "unset") {
		return found
	}
	return cmpErr(asFault(f.still(ctx, uri)), found)
}

func asFault(err error) error {
	var p *Problem
	switch {
	case errors.Is(err, ErrNotFound):
		return &fault{"missing", "It is not where it was stored."}
	case errors.Is(err, ErrDamaged):
		return &fault{"damaged", "Its content is not what the agent wrote."}
	case errors.As(err, &p) && (p.Kind == Unset || p.Kind == Foreign):
		return &fault{"unset", p.Error()}
	}
	return err
}

// report writes a fault down. A file that is lost or out of reach here is no reason
// for a device to delete its own, so the server stops saying that it has it: "prosa prune"
// keeps the file of the device, and the next "prosa sync" sends it again.
// It is not noted when the session has another file by now. A lost one is noted already, and
// the owner accepted that. What was noted about an earlier file of the session is over.
func (f *Files) report(ctx context.Context, o one, bad *fault) (noted, lost bool, err error) {
	err = pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `SELECT FROM sessions WHERE id = $1 AND raw_uri = $2 FOR UPDATE`, o.id, o.uri)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		noted = true
		err = tx.QueryRow(ctx, `INSERT INTO storage_problems(session_id, kind, uri, detail) VALUES ($1, $3, $2, $4)
			ON CONFLICT (session_id) DO UPDATE SET uri = EXCLUDED.uri,
				found_at = CASE storage_problems.uri WHEN EXCLUDED.uri THEN storage_problems.found_at ELSE NOW() END,
				told_at = CASE storage_problems.uri WHEN EXCLUDED.uri THEN storage_problems.told_at END,
				asked_at = CASE storage_problems.uri WHEN EXCLUDED.uri THEN storage_problems.asked_at END,
				accepted_at = CASE storage_problems.uri WHEN EXCLUDED.uri THEN storage_problems.accepted_at END,
				kind = CASE EXCLUDED.kind WHEN 'unset' THEN storage_problems.kind ELSE EXCLUDED.kind END,
				detail = CASE EXCLUDED.kind WHEN 'unset' THEN storage_problems.detail ELSE EXCLUDED.detail END
			RETURNING accepted_at IS NOT NULL`, o.id, o.uri, bad.kind, bad.detail).Scan(&lost)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE sync_state SET last_hash = '' WHERE session_id = $1`, o.id)
		return err
	})
	return noted && err == nil, lost, err
}

func (r *run) report(ctx context.Context, o one, bad *fault) (noted, lost bool, err error) {
	noted, lost, err = r.f.report(ctx, o, bad)
	switch {
	case !noted:
	case lost:
		if r.job.Kind == JobCheck {
			r.lost.Add(1)
		}
	default:
		r.failed.Add(1)
		r.mu.Lock()
		if r.stuck != nil {
			r.stuck[o.id] = true
		}
		r.mu.Unlock()
	}
	return noted, lost, err
}

func (r *run) verify(ctx context.Context, o one, whole bool) error {
	return r.f.patiently(ctx, o.uri, func() error { return r.f.verify(ctx, o, whole) })
}

// Confirm reads the file of a session whole, now, and says whether it is what the
// hash says. A device asks this before it deletes its own copy.
func (f *Files) Confirm(ctx context.Context, id, hash string) (bool, error) {
	for tries := 0; ; tries++ {
		var o one
		var synced string
		err := f.pool.QueryRow(ctx, `SELECT s.id, s.raw_uri, s.raw_hash, s.raw_size, y.last_hash FROM sessions s JOIN sync_state y ON y.session_id = s.id WHERE s.id = $1`, id).
			Scan(&o.id, &o.uri, &o.hash, &o.size, &synced)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (o.uri == "" || o.hash != hash || synced != hash)) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("read the session: %w", err)
		}
		err = f.copyOut(ctx, o, io.Discard)
		var bad *fault
		if err != nil && !errors.As(err, &bad) {
			return false, err
		}
		if err == nil { // it can go while it is read
			if err = f.verify(ctx, o, false); err != nil && !errors.As(err, &bad) {
				return false, err
			}
		}
		if changed, err := f.changed(ctx, o); err != nil {
			return false, err
		} else if changed {
			if tries < 3 {
				continue // a push or a move replaced it meanwhile
			}
			return false, nil
		}
		if bad == nil {
			err := f.pool.QueryRow(ctx, `SELECT y.last_hash FROM sessions s JOIN sync_state y ON y.session_id = s.id WHERE s.id = $1 AND s.raw_uri = $2 AND s.raw_hash = $3`, id, o.uri, hash).Scan(&synced)
			if errors.Is(err, pgx.ErrNoRows) {
				return false, nil
			}
			return err == nil && synced == hash, err // a check may have found a fault meanwhile
		}
		f.log.Warn("storage: a raw file is not what the agent wrote", "found", bad.kind, "session", o.id, "uri", o.uri)
		_, _, err = f.report(ctx, o, bad)
		return false, err
	}
}

// settle forgets an earlier fault of a file that was read whole and is well. Only
// then may the device that has it count on this copy again.
func (f *Files) settle(ctx context.Context, o one) error {
	return pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error { return settle(ctx, tx, o) })
}

func settle(ctx context.Context, tx pgx.Tx, o one) error {
	// The session first, as whoever deletes it does.
	tag, err := tx.Exec(ctx, `DELETE FROM storage_problems p USING (SELECT id FROM sessions WHERE id = $1 AND raw_uri = $2 AND raw_hash = $3 FOR UPDATE) s WHERE p.session_id = s.id`, o.id, o.uri, o.hash)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE sync_state SET last_hash = $2 WHERE session_id = $1 AND last_hash = ''`, o.id, o.hash)
	return err
}

// names reads which file a session has. It waits for a push or a move of that
// session whose commit is on its way, so the answer is final for them.
func names(ctx context.Context, tx pgx.Tx, id string) (uri string, err error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, id); err != nil {
		return "", err
	}
	err = tx.QueryRow(ctx, `SELECT raw_uri FROM sessions WHERE id = $1`, id).Scan(&uri)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return uri, err
}

var errNewer = errors.New("the session has another file by now")

// discard removes an old copy, and says whether it was free to go. It moves to the list
// of files to remove first, so it goes whatever happens to this server. now is the file that was
// read and makes the copy free to go. When the session has another one by then, the
// answer is errNewer. A copy whose place does not let it go stays one.
func (f *Files) discard(ctx context.Context, id, uri, now string) (free bool, err error) {
	stays := f.removable(ctx, uri)
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	whole := context.WithoutCancel(ctx) // a commit that is cut off would not say if it was done
	defer func() { _ = tx.Rollback(whole) }()
	named, err := names(ctx, tx, id)
	if err != nil {
		return false, err
	}
	if named != uri { // else it is no old copy
		if named != now {
			return false, errNewer
		}
		if stays != nil {
			return false, stays
		}
		if err := ToRemove(ctx, tx, uri); err != nil {
			return false, err
		}
		free = true
	}
	if _, err := tx.Exec(ctx, `DELETE FROM storage_copies WHERE uri = $1`, uri); err != nil {
		return false, err
	}
	committing, cancel := context.WithTimeout(whole, removeNow)
	defer cancel()
	if err := tx.Commit(committing); err != nil || !free {
		return false, err
	}
	list := f.removals()
	if _, err := list.try(ctx, uri, false); err != nil {
		return true, err
	}
	return true, list.remove(ctx, uri)
}

func (r *run) move(ctx context.Context) error {
	if err := r.moveAll(ctx); err != nil || !r.job.RemoveOld {
		return err
	}
	return r.sweep(ctx)
}

// sweep removes the old copies that an interruption of this move left behind. What a
// push has set apart is not from the move.
func (r *run) sweep(ctx context.Context) error {
	failed := r.failed.Load()
	refused := r.kept.Load() // these are on the list of files to remove, and no copies any more
	for {
		again, err := r.sweepOnce(ctx, &refused)
		if err != nil || !again {
			return err
		}
		r.failed.Store(failed)
	}
}

// sweepOnce says whether a session got another file meanwhile, which is to be read first.
func (r *run) sweepOnce(ctx context.Context, refused *int64) (again bool, err error) {
	rows, err := r.f.pool.Query(ctx, `SELECT s.id, s.raw_uri, s.raw_hash, s.raw_size, c.uri FROM storage_copies c JOIN sessions s ON s.id = c.session_id
		WHERE c.copied_at >= $1 AND NOT c.apart`, r.job.Created)
	if err != nil {
		return false, err
	}
	type leftover struct {
		now one
		old string
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (l leftover, err error) {
		return l, row.Scan(&l.now.id, &l.now.uri, &l.now.hash, &l.now.size, &l.old)
	})
	if err != nil {
		return false, err
	}
	var kept int64
	for _, l := range all {
		err := r.f.verify(ctx, l.now, true)
		var bad *fault
		if errors.As(err, &bad) {
			if _, _, err := r.report(ctx, l.now, bad); err != nil {
				return false, err
			}
		}
		free := false
		if err == nil {
			free, err = r.f.discard(ctx, l.now.id, l.old, l.now.uri)
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if errors.Is(err, errNewer) {
			again = true
		} else if err != nil {
			if free {
				*refused++
			} else {
				kept++
			}
			r.f.log.Warn("storage: an old copy stays behind", "uri", l.old, "err", err)
		}
	}
	r.kept.Store(*refused + kept)
	return again, nil
}

func (r *run) moveAll(ctx context.Context) error {
	if r.to == nil {
		return &Problem{Kind: Unset, Say: "The place to move to is not set up anymore.", Fix: "Add it to the settings of the server again, or stop the move."}
	}
	const left = ` FROM sessions s WHERE raw_uri <> '' AND ` + inPlace + ` IS DISTINCT FROM $1`
	const wanted = `NOT EXISTS (SELECT 1 FROM storage_problems l WHERE l.session_id = s.id AND l.accepted_at IS NOT NULL)`
	// Files that come from a push that began before the move are found by going
	// over the sessions again until nothing is left to move.
	for again := false; ; again = true {
		var files, bytes, lost int64
		if err := r.f.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE wanted), COALESCE(sum(raw_size) FILTER (WHERE wanted), 0)::bigint, count(*) FILTER (WHERE NOT wanted)
			FROM (SELECT raw_size, `+wanted+` AS wanted`+left+`) l`, r.job.PlaceID).Scan(&files, &bytes, &lost); err != nil {
			return err
		}
		r.lost.Store(lost)
		r.doneFiles.Store(max(0, r.job.TotalFiles-files))
		r.doneBytes.Store(max(0, r.job.TotalBytes-bytes))
		if files == 0 { // what a run before this one counted has come over since
			r.failed.Store(0)
			return nil
		}
		if again {
			var readable bool // or a repair by a check that this move ended came in behind it
			if err := r.f.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1`+left+` AND `+wanted+` AND s.id <> ALL(COALESCE($2, '{}'::text[])))`, r.job.PlaceID, slices.Collect(maps.Keys(r.stuck))).Scan(&readable); err != nil {
				return err
			}
			if !readable {
				return nil
			}
		}
		r.failed.Store(0)
		r.stuck = map[string]bool{}
		for after := ""; ; {
			rows, err := r.f.pool.Query(ctx, `SELECT `+oneColumns+left+` AND s.id > $2 ORDER BY s.id LIMIT $3`, r.job.PlaceID, after, jobBatch)
			if err != nil {
				return err
			}
			batch, err := pgx.CollectRows(rows, scanOne)
			if err != nil {
				return err
			}
			if len(batch) == 0 {
				break
			}
			if err := each(ctx, r, batch, r.moveOne); err != nil {
				return err
			}
			after = batch[len(batch)-1].id
		}
	}
}

func (r *run) moveOne(ctx context.Context, o one) error {
	var s spool
	defer func() { s.Close() }()
	err := r.f.patiently(ctx, o.uri, func() error {
		s.Close()
		s = spool{}
		return r.f.copyOut(ctx, o, &s)
	})
	var bad *fault
	if errors.As(err, &bad) {
		changed, e := r.f.changed(ctx, o)
		if e != nil {
			return e
		}
		if changed { // a push replaced it, and that one is in the new place
			r.did(o)
			return nil
		}
		_, _, err = r.report(ctx, o, bad)
		return err
	}
	if err != nil {
		return err
	}
	now, err := r.f.shift(ctx, o, r.to, r.base, &s, nil)
	if err != nil {
		return err
	}
	if r.job.RemoveOld && now != "" { // the sweep looks at what is left
		if free, err := r.f.discard(ctx, o.id, o.uri, now); err != nil && ctx.Err() == nil {
			r.f.log.Warn("storage: an old copy stays behind", "uri", o.uri, "err", err)
			if free {
				r.kept.Add(1)
			}
		}
	}
	r.did(o)
	return nil
}

func (r *run) did(o one) {
	r.doneFiles.Add(1)
	r.doneBytes.Add(o.size)
}

// shift stores what s holds in a place, reads it back, and makes it the file of
// the session. The one before becomes an old copy. A push may have replaced that
// one meanwhile, and then nothing changes and now is empty. A check passes what it repairs,
// and the file before is no copy then when it is gone or damaged.
func (f *Files) shift(ctx context.Context, o one, to *Place, base string, s *spool, fix *repair) (now string, err error) {
	key := NewKey(o.device, o.agent, o.id, o.started)
	uri, stored, err := to.put(ctx, base, key, s.Reader(), s.size, o.hash, f.removals().Expect)
	if err != nil {
		return "", err
	}
	named, replaced := false, false
	defer func() {
		if !named {
			f.removals().Unused(ctx, uri)
		}
	}()
	moved := o
	moved.uri = uri
	if err := f.copyOut(ctx, moved, io.Discard); err != nil {
		var bad *fault
		if errors.As(err, &bad) {
			return "", &Problem{Kind: Other, Say: "A file came back from " + to.Where + " different from what was written.", Fix: "Do not use that place before you know why.", Err: err}
		}
		return "", err
	}
	err = pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
		// The locks that a push takes too, in its order.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, o.id); err != nil {
			return err
		}
		if fix != nil { // it goes where new files go, and a move may just have begun
			if still, err := f.StillCurrent(ctx, tx, uri); err != nil || !still {
				return cmpErr(err, errMoved)
			}
		}
		var was int64
		err := tx.QueryRow(ctx, `UPDATE sessions s SET raw_uri = $3, raw_stored = $4
			FROM (SELECT id, COALESCE(raw_stored, raw_size) AS was FROM sessions WHERE id = $1 AND raw_uri = $2 FOR UPDATE) old
			WHERE s.id = old.id RETURNING old.was`, o.id, o.uri, uri, stored).Scan(&was)
		if errors.Is(err, pgx.ErrNoRows) {
			replaced = true
			return nil
		}
		if err != nil {
			return err
		}
		if err := Arrived(ctx, tx, uri); err != nil {
			return err
		}
		if fix != nil && fix.worthless {
			err = ToRemove(ctx, tx, o.uri)
		} else {
			_, err = tx.Exec(ctx, `INSERT INTO storage_copies(uri, session_id, raw_hash, size) VALUES ($1, $2, $3, $4)
				ON CONFLICT (uri) DO UPDATE SET raw_hash = EXCLUDED.raw_hash, size = EXCLUDED.size, copied_at = EXCLUDED.copied_at`, o.uri, o.id, o.hash, was)
		}
		if err != nil {
			return err
		}
		if err := settle(ctx, tx, moved); err != nil {
			return err
		}
		if fix != nil {
			_, err = tx.Exec(ctx, `UPDATE storage_jobs SET fixed_files = fixed_files + 1 WHERE id = $1`, fix.job)
		}
		return err
	})
	if replaced {
		return "", nil
	}
	if err != nil { // the commit may have gone through without its answer
		asked, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		e := pgx.BeginFunc(asked, f.pool, func(tx pgx.Tx) (err error) { now, err = names(asked, tx, o.id); return err })
		if named = e != nil || now == uri; now != uri {
			return "", err
		}
	}
	named = true
	return uri, nil
}

var errMoved = errors.New("new files go to another place by now")

// changed reports whether the row of a session names another file by now.
func (f *Files) changed(ctx context.Context, o one) (bool, error) {
	var uri string
	err := f.pool.QueryRow(ctx, `SELECT raw_uri FROM sessions WHERE id = $1`, o.id).Scan(&uri)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	return uri != o.uri, err
}

func (r *run) check(ctx context.Context) error {
	if err := r.f.pool.QueryRow(ctx, `SELECT count(*), COALESCE(sum(raw_size), 0)::bigint FROM sessions WHERE raw_uri <> '' AND id <= $1`, r.job.cursor).Scan(&r.job.DoneFiles, &r.job.DoneBytes); err != nil {
		return err
	}
	r.doneFiles.Store(r.job.DoneFiles)
	r.doneBytes.Store(r.job.DoneBytes)
	for after := r.job.cursor; ; {
		if time.Since(r.listedAt) > listAge {
			if err := r.list(ctx, after); err != nil {
				return err
			}
		}
		rows, err := r.f.pool.Query(ctx, `SELECT `+oneColumns+`, COALESCE(`+inPlace+`, ''), EXISTS (SELECT 1 FROM storage_problems WHERE session_id = s.id)
			FROM sessions s WHERE raw_uri <> '' AND s.id > $1 ORDER BY s.id LIMIT $2`, after, jobBatch)
		if err != nil {
			return err
		}
		batch, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (s suspect, err error) {
			return s, row.Scan(&s.id, &s.uri, &s.hash, &s.size, &s.stored, &s.device, &s.agent, &s.started, &s.place, &s.known)
		})
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			return nil
		}
		if err := each(ctx, r, batch, r.checkOne); err != nil {
			return err
		}
		after = batch[len(batch)-1].id
		r.reached(after)
	}
}

// suspect is a file to check, with the id of its place, and whether an earlier check found
// a fault. The right size does not make up for that.
type suspect struct {
	one
	place string
	known bool
}

// misses says whether a check goes on without the files of a place. It waits for one that
// does not answer, but the others have to be looked at too. A check that begins by itself
// says nothing about a place that this server does not know: another one may.
func (r *run) misses(place string, found error) bool {
	p := r.f.byID(place)
	if p == nil {
		return r.job.Cause == ByRoutine
	}
	if r.job.Cause == ByAccept {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	since, away := r.away[place]
	switch {
	case found == nil:
		if away && p.Health().Problem == nil {
			delete(r.away, place)
			return false
		}
	case AsProblem(found).Kind == Other:
		return false
	case !away:
		since = time.Now()
		r.away[place], away = since, true
	}
	return away && time.Since(since) >= r.f.patience
}

func (r *run) miss(o one) {
	r.missed.Add(1)
	r.did(o)
}

func (r *run) checkOne(ctx context.Context, s suspect) error {
	if r.misses(s.place, nil) {
		r.miss(s.one)
		return nil
	}
	o, whole := s.one, s.known || r.job.Reads == ReadAll || (r.job.Reads == ReadNear && !r.f.byID(s.place).far())
	if size, there := r.listed[o.uri]; there && !whole {
		if size == o.stored {
			r.unread.Add(1)
			r.did(o)
			return nil
		}
		whole = true
	}
	err := r.verify(ctx, o, whole)
	var bad *fault
	switch {
	case errors.As(err, &bad):
		if changed, e := r.f.changed(ctx, o); e != nil {
			return e
		} else if !changed {
			fixed, err := r.f.putBack(ctx, o, &repair{r.job.ID, bad.kind == "missing" || bad.kind == "damaged"})
			if err != nil {
				return err
			}
			if !fixed {
				if _, _, err := r.report(ctx, o, bad); err != nil {
					return err
				}
			}
		}
	case err != nil:
		if ctx.Err() == nil && r.misses(s.place, err) {
			r.miss(o)
			return nil
		}
		return err
	case whole:
		if err := r.f.settle(ctx, o); err != nil {
			return err
		}
	default:
		r.unread.Add(1)
	}
	r.did(o)
	return nil
}

func (f *Files) verify(ctx context.Context, o one, whole bool) error {
	if whole {
		return f.copyOut(ctx, o, io.Discard)
	}
	rc, total, err := f.OpenURI(ctx, o.uri, o.size, 0, 0)
	if err == nil {
		_ = rc.Close()
		if total != o.size {
			err = &fault{"damaged", fmt.Sprintf("It has %s bytes and should have %s.", grouped(total), grouped(o.size))}
		}
	}
	return f.sure(ctx, o.uri, err)
}

// repair is what a check does about a file with a fault. The job counts it in the same
// transaction. A worthless file cannot repair another.
type repair struct {
	job       int64
	worthless bool
}

// putBack repairs a file from the newest old copy that is whole. The bytes are stored anew,
// because a removal of that copy may still be on its way.
func (f *Files) putBack(ctx context.Context, o one, fix *repair) (bool, error) {
	rows, err := f.pool.Query(ctx, `SELECT uri FROM storage_copies WHERE session_id = $1 AND raw_hash = $2 AND uri <> $3 ORDER BY copied_at DESC`, o.id, o.hash, o.uri)
	if err != nil {
		return false, err
	}
	copies, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return false, err
	}
	for _, uri := range copies {
		now, err := f.renew(ctx, o, uri, fix)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if err != nil {
			f.log.Warn("storage: an old copy did not repair a file", "session", o.id, "copy", uri, "err", err)
			continue
		}
		if now == "" {
			return true, nil // a push did meanwhile
		}
		if fix.worthless {
			f.removals().Now(ctx, []string{o.uri})
		} else if _, err := f.discard(ctx, o.id, o.uri, now); err != nil && ctx.Err() == nil {
			f.log.Warn("storage: a file that could not be read stays behind", "uri", o.uri, "err", err)
		}
		return true, ctx.Err()
	}
	return false, nil
}

// renew stores what an old copy holds where new files go, as the file of the session.
func (f *Files) renew(ctx context.Context, o one, from string, fix *repair) (now string, err error) {
	var s spool
	defer s.Close()
	old := o
	old.uri = from
	if err := f.copyOut(ctx, old, &s); err != nil {
		return "", err
	}
	to, err := f.Current(ctx)
	if err != nil {
		return "", err
	}
	return f.shift(ctx, o, to, "", &s, fix)
}

// recount is what a clean has done: the copies that were there when it began and are not
// known anymore, without those that could not be deleted yet.
func (r *run) recount(ctx context.Context) error {
	var files, bytes int64
	if err := r.f.pool.QueryRow(ctx, `SELECT count(*), COALESCE(sum(size), 0)::bigint FROM storage_copies WHERE job_id = $1`, r.job.ID).Scan(&files, &bytes); err != nil {
		return err
	}
	r.doneFiles.Store(max(0, r.job.TotalFiles-files-r.listedFiles.Load()))
	r.doneBytes.Store(max(0, r.job.TotalBytes-bytes-r.listedBytes.Load()))
	return nil
}

func (r *run) clean(ctx context.Context) error {
	if err := r.recount(ctx); err != nil {
		return err
	}
	for after := r.job.cursor; ; {
		rows, err := r.f.pool.Query(ctx, `SELECT uri, session_id, size FROM storage_copies WHERE uri > $1 AND job_id = $3 ORDER BY uri LIMIT $2`, after, jobBatch, r.job.ID)
		if err != nil {
			return err
		}
		batch, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (o one, err error) { return o, row.Scan(&o.uri, &o.id, &o.size) })
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			return r.recount(ctx)
		}
		if err := each(ctx, r, batch, r.cleanOne); err != nil {
			return err
		}
		after = batch[len(batch)-1].uri
		r.reached(after)
	}
}

// cleanOne removes a copy once the file that took its place was read whole and is
// well. Its size alone would not tell, and this may be the last good copy.
func (r *run) cleanOne(ctx context.Context, old one) error {
	rows, err := r.f.pool.Query(ctx, `SELECT `+oneColumns+` FROM sessions s WHERE id = $1 AND raw_uri <> ''`, old.id)
	if err != nil {
		return err
	}
	now, err := pgx.CollectOneRow(rows, scanOne)
	gone := errors.Is(err, pgx.ErrNoRows)
	if err != nil && !gone {
		return err
	}
	var bad *fault
	if !gone && now.uri != old.uri {
		if err := r.verify(ctx, now, true); errors.As(err, &bad) {
			noted, lost, err := r.report(ctx, now, bad)
			if lost && err == nil {
				r.kept.Add(1)
			}
			if err != nil || noted {
				return err
			}
			return r.cleanOne(ctx, old) // the session has another file by now
		} else if err != nil {
			return err
		}
	}
	free := false
	err = r.f.patiently(ctx, old.uri, func() error {
		listed, err := r.f.discard(ctx, old.id, old.uri, now.uri)
		free = free || listed
		return err
	})
	if errors.Is(err, errNewer) { // and that one was not read yet
		return r.cleanOne(ctx, old)
	}
	if free && ctx.Err() != nil { // the server goes on with it from the list
		r.did(old)
		return ctx.Err()
	}
	if errors.As(asFault(err), &bad) { // its place is not set up or keeps it, or prosa did not write it
		r.f.log.Warn("storage: an old copy stays", "uri", old.uri, "err", bad)
		r.kept.Add(1)
		if free {
			r.listedFiles.Add(1)
			r.listedBytes.Add(old.size)
		}
		return nil
	}
	if err != nil {
		return err
	}
	r.did(old)
	return nil
}
