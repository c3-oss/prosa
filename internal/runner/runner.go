package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/buildinfo"
	"github.com/c3-oss/prosa/internal/paths"
	"github.com/c3-oss/prosa/internal/runs"
)

// Conversation is what an import found out.
type Conversation struct {
	Cost float64 // of all the files together
	Sent bool    // the server has it
	// Folder is where the conversation takes place.
	Folder string
	// Turns are the ones of the session itself, without those of its helpers, or
	// -1 when prosa does not keep the session yet.
	Turns int64
}

// Options are the parts that a runner gets from outside.
type Options struct {
	Client prosav1connect.RunnerServiceClient
	// Server is the address that the agents of a card find their board at.
	Server string
	// Import reads the files of a session into the store, and sends them when
	// it is told to.
	Import func(ctx context.Context, agent, profile string, files []string, send bool) (Conversation, error)
	Log    *slog.Logger
	// Self is the prosa binary, which becomes the agent.
	Self string
}

// Dir is where a runner keeps its records.
func Dir() (string, error) {
	home, err := paths.Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "runner"), nil
}

// Runner takes orders from the server and works on them.
type Runner struct {
	Options
	disk   disk
	copies string
	finder finder

	mu    sync.Mutex
	tasks map[string]*task
	cards map[string]*card
	room  sync.Mutex // while somebody looks for a place among the ones at work
	money sync.Mutex
	wait  sync.WaitGroup

	folders   []*prosav1.MachineFolder // the projects in these, at that time
	foldersOf []string
	foldersAt time.Time
}

// New makes a runner for this machine.
func New(o Options) (*Runner, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Self == "" {
		if o.Self, err = os.Executable(); err != nil {
			return nil, err
		}
	}
	r := &Runner{Options: o, disk: disk{dir}, copies: filepath.Join(filepath.Dir(dir), "worktrees"), tasks: map[string]*task{}, cards: map[string]*card{}}
	return r, r.disk.prepare()
}

// Run works until ctx ends, and then stops the agents in an orderly way.
func (r *Runner) Run(ctx context.Context) error {
	lock, err := lockFile(r.disk.path("lock"))
	for range 20 { // a look at the status holds it for a moment
		if !errors.Is(err, ErrAlreadyOn) || ctx.Err() != nil {
			break
		}
		sleep(ctx, 50*time.Millisecond)
		lock, err = lockFile(r.disk.path("lock"))
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	// Whoever looks between the lock and the first status knows by this time that
	// the status is about an earlier runner.
	now := time.Now()
	_ = os.Chtimes(r.disk.path("lock"), now, now)
	_ = os.Remove(r.disk.path("status.json")) // it is about an earlier one
	if _, err := LoadConfig(); err != nil {
		return err
	}
	if err := r.recover(ctx); err != nil {
		return err
	}
	r.poll(ctx)
	// The agents see ctx end by themselves.
	r.wait.Wait()
	return nil
}

// recover picks up what an earlier runner left in the middle.
func (r *Runner) recover(ctx context.Context) error {
	_ = os.RemoveAll(r.disk.path("kits")) // no key outlives its message
	records, err := r.disk.load()
	if err != nil {
		return err
	}
	var open []*task
	for _, rec := range records {
		if runs.Ended(rec.Run.State) && rec.Synced && rec.Reported && rec.Order == "" {
			continue
		}
		t := r.task(rec)
		if rec.Run.Card != "" {
			t.card, _ = r.card(rec.Run.Card)
		}
		open = append(open, t)
	}
	r.recoverCards(ctx, func(run string) bool {
		return slices.ContainsFunc(open, func(t *task) bool { return t.rec.Run.Id == run })
	})
	for _, t := range open {
		r.wait.Go(func() { t.recover(ctx) })
	}
	return nil
}

// task gives a record its place among the running ones.
func (r *Runner) task(rec *record) *task {
	t := newTask(r, rec)
	r.mu.Lock()
	r.tasks[rec.Run.Id] = t
	r.mu.Unlock()
	return t
}

// config is what this machine allows right now. It is read each time, so that
// what its owner takes back is gone at once.
func (r *Runner) config() Config {
	conf, err := LoadConfig()
	if err != nil {
		r.Log.Error("nothing is allowed until this is right", "err", err)
		return Config{Freedom: runs.Look, MaxRunning: 1}
	}
	return conf
}

// poll asks for orders, again and again. A change of the local file ends the
// waiting, so that it counts at once.
func (r *Runner) poll(ctx context.Context) {
	var (
		done  []string
		pause = time.Second
		there = false // the first answer comes at once, to know that there is one
	)
	for ctx.Err() == nil {
		conf := r.config()
		asked, cancel := context.WithTimeout(ctx, 45*time.Second)
		go watchConfig(asked, cancel)
		res, err := r.Client.Poll(asked, connect.NewRequest(&prosav1.PollRequest{Machine: r.offer(ctx, conf), DoneKeys: done, NoWait: !there}))
		changed := asked.Err() != nil
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if changed {
				continue
			}
			there = false
			r.status(ctx, explain(err))
			r.Log.Warn("the server does not answer, trying again", "err", err, "in", pause)
			sleep(ctx, pause)
			pause = min(pause*2, 30*time.Second)
			continue
		}
		r.status(ctx, "")
		pause, done, there = time.Second, nil, true
		for _, o := range res.Msg.Orders {
			if r.take(ctx, o) {
				done = append(done, o.Key)
			}
		}
		if len(res.Msg.Orders) > len(done) {
			sleep(ctx, 2*time.Second) // the rest comes again
		}
	}
}

