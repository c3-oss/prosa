package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/c3-oss/codexcw"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/runs"
)

// patience is how long an agent that has to stop may take over it.
var patience = 5 * time.Second

const (
	lookEvery = 700 * time.Millisecond
	quietFor  = 2 * time.Minute
	maxLive   = 20 << 10
	// inUse is how fresh a session has to be for someone else to be in it.
	inUse = 20 * time.Second
)

// work takes one message from start to end.
func (t *task) work(ctx context.Context, o *prosav1.RunOrder) {
	end := t.reporting(ctx)
	t.tell()
	t.started = false
	how := t.drive(ctx, o)

	t.set(func(run *prosav1.Run) { run.Activity, run.Question = "Saving the conversation", nil })
	last := context.WithoutCancel(ctx)
	last, cancel := context.WithTimeout(last, 2*time.Minute)
	defer cancel()
	t.sync(last)
	if t.started { // otherwise the changes since then are somebody else's
		if err := t.look(last); err != nil && how.state == runs.Done {
			how = failed(err)
		}
	}
	if err := t.tidy(last); err != nil && how.why == "" {
		how.why = sentence(err)
	}
	t.mu.Lock()
	run := t.rec.Run.Run
	run.State, run.Error, run.Activity, run.LiveText = how.state, how.why, "", ""
	t.rec.Process = process{}
	entry := Entry{Event: "end", Run: run.Id, Text: strings.TrimSpace(how.state + " " + how.why)}
	t.mu.Unlock()
	t.save()
	end()
	t.r.disk.log(entry)
	t.finish(ctx)
}

// tidy takes away a copy that has nothing in it to decide about.
func (t *task) tidy(ctx context.Context) error {
	t.mu.Lock()
	work, open := t.rec.Work, t.rec.Run.Review == runs.ReviewOpen
	t.mu.Unlock()
	if work.view() {
		if err := work.remove(ctx, false); err != nil {
			t.r.Log.Warn("a copy that was looked at could not be removed", "copy", work.Copy, "err", err)
			return nil
		}
		t.mu.Lock()
		t.rec.Work = workspace{}
		t.mu.Unlock()
		return nil
	}
	if work.Copy == "" || open {
		return nil
	}
	if found, err := work.changes(ctx); err != nil || len(found) > 0 {
		return nil
	}
	if err := work.nested(ctx); err != nil {
		return err
	}
	// Commits that the agent made and then went away from stay on the branch.
	left := gitLine(ctx, work.Repo, "rev-list", "--max-count=1", work.Branch, "--not", work.Base, "HEAD") != ""
	if err := work.remove(ctx, !left); err != nil {
		t.r.Log.Warn("a copy without changes could not be removed", "copy", work.Copy, "err", err)
		return nil
	}
	t.mu.Lock()
	t.rec.Work = workspace{}
	if left {
		t.rec.Run.Review = runs.ReviewBranched
	} else {
		t.rec.Run.Branch = ""
	}
	t.mu.Unlock()
	return nil
}

func failed(err error) ending { return ending{state: runs.Failed, why: sentence(err)} }

