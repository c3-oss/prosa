package runner

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/runs"
)

// task is a run that this machine works on, or has worked on.
type task struct {
	r    *Runner
	card *card // that it works on, which only changes while nothing goes on

	mu      sync.Mutex
	rec     *record
	working bool // something is going on, so nothing new begins
	parked  bool // the agent waits for an answer, or for room to go on with one
	started bool // the agent of this message did, which only work reads and writes
	seq     int64
	dirty   chan struct{}
	halt    chan ending
	answers chan *prosav1.AnswerRunRequest

	changes    []*prosav1.RunChange
	newChanges bool
	liveDone   bool // the text being written is complete, so it is in the file too

	pause   time.Duration // before what could not be sent is tried again
	syncing sync.Mutex
	seenAt  time.Time // of the files at the last import
	seen    int64
}

// ending is why an agent has to stop before it is done.
type ending struct{ state, why string }

func newTask(r *Runner, rec *record) *task {
	return &task{r: r, rec: rec, dirty: make(chan struct{}, 1), halt: make(chan ending, 1), answers: make(chan *prosav1.AnswerRunRequest, 8)}
}

func (t *task) hasStarted(message int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Contains(t.rec.Started, message)
}

func (t *task) isBusy() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.working && !t.parked && t.rec.Run.State == runs.Running
}

func (t *task) park(on bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.parked = on
}

// begin writes down that a message is about to start. After this it never
// starts again, whatever happens.
func (t *task) begin(o *prosav1.RunOrder) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.working {
		return false
	}
	had, now := t.rec.Run.Run, proto.Clone(o.Run).(*prosav1.Run)
	if len(t.rec.Started) > 0 { // what happened here is known best here
		now.SessionId, now.Branch, now.Review, now.CostUsd = had.SessionId, had.Branch, had.Review, had.CostUsd
		now.Folder, now.Agent, now.Profile, now.OwnCopy, now.InPlace = had.Folder, had.Agent, had.Profile, had.OwnCopy, had.InPlace
		now.FilesChanged, now.LinesAdded, now.LinesRemoved = had.FilesChanged, had.LinesAdded, had.LinesRemoved
	}
	now.State, now.Activity, now.Error, now.Question, now.LiveText = runs.Running, "Getting ready", "", nil, ""
	t.rec.Run = &runJSON{now}
	t.rec.Message, t.rec.Started = o.Message.Id, append(t.rec.Started, o.Message.Id)
	t.rec.Synced, t.rec.Reported, t.rec.Rules, t.rec.Process = false, false, nil, process{}
	t.rec.TurnsBefore, t.rec.LastWords = new(int64(-1)), ""
	if err := t.r.disk.save(t.rec); err != nil {
		t.r.Log.Error("cannot write what is about to start, so it does not", "run", now.Id, "err", err)
		t.rec.Started = t.rec.Started[:len(t.rec.Started)-1]
		return false
	}
	for len(t.halt) > 0 {
		<-t.halt
	}
	for len(t.answers) > 0 {
		<-t.answers
	}
	t.working, t.parked = true, false
	return true
}

// set changes the run and tells the server soon.
func (t *task) set(fn func(run *prosav1.Run)) {
	t.mu.Lock()
	fn(t.rec.Run.Run)
	t.mu.Unlock()
	t.tell()
}

func (t *task) tell() {
	select {
	case t.dirty <- struct{}{}:
	default:
	}
}

func (t *task) save() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.r.disk.save(t.rec); err != nil {
		t.r.Log.Error("cannot write the record of a run", "run", t.rec.Run.Id, "err", err)
	}
}