func watchConfig(ctx context.Context, changed func()) {
	path, err := ConfigPath()
	if err != nil {
		return
	}
	stamp := func() time.Time {
		if st, err := os.Stat(path); err == nil {
			return st.ModTime()
		}
		return time.Time{}
	}
	was := stamp()
	for ctx.Err() == nil {
		sleep(ctx, time.Second)
		if !stamp().Equal(was) {
			changed()
			return
		}
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}

func explain(err error) string {
	switch connect.CodeOf(err) {
	case connect.CodeUnauthenticated:
		return "The server does not know this machine any more. Run: prosa login"
	case connect.CodePermissionDenied:
		return "This server starts agents only on the machines of its owner."
	case connect.CodeUnimplemented, connect.CodeNotFound:
		return "The server is older than this prosa and cannot start agents. Update it."
	}
	return "The server does not answer: " + err.Error()
}

func (r *Runner) status(ctx context.Context, problem string) {
	_ = writeJSON(r.disk.path("status.json"), Status{At: time.Now().UTC(), Problem: problem, Agents: r.finder.agents(ctx, Config{})})
}

func (r *Runner) offer(ctx context.Context, conf Config) *prosav1.Machine {
	if time.Since(r.foldersAt) > time.Minute || !slices.Equal(conf.Folders, r.foldersOf) {
		r.folders, r.foldersOf, r.foldersAt = findFolders(ctx, conf.Folders), conf.Folders, time.Now()
	}
	return &prosav1.Machine{
		Version: buildinfo.Version, Os: runtime.GOOS, Agents: r.finder.agents(ctx, conf), Folders: r.folders,
		MaxFreedom: conf.Freedom, MaxRunning: int32(conf.MaxRunning), //nolint:gosec // a small number of the owner
		MaxCostRun: conf.MaxCostRun, MaxCostDay: conf.MaxCostDay, AcceptDevices: conf.FromDevices,
	}
}

var runID = regexp.MustCompile(`^[a-z0-9]{6,40}$`)

// take puts an order on the disk and gets it going. It reports whether the
// server can forget it.
func (r *Runner) take(ctx context.Context, o *prosav1.RunOrder) bool {
	if o.Run == nil && o.Card != nil {
		switch o.Kind {
		case runs.OrderKeep, runs.OrderBranch, runs.OrderDiscard:
			if _, err := cardName(o.Card.Card); err != nil {
				return true
			}
			c, err := r.card(o.Card.Card)
			if err != nil { // the server keeps the order until this machine can read it
				r.Log.Error("a decision about a card has to wait", "card", o.Card.Card, "err", err)
				return false
			}
			return c.settle(ctx, o.Kind, o.Onto, o.AskedBy, o.Key)
		}
		return true
	}
	if o.Run == nil || !runID.MatchString(o.Run.Id) {
		return true
	}
	r.mu.Lock()
	t := r.tasks[o.Run.Id]
	r.mu.Unlock()
	if t == nil {
		rec := &record{Run: &runJSON{o.Run}, Synced: true, Reported: true}
		if records, err := r.disk.load(); err == nil {
			if i := slices.IndexFunc(records, func(x *record) bool { return x.Run.Id == o.Run.Id }); i >= 0 {
				rec = records[i]
			}
		}
		t = r.task(rec)
	}
	switch o.Kind {
	case runs.OrderStart:
		return r.start(ctx, t, o)
	case runs.OrderAnswer:
		t.answer(o.Answer)
	case runs.OrderStop:
		t.stop(ctx, o.Run, o.AskedBy)
	case runs.OrderKeep, runs.OrderBranch, runs.OrderDiscard:
		return t.settle(ctx, o.Kind, o.Onto, o.AskedBy, o.Key)
	}
	return true
}

func (r *Runner) start(ctx context.Context, t *task, o *prosav1.RunOrder) bool {
	m := o.Message
	if m == nil || m.Id == 0 || t.hasStarted(m.Id) {
		return true
	}
	r.room.Lock()
	defer r.room.Unlock()
	if r.busy() >= r.config().MaxRunning {
		return false
	}
	var c *card
	if o.Run.Card != "" {
		var err error
		if c, err = r.card(o.Run.Card); err != nil {
			r.Log.Error("an order for a card that cannot be", "err", err)
		} else if !c.enter(o.Run.Id, m.Freedom != runs.Look) {
			return false // somebody else writes there
		}
	}
	if !t.begin(o) {
		if c != nil {
			c.out(o.Run.Id)
		}
		return false // the message before it is still being put away
	}
	t.card = c
	r.wait.Go(func() { t.work(ctx, o) })
	return true
}

// busy counts the agents at work. One that waits for an answer costs nothing.
func (r *Runner) busy() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, t := range r.tasks {
		if t.isBusy() {
			n++
		}
	}
	return n
}