// drive prepares the place, starts the agent and stays with it.
func (t *task) drive(ctx context.Context, o *prosav1.RunOrder) ending {
	t.mu.Lock()
	run := t.rec.Run.Run
	freedom := o.Message.Freedom
	k, known := kindOf(run.Agent)
	t.mu.Unlock()
	entry := Entry{
		Event: "start", Run: run.Id, By: o.Message.AskedBy, Via: o.Message.AskedVia,
		Agent: run.Agent, Folder: run.Folder, Freedom: freedom, Text: o.Message.Body,
	}
	dir, limit, err := t.r.check(run, freedom)
	if err != nil || !known {
		entry.Event = "refuse"
		t.r.disk.log(entry)
		return failed(err)
	}
	t.r.disk.log(entry)
	exe, err := exec.LookPath(k.exe)
	if err != nil {
		return failed(fmt.Errorf("%s is not installed on this machine any more", k.label))
	}
	home, homeEnv, err := k.home(run.Profile)
	if err != nil {
		return failed(err)
	}

	// The conversation to go on with.
	resume, before := false, new(int64(0))
	if run.SessionId != "" {
		files := k.files(home, run.SessionId)
		resume = len(files) > 0
		if !resume && (run.ResumeSessionId != "" || t.rec.Found) {
			return failed(fmt.Errorf("%s does not have this conversation on this machine any more, so it cannot go on with it. Start a new run that knows what was said: open the session and choose Continue", k.label))
		}
		if at, _ := touched(files); resume && at.After(t.rec.Touched) && time.Since(at) < inUse {
			return failed(errors.New("somebody is using this session on that machine right now. Close it there first"))
		}
		if resume {
			got, err := t.r.Import(ctx, run.Agent, run.Profile, files, false)
			if err != nil {
				return failed(fmt.Errorf("the session could not be read: %w", err))
			}
			if _, err := t.r.config().allowed(got.Folder); err != nil && !t.rec.Measured { // somebody else began it
				entry.Event, entry.Text = "refuse", "session "+run.SessionId
				t.r.disk.log(entry)
				return failed(errors.New("this session took place in a folder that is not open to prosa on this machine"))
			}
			if before = &got.Turns; got.Turns < 0 {
				before = nil
			}
			t.mu.Lock()
			// What was spent in it without this run is not of this run.
			t.rec.Before = max(t.rec.Before, got.Cost-run.CostUsd)
			t.mu.Unlock()
		}
	}
	id := run.SessionId
	if !resume {
		id = ""
		if k.name == claude {
			id = uuid.NewString()
		}
	}

	if err := t.place(ctx, dir, freedom); err != nil {
		return failed(err)
	}
	t.mu.Lock()
	t.rec.Measured, t.rec.AtStart, t.rec.TurnsBefore = true, run.CostUsd, before
	run.SessionId = id
	run.LimitUsd = limit
	work := t.rec.Work
	t.mu.Unlock()
	t.save()

	prompt := o.Message.Body
	if o.Context != "" && !resume {
		prompt += "\n\n<earlier-conversation>\n" + strings.ReplaceAll(o.Context, "</earlier-conversation>", "") + "\n</earlier-conversation>"
	}
	notes := ""
	if k.name == claude && freedom != runs.Full {
		notes = projectNotes(work.Dir, orElse(gitLine(ctx, work.Dir, "rev-parse", "--show-toplevel"), work.Dir))
	}
	if k.name == claude && work.Copy != "" && !work.view() {
		notes = strings.TrimSpace(notes + "\n\nYou work in a temporary copy of the project. Files that git ignores are not kept, so put results where git sees them.")
	}
	p := k.planFor(run, freedom, prompt, id, resume, notes)
	return t.stay(ctx, k, p, shim{Exe: exe, Dir: work.Dir, Args: p.args, Env: append(only(homeEnv), gitEnv(freedom)...)}, prompt, freedom)
}

func only(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}