// report tells the server how the run stands. What the card changed comes
// first, because the server decides where the card goes when a run ends.
func (t *task) report(ctx context.Context) error {
	if t.card != nil {
		if err := t.card.report(ctx); err != nil {
			return err
		}
	}
	t.mu.Lock()
	t.seq = max(t.seq+1, time.Now().UnixNano())
	req := &prosav1.ReportRequest{
		Run: proto.Clone(t.rec.Run.Run).(*prosav1.Run), MessageId: t.rec.Message, Seq: t.seq,
		MessageCostUsd: max(0, t.rec.Run.CostUsd-t.rec.AtStart), HasChanges: t.newChanges, Changes: t.changes,
		TurnsBefore: t.rec.TurnsBefore, LastWords: t.rec.LastWords,
	}
	req.Run.Unsent = runs.Ended(req.Run.State) && !t.rec.Synced
	if folder := t.rec.Run.Folder; !t.r.config().open(folder) {
		// What was said and changed there stays here, in case it is opened again.
		req.HasChanges, req.Changes, req.LastWords = false, nil, ""
		req.Run.LiveText, req.Run.Question, req.Run.Activity = "", nil, ""
		if req.Run.Error != "" { // an agent may have written it
			req.Run.Error = closed(folder)
		}
	} else {
		t.newChanges = false
	}
	t.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_, err := t.r.Client.Report(ctx, connect.NewRequest(req))
	if err != nil && req.HasChanges {
		t.mu.Lock()
		t.newChanges = true
		t.mu.Unlock()
	}
	return err
}

// reporting sends reports while something is going on, and the last one when
// end is called. end returns when the server has it, or will not soon.
func (t *task) reporting(ctx context.Context) (end func()) {
	var (
		stop = make(chan struct{})
		done = make(chan struct{})
	)
	go func() {
		defer close(done)
		pause := 400 * time.Millisecond
		for {
			select {
			case <-stop:
				return
			case <-t.dirty:
			}
			if err := t.report(ctx); err != nil {
				pause = min(pause*2, 15*time.Second)
				t.tell()
			} else {
				pause = 400 * time.Millisecond
			}
			select {
			case <-time.After(pause):
			case <-stop:
				return
			}
		}
	}()
	return func() {
		close(stop)
		<-done
		ctx := context.WithoutCancel(ctx)
		for try := range 4 {
			if t.report(ctx) == nil {
				t.mu.Lock()
				t.rec.Reported = true
				t.mu.Unlock()
				return
			}
			time.Sleep(time.Duration(try) * time.Second)
		}
	}
}

// finish puts the run away. What could not be sent is tried again, soon at
// first.
func (t *task) finish(ctx context.Context) {
	t.save()
	t.mu.Lock()
	t.working = false
	open := !t.rec.Synced || !t.rec.Reported
	t.pause = min(max(time.Second, 2*t.pause), time.Minute)
	if !open {
		t.pause = 0
	}
	pause := t.pause
	t.mu.Unlock()
	if open && ctx.Err() == nil {
		t.r.wait.Go(func() {
			sleep(ctx, pause)
			if ctx.Err() == nil {
				t.recover(ctx)
			}
		})
	}
}

// recover brings the server up to date with a run that nobody works on, and
// ends what an earlier runner left behind.
func (t *task) recover(ctx context.Context) {
	t.mu.Lock()
	if t.working {
		t.mu.Unlock()
		return
	}
	t.working = true
	run := t.rec.Run.Run
	left, order, work := t.rec.Process, t.rec.Order, t.rec.Work
	pid := t.r.disk.path("runs", run.Id+".pid")
	if p, ok := readProcess(pid); ok && left.Pid == 0 { // it stopped before it wrote down who that was
		left = p
	}
	cut := !runs.Ended(run.State)
	if cut {
		run.State, run.Activity, run.Question, run.LiveText = runs.Interrupted, "", nil, ""
		run.Error = "The runner on this machine stopped in the middle. What was said is saved, and you can go on from here."
	}
	t.mu.Unlock()
	ours := left.endOrphan()
	_ = os.Remove(pid)
	end := t.reporting(ctx)
	t.sync(ctx)
	if t.card != nil && cut && t.card.writes(run.Id) {
		_ = t.card.leave(context.WithoutCancel(ctx), run, true) // it is in the log
	}
	// In the folder itself, somebody else may have changed something since. After a
	// decision that was cut off, the changes may be where they belong already.
	if cut || work.Copy != "" && order == "" {
		_ = t.look(ctx) // it is in the log
	}
	if cut {
		if ours { // or else the last words may be of somebody else
			t.touch()
		}
		_ = t.tidy(ctx) // the next message or decision says it
	}
	end()
	t.finish(ctx)
	if order != "" {
		t.settle(ctx, order, "", "", "")
	}
}