// resume lets an agent that waited go on, when there is room for it.
func (r *Runner) resume(t *task) bool {
	r.room.Lock()
	defer r.room.Unlock()
	if r.busy() >= r.config().MaxRunning {
		return false
	}
	t.park(false)
	return true
}

// mayChange says whether runs may still change what is in a folder.
func (r *Runner) mayChange(folder string) error {
	conf := r.config()
	if !runs.Within(runs.Edit, conf.Freedom) {
		return errors.New("this machine lets agents only look now, so nothing changes here. To change that, run there: prosa runner on --freedom edit")
	}
	_, err := conf.allowed(folder)
	return err
}

// check compares a start with what this machine allows. The server did the
// same, and is not to be trusted with it.
func (r *Runner) check(run *prosav1.Run, freedom string) (dir string, limit float64, err error) {
	conf := r.config()
	k, known := kindOf(run.Agent)
	switch {
	case !known || !conf.allowsAgent(run.Agent):
		return "", 0, fmt.Errorf("this machine does not allow the agent %s", run.Agent)
	case !runs.Within(freedom, conf.Freedom):
		return "", 0, fmt.Errorf("this machine allows no more freedom than %q. To change that, run there: prosa runner on --freedom %s", conf.Freedom, freedom)
	case run.Effort != "" && !slices.Contains(k.efforts, run.Effort):
		return "", 0, fmt.Errorf("%s has no effort called %q", k.label, run.Effort)
	case !runs.ValidModel(run.Model):
		return "", 0, errors.New("this does not look like the name of a model")
	}
	if dir, err = conf.allowed(run.Folder); err != nil {
		return "", 0, err
	}
	limit = run.LimitUsd
	if conf.MaxCostRun > 0 && !(limit > 0 && limit <= conf.MaxCostRun) { // also what is no number
		limit = conf.MaxCostRun
	}
	if day := conf.MaxCostDay; day > 0 && r.disk.spentToday() >= day {
		return "", 0, fmt.Errorf("this machine has spent its $%.2f for today. To change that, run there: prosa runner on --day-limit <dollars>", day)
	}
	return dir, limit, nil
}