// place makes the copy, or finds the one of an earlier message. An agent that
// only looks needs none.
func (t *task) place(ctx context.Context, dir, freedom string) error {
	t.mu.Lock()
	work, run := t.rec.Work, t.rec.Run.Run
	t.mu.Unlock()
	if work.Base != "" {
		if _, err := os.Stat(work.Dir); err == nil {
			real, err := filepath.EvalSymlinks(work.Dir)
			if err != nil {
				return err
			}
			expected := dir
			if work.Copy != "" {
				relCopy, err := filepath.Rel(t.r.copies, work.Copy)
				if err != nil || relCopy == "." || relCopy == ".." || strings.HasPrefix(relCopy, ".."+string(os.PathSeparator)) {
					return fmt.Errorf("the folder of this run is outside its copy")
				}
				relDir, err := filepath.Rel(work.Copy, work.Dir)
				if err != nil || relDir == ".." || strings.HasPrefix(relDir, ".."+string(os.PathSeparator)) {
					return fmt.Errorf("the folder of this run is outside its copy")
				}
				copyRoot, err := filepath.EvalSymlinks(t.r.copies)
				if err != nil {
					return err
				}
				copy, err := filepath.EvalSymlinks(work.Copy)
				if err != nil {
					return fmt.Errorf("the copy of this run changed its place")
				}
				if copy != filepath.Join(copyRoot, relCopy) {
					return fmt.Errorf("the copy of this run changed its place")
				}
				expected = filepath.Join(copy, relDir)
			}
			if real != expected {
				return fmt.Errorf("the folder of this run changed its place")
			}
			return nil
		}
	}
	if work.view() {
		_ = work.remove(ctx, false)
	}
	if freedom == runs.Look {
		work = workspace{Dir: dir}
		if run.Review == runs.ReviewBranched {
			var err error
			if work, err = openView(ctx, dir, t.r.copies, run.Id, run.Branch); err != nil {
				return err
			}
		}
		t.mu.Lock()
		t.rec.Work = work
		t.mu.Unlock()
		return nil
	}
	// Only its owner can say that a project is worked on in place, and only
	// this machine can tell what is a project.
	t.mu.Lock()
	run.OwnCopy = !run.InPlace && inGit(ctx, dir)
	t.mu.Unlock()
	copies, left := "", ""
	if run.Review == runs.ReviewBranched {
		left = run.Branch
	}
	if run.OwnCopy {
		copies = t.r.copies
		t.set(func(run *prosav1.Run) { run.Activity = "Making a copy of the project" })
	}
	work, err := openWorkspace(ctx, dir, copies, run.Title, run.Id, left)
	if err != nil {
		return err
	}
	t.mu.Lock()
	t.rec.Work, run.Branch, run.Review = work, work.Branch, ""
	run.FilesChanged, run.LinesAdded, run.LinesRemoved = 0, 0, 0
	t.changes, t.newChanges = nil, true
	t.mu.Unlock()
	return nil
}

// stay starts the agent and follows it to its end.
func (t *task) stay(ctx context.Context, k kind, p plan, s shim, prompt, freedom string) ending {
	run := t.rec.Run.Run
	s.Pid, s.Parent = t.r.disk.path("runs", run.Id+".pid"), os.Getpid()
	_ = os.Remove(s.Pid)
	spec := t.r.disk.path("runs", run.Id+".shim.json")
	if err := writeJSON(spec, s); err != nil {
		return failed(err)
	}
	defer func() { _, _ = os.Remove(spec), os.Remove(s.Pid) }()

	var in, theirs *os.File
	if p.talks {
		var err error
		if theirs, in, err = os.Pipe(); err != nil {
			return failed(err)
		}
		defer in.Close()
		p.request.Stdin = theirs
	}
	cw := codexcw.New(codexcw.WithAgent(k.wrap), codexcw.WithExecutable(t.r.Self), codexcw.WithEnv(shimEnv+"="+spec))
	// The agent does not end with ctx by itself: it gets time to end well.
	agent, err := cw.Start(context.WithoutCancel(ctx), p.request)
	if theirs != nil {
		_ = theirs.Close()
	}
	if err != nil {
		return failed(fmt.Errorf("%s did not start: %w", k.label, err))
	}
	t.started = true
	l := &live{t: t, k: k, in: in, dir: s.Dir, freedom: freedom, last: time.Now(), base: "Starting " + k.label}
	defer l.answered(nil)
	if in != nil {
		l.say(map[string]any{"type": "user", "message": map[string]any{
			"role": "user", "content": []map[string]string{{"type": "text", "text": prompt}},
		}})
	}
	l.now(l.base)

	pid := t.identify(s.Pid)
	how := l.follow(ctx, agent, pid)
	pid.end(patience / 2) // what the agent started and left
	if pid.Pid == 0 {
		_ = agent.Cancel()
	}
	for range agent.Events() { //nolint:revive // Wait needs them read
	}
	res, err := agent.Wait()
	t.touch()
	switch {
	case how.state != "":
		return how
	case l.failure != "":
		return ending{state: runs.Failed, why: l.friendly(l.failure)}
	case l.done:
		return ending{state: runs.Done}
	case err != nil:
		var odd *codexcw.DecodeError
		if errors.As(err, &odd) {
			return failed(fmt.Errorf("%s answered with something prosa does not understand, so it was stopped. What it did until then is saved", k.label))
		}
		tail := ""
		if res != nil {
			tail = res.Stderr
		}
		return ending{state: runs.Failed, why: l.friendly(lastLines(tail, err.Error()))}
	}
	return failed(fmt.Errorf("%s ended without an answer", k.label))
}