// sync brings what the agent wrote into prosa: the same files, the same
// import and the same session as any other sync.
func (t *task) sync(ctx context.Context) {
	t.syncing.Lock()
	defer t.syncing.Unlock()
	t.mu.Lock()
	if !t.rec.Measured { // it was refused before it began, so its session is not ours to send
		t.rec.Synced = true
		t.mu.Unlock()
		return
	}
	t.mu.Unlock()
	files := t.files()
	if len(files) == 0 {
		t.mu.Lock()
		t.rec.Synced = t.rec.Synced || !t.rec.Found // a file that is gone may come back
		t.mu.Unlock()
		return
	}
	t.seenAt, t.seen = touched(files)
	t.mu.Lock()
	t.rec.Found = true
	run := t.rec.Run.Run
	agent, profile, live, complete := run.Agent, run.Profile, run.LiveText, t.liveDone
	t.mu.Unlock()
	// In a folder that was closed since then, only the spending is counted.
	conf, unread := LoadConfig()
	closed := unread != nil || !conf.open(t.folder())
	got, err := t.r.Import(ctx, agent, profile, files, !closed)
	if err != nil {
		t.r.Log.Warn("a conversation was not saved, trying again", "run", run.Id, "err", err)
	}
	t.mu.Lock()
	t.rec.Synced = err == nil && (got.Sent || closed && unread == nil)
	if err == nil {
		if total := max(0, got.Cost-t.rec.Before); total > run.CostUsd {
			t.r.money.Lock()
			t.r.disk.spend(total - run.CostUsd)
			t.r.money.Unlock()
			run.CostUsd = total
		}
	}
	// The transcript has this text now.
	if t.rec.Synced && complete && run.LiveText == live {
		run.LiveText = ""
	}
	t.mu.Unlock()
	t.tell()
}

// touch notes when the conversation was written to last, so that the writing of
// somebody else can be told apart.
func (t *task) touch() {
	t.mu.Lock()
	defer t.mu.Unlock()
	run := t.rec.Run.Run
	k, _ := kindOf(run.Agent)
	if home, _, err := k.home(run.Profile); err == nil && run.SessionId != "" {
		t.rec.Touched, _ = touched(k.files(home, run.SessionId))
	}
}

func (t *task) files() []string {
	t.mu.Lock()
	run, ids := t.rec.Run.Run, slices.Clone(t.rec.Children)
	t.mu.Unlock()
	k, _ := kindOf(run.Agent)
	home, _, err := k.home(run.Profile)
	if err != nil || run.SessionId == "" {
		return nil
	}
	out := k.files(home, run.SessionId)
	for _, id := range ids {
		out = append(out, k.files(home, id)...)
	}
	return out
}

func closed(folder string) string {
	return fmt.Sprintf("%s is not open to prosa on this machine any more. To change that, run there: prosa runner allow %s", folder, folder)
}

func (t *task) folder() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rec.Run.Folder
}

// grown says whether the agent wrote something since the last import.
func (t *task) grown() bool {
	files := t.files()
	if len(files) == 0 {
		return false
	}
	at, size := touched(files)
	t.syncing.Lock()
	defer t.syncing.Unlock()
	return !at.Equal(t.seenAt) || size != t.seen
}