// identify waits for the number of the agent's process, and keeps it so that
// a later runner can find it.
func (t *task) identify(file string) process {
	for range 100 {
		if p, ok := readProcess(file); ok {
			t.mu.Lock()
			t.rec.Process = p
			t.mu.Unlock()
			t.save()
			return p
		}
		time.Sleep(20 * time.Millisecond)
	}
	return process{}
}

func lastLines(said, otherwise string) string {
	lines := strings.Split(strings.TrimSpace(said), "\n")
	if len(lines) > 4 {
		lines = lines[len(lines)-4:]
	}
	if out := strings.TrimSpace(strings.Join(lines, "\n")); out != "" {
		return out
	}
	return otherwise
}

// live is an agent at work.
type live struct {
	t       *task
	k       kind
	in      *os.File
	dir     string
	freedom string

	asks    []request
	asked   int
	given   *prosav1.AnswerRunRequest // to the first question, and not passed on yet
	last    time.Time                 // of the last sign of life
	base    string                    // what it does, without how long
	done    bool                      // it said that it is done
	closed  bool                      // it gets no more words
	edited  bool
	failure string
}

// request is a question from the agent, with what it takes to answer it.
type request struct {
	id string
	use
	rule rule
	q    *prosav1.RunQuestion
}

// say sends the agent one line.
func (l *live) say(v any) {
	if l.in == nil || l.closed {
		return
	}
	body, err := json.Marshal(v)
	if err != nil {
		return
	}
	// A full pipe means an agent that reads nothing. It should not hold up the
	// rest, so it gets some time and then a deaf ear.
	_ = l.in.SetWriteDeadline(time.Now().Add(20 * time.Second))
	_, _ = l.in.Write(append(body, '\n'))
}

func (l *live) hush() {
	if l.in != nil && !l.closed {
		l.closed = true
		_ = l.in.Close()
	}
}

// now says what the agent does, in a few words.
func (l *live) now(what string) {
	l.base = what
	l.t.set(func(run *prosav1.Run) { run.Activity = clip(what, 160) })
}

func clip(s string, most int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > most {
		return string(r[:most-1]) + "…"
	}
	return s
}

// follow reads what the agent says until it ends or has to end.
func (l *live) follow(ctx context.Context, agent *codexcw.Session, pid process) ending {
	var (
		t      = l.t
		events = agent.Events()
		tick   = time.NewTicker(lookEvery)
		synced = make(chan time.Duration, 1)
		busy   bool
		after  time.Time // no import before this
		how    ending
		giveUp <-chan time.Time
	)
	defer tick.Stop()
	defer func() {
		if busy {
			<-synced
		}
	}()
	stop := func(e ending) {
		if how.state != "" {
			return
		}
		how = e
		l.answered(nil)
		l.now("Stopping")
		giveUp = time.After(patience)
		if l.in != nil {
			l.say(map[string]any{"type": "control_request", "request_id": "stop", "request": map[string]string{"subtype": "interrupt"}})
			l.hush()
		} else {
			pid.signal(syscall.SIGINT)
		}
	}
	quitting := ctx.Done()
	for {
		select {
		case e, open := <-events:
			if !open {
				return how
			}
			if how.state != "" {
				continue
			}
			if e.Type == "control_request" {
				if why := l.stopReason(); why != "" {
					stop(ending{state: runs.Stopped, why: why})
					continue
				}
			}
			l.hear(e)
			if l.done && giveUp == nil {
				giveUp = time.After(30 * time.Second)
			}
		case a := <-t.answers:
			if how.state != "" {
				continue
			}
			if len(l.asks) > 0 && l.given == nil && l.asks[0].q.Id == a.QuestionId {
				if why := l.stopReason(); why != "" {
					stop(ending{state: runs.Stopped, why: why})
					continue
				}
				l.given = a
				l.show()
				l.deliver()
			}
		case e := <-t.halt:
			stop(e)
		case <-quitting:
			quitting = nil
			stop(ending{state: runs.Interrupted, why: "The runner on this machine was turned off. What was said is saved, and you can go on from here."})
		case <-giveUp:
			pid.end(patience)
			if pid.Pid == 0 {
				_ = agent.Cancel()
			}
			giveUp = nil
		case took := <-synced:
			busy = false
			after = time.Now().Add(max(time.Second, 3*took))
			if why := l.stopReason(); why != "" {
				stop(ending{state: runs.Stopped, why: why})
			}
		case <-tick.C:
			if how.state != "" {
				continue
			}
			if why := l.stopReason(); why != "" {
				stop(ending{state: runs.Stopped, why: why})
				continue
			}
			l.deliver()
			l.quiet()
			if busy || time.Now().Before(after) || !t.grown() {
				continue
			}
			busy = true
			edited := l.edited
			l.edited = false
			go func() {
				at := time.Now()
				t.sync(context.WithoutCancel(ctx))
				if edited {
					_ = t.look(context.WithoutCancel(ctx)) // the end looks again
					t.tell()
				}
				synced <- time.Since(at)
			}()
		}
	}
}

func (l *live) quiet() {
	since := time.Since(l.last)
	if since < quietFor || len(l.asks) > 0 {
		return
	}
	text := fmt.Sprintf("%s · quiet for %d min", l.base, int(since.Minutes()))
	l.t.mu.Lock()
	same := l.t.rec.Run.Activity == text
	l.t.rec.Run.Activity = text
	l.t.mu.Unlock()
	if !same {
		l.t.tell()
	}
}

// stopReason reads the owner's current limits, including changes made while
// the agent is at work or a question waits for an answer.
func (l *live) stopReason() string {
	l.t.mu.Lock()
	run := proto.Clone(l.t.rec.Run.Run).(*prosav1.Run)
	cost := run.CostUsd - l.t.rec.AtStart
	l.t.mu.Unlock()
	_, limit, err := l.t.r.check(run, l.freedom)
	if err != nil {
		return "Stopped. " + sentence(err)
	}
	if limit > 0 && cost >= limit {
		return fmt.Sprintf("Stopped at its limit of $%.2f. Reply to let it go on for as much again.", limit)
	}
	return ""
}

// hear turns an event into what the page shows. The transcript is not made
// from it.
func (l *live) hear(e codexcw.Event) {
	l.last = time.Now()
	t := l.t
	if id := e.ThreadID; id != "" && e.ParentToolUseID == "" && sessionID.MatchString(id) {
		t.mu.Lock()
		// Without Found, a file that cannot be found later would look like one
		// that never was.
		news := t.rec.Run.SessionId == "" || !t.rec.Found
		if t.rec.Run.SessionId == "" {
			t.rec.Run.SessionId = id
		}
		t.rec.Found = true
		t.mu.Unlock()
		if news {
			t.save()
			t.tell()
		}
	}
	switch e.Type {
	case codexcw.EventTurnStarted:
		l.now("Thinking")
	case codexcw.EventTurnCompleted:
		l.done = true
		l.hush()
	case codexcw.EventTurnFailed:
		l.failure = e.TurnFailed.Error.Message
		l.hush()
	case codexcw.EventError:
		if e.Error != nil {
			l.now(clip(e.Error.Message, 120)) // Codex says here that it tries again
		}
	case codexcw.EventItemStarted:
		if e.ItemStarted != nil {
			l.now(l.doing(e.ItemStarted.Item))
		}
	case codexcw.EventItemCompleted:
		if e.ItemCompleted != nil {
			l.completed(e, e.ItemCompleted.Item)
		}
	case "control_request":
		l.question(e.Raw)
	case "control_cancel_request":
		var c struct {
			ID string `json:"request_id"`
		}
		_ = json.Unmarshal(e.Raw, &c)
		l.asks = slices.DeleteFunc(l.asks, func(a request) bool { return a.id == c.ID })
		l.show()
	case "system":
		var s struct{ Subtype string }
		if json.Unmarshal(e.Raw, &s) == nil && s.Subtype == "api_retry" {
			l.now("The service is busy, trying again")
		}
	}
	if e.Delta != nil && e.ParentToolUseID == "" {
		l.writing(*e.Delta)
	}
}