// look finds out what the run changed.
func (t *task) look(ctx context.Context) error {
	if t.card != nil {
		if t.card.writes(t.rec.Run.Id) {
			return t.card.look(ctx)
		}
		return nil
	}
	t.mu.Lock()
	work, folder := t.rec.Work, t.rec.Run.Folder
	t.mu.Unlock()
	if work.Base == "" || !t.r.config().open(folder) {
		return nil
	}
	if _, err := os.Stat(work.Dir); err != nil {
		return nil //nolint:nilerr // the copy is gone, so there is nothing to tell
	}
	found, err := work.changes(ctx)
	if err != nil {
		t.r.Log.Warn("cannot tell what changed", "err", err)
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	run := t.rec.Run.Run
	run.FilesChanged, run.LinesAdded, run.LinesRemoved = count(found)
	if work.Copy != "" {
		run.Review = ""
		if len(found) > 0 {
			run.Review = runs.ReviewOpen
		}
	}
	t.changes, t.newChanges = found, true
	return nil
}

func (t *task) answer(a *prosav1.AnswerRunRequest) {
	if a == nil {
		return
	}
	select {
	case t.answers <- a:
	default:
	}
}

// stop ends the agent. A run that this machine does not work on is only
// reported again, or marked when it never began.
func (t *task) stop(ctx context.Context, asked *prosav1.Run, by string) {
	t.mu.Lock()
	working := t.working
	t.mu.Unlock()
	t.r.disk.log(Entry{Event: runs.OrderStop, Run: asked.Id, By: by})
	if working {
		select {
		case t.halt <- ending{state: runs.Stopped}:
		default:
		}
		return
	}
	if asked.State == runs.Queued {
		t.set(func(run *prosav1.Run) {
			if !runs.Ended(run.State) {
				run.State, run.Activity, run.Error = runs.Stopped, "", ""
			}
		})
	}
	t.r.wait.Go(func() { t.recover(ctx) })
}

// settle does what the owner decided about the changes. The order comes again
// when this machine stopped before the server heard that it has it.
func (t *task) settle(ctx context.Context, order, onto, by, key string) bool {
	t.mu.Lock()
	if key != "" && t.rec.Decided == key {
		t.mu.Unlock()
		return true
	}
	if t.working {
		t.mu.Unlock()
		return false
	}
	if key != "" { // or else it goes on with what was decided before
		t.rec.Work.Want = onto
	}
	run, work := t.rec.Run.Run, t.rec.Work
	if run.Review != runs.ReviewOpen || work.Copy == "" {
		t.rec.Order = ""
		t.mu.Unlock()
		t.r.wait.Go(func() { t.recover(ctx) })
		return true
	}
	t.working, t.rec.Order, t.rec.Reported, t.rec.Decided = true, order, false, orElse(key, t.rec.Decided)
	run.Error = ""
	title := run.Title
	t.mu.Unlock()
	t.save()
	var refused error
	if !work.Settled { // or else it is done, and only the copy is left
		refused = t.r.mayChange(run.Folder)
	}
	entry := Entry{Event: order, Run: run.Id, By: by, Folder: work.Repo, Text: title}
	if refused != nil {
		entry.Event, entry.Text = "refuse", order+": "+title
	}
	if by != "" || refused != nil {
		t.r.disk.log(entry)
	}
	t.r.wait.Go(func() {
		end := t.reporting(ctx)
		ctx := context.WithoutCancel(ctx)
		review, err := "", refused
		if err == nil {
			review, err = work.settle(ctx, order, title, func(w workspace) error {
				t.mu.Lock()
				defer t.mu.Unlock()
				t.rec.Work = w
				return t.r.disk.save(t.rec)
			})
		}
		if err != nil && review != "" { // what was decided is done
			t.r.Log.Warn("the copy of a run stays", "copy", work.Copy, "err", err)
			err = nil
		}
		t.mu.Lock()
		t.rec.Order, run.Activity = "", ""
		if err != nil {
			run.Error, t.rec.Work = sentence(err), work
			t.rec.Work.Settled, t.rec.Work.Onto, t.rec.Work.At, t.rec.Work.Want = false, "", "", ""
		} else {
			run.Review = review
			t.rec.Work = workspace{}
			if order != runs.OrderBranch {
				run.Branch = ""
			}
		}
		t.mu.Unlock()
		end()
		t.finish(ctx)
	})
	return true
}

func sentence(err error) string {
	s := strings.TrimSpace(err.Error())
	if s == "" {
		return "It did not work, and nobody said why."
	}
	r := []rune(s)
	if len(r) > 600 {
		r = append(r[:600], '…')
	}
	s = strings.ToUpper(string(r[0])) + string(r[1:])
	if !strings.HasSuffix(s, ".") && !strings.HasSuffix(s, "…") {
		s += "."
	}
	return s
}