func (l *live) writing(d codexcw.StreamDelta) {
	switch d.Kind {
	case "thinking_delta":
		if l.base != "Thinking" {
			l.now("Thinking")
		}
	case "text_delta":
		l.t.set(func(run *prosav1.Run) {
			if l.t.liveDone {
				run.LiveText, l.t.liveDone = "", false
			}
			run.LiveText += strings.ReplaceAll(d.Text, "\x00", "")
			if len(run.LiveText) > maxLive {
				run.LiveText = strings.ToValidUTF8(run.LiveText[len(run.LiveText)-maxLive:], "")
			}
			run.Activity = "Writing"
		})
		l.base = "Writing"
	}
}

func (l *live) completed(e codexcw.Event, item codexcw.Item) {
	switch item.Type {
	case codexcw.ItemAgentMessage:
		if e.ParentToolUseID == "" {
			l.t.mu.Lock()
			l.t.liveDone = true
			l.t.mu.Unlock()
		}
	case codexcw.ItemFileChange, codexcw.ItemCommandExecution:
		l.edited = true
		l.now("Thinking")
	case codexcw.ItemCollabToolCall:
		l.t.mu.Lock()
		for _, id := range item.ReceiverThreadIDs {
			if sessionID.MatchString(id) && !slices.Contains(l.t.rec.Children, id) {
				l.t.rec.Children = append(l.t.rec.Children, id)
			}
		}
		l.t.mu.Unlock()
	}
}

// doing says in a few words what a tool does.
func (l *live) doing(item codexcw.Item) string {
	var b struct {
		Name  string
		Input struct {
			File        string `json:"file_path"`
			Pattern     string
			Description string
			Query       string
			URL         string `json:"url"`
		}
	}
	_ = json.Unmarshal(item.Raw, &b)
	switch item.Type {
	case codexcw.ItemCommandExecution:
		return "Running " + item.Command
	case codexcw.ItemFileChange:
		if len(item.Changes) > 0 {
			return "Changing " + l.short(item.Changes[0].Path)
		}
		return "Changing files"
	case codexcw.ItemWebSearch:
		return strings.TrimSpace("Searching the web " + b.Input.Query)
	case codexcw.ItemCollabToolCall:
		return strings.TrimSpace("Asking a helper agent: " + b.Input.Description)
	case codexcw.ItemPlanUpdate, codexcw.ItemTodoList:
		return "Planning"
	case codexcw.ItemReasoning:
		return "Thinking"
	case codexcw.ItemAgentMessage:
		return "Writing"
	}
	switch b.Name {
	case "Read":
		return "Reading " + l.short(b.Input.File)
	case "Grep", "Glob":
		return "Searching for " + b.Input.Pattern
	case "WebFetch":
		return "Reading " + b.Input.URL
	case "":
		return "Working"
	}
	return "Using " + b.Name
}

func (l *live) short(path string) string {
	if rel, err := filepath.Rel(l.dir, path); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return path
}

// friendly turns what an agent says when it fails into what to do about it.
func (l *live) friendly(said string) string {
	low := strings.ToLower(said)
	for _, sign := range []string{"/login", "not logged in", "authentication", "unauthorized", "401", "oauth", "api key"} {
		if strings.Contains(low, sign) {
			l.t.r.finder.forget()
			return fmt.Sprintf("%s is not signed in on this machine. Run there: %s. Then reply here to go on.", l.k.label, l.k.signIn)
		}
	}
	return sentence(errors.New(said))
}
