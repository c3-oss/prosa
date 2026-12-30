package runner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/runner/fakeagent"
	"github.com/c3-oss/prosa/internal/runs"
)

func TestMain(m *testing.M) {
	BecomeAgent()
	fakeagent.Main()
	patience = 500 * time.Millisecond
	os.Exit(m.Run())
}

// server plays the server: it hands out what tests put in and keeps the
// reports.
type server struct {
	mu      sync.Mutex
	orders  []*prosav1.RunOrder
	last    map[string]*prosav1.ReportRequest
	states  map[string][]string
	live    []string
	away    bool
	machine *prosav1.Machine
}

func (s *server) Poll(ctx context.Context, req *connect.Request[prosav1.PollRequest]) (*connect.Response[prosav1.PollResponse], error) {
	for range 20 {
		s.mu.Lock()
		if s.away {
			s.mu.Unlock()
			return nil, connect.NewError(connect.CodeUnavailable, errors.New("away"))
		}
		s.machine = req.Msg.Machine
		s.orders = slices.DeleteFunc(s.orders, func(o *prosav1.RunOrder) bool { return slices.Contains(req.Msg.DoneKeys, o.Key) })
		out := slices.Clone(s.orders)
		s.mu.Unlock()
		if len(out) > 0 {
			return connect.NewResponse(&prosav1.PollResponse{Orders: out}), nil
		}
		select {
		case <-time.After(20 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return connect.NewResponse(&prosav1.PollResponse{}), nil
}

func (s *server) Report(_ context.Context, req *connect.Request[prosav1.ReportRequest]) (*connect.Response[prosav1.ReportResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.away {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("away"))
	}
	r := req.Msg.Run
	if had := s.last[r.Id]; had == nil || had.Seq < req.Msg.Seq {
		if had != nil && !req.Msg.HasChanges {
			req.Msg.Changes = had.Changes
		}
		s.last[r.Id] = req.Msg
		if st := s.states[r.Id]; len(st) == 0 || st[len(st)-1] != r.State {
			s.states[r.Id] = append(st, r.State)
		}
		if r.LiveText != "" {
			s.live = append(s.live, r.LiveText)
		}
	}
	return connect.NewResponse(&prosav1.ReportResponse{}), nil
}

type lab struct {
	sent    []string // the conversations that went to the server
	from    string   // where every conversation says it takes place
	t       *testing.T
	s       *server
	repo    string
	home    string
	stop    func()
	mu      sync.Mutex
	offline bool
	next    int64
}

func newLab(t *testing.T, change func(*Config)) *lab {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	l := &lab{t: t, s: &server{last: map[string]*prosav1.ReportRequest{}, states: map[string][]string{}}, repo: filepath.Join(root, "code", "shop"), home: root}
	for _, dir := range []string{"bin", "claude", "code/shop", "code/notes", "outside"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, dir), 0o700))
	}
	require.NoError(t, fakeagent.Install(filepath.Join(root, "bin")))
	t.Setenv("PATH", filepath.Join(root, "bin")+":/usr/bin:/bin")
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, "claude"))
	t.Setenv("PROSA_HOME", filepath.Join(root, "prosa"))
	t.Setenv("PROSA_CONFIG_HOME", filepath.Join(root, "conf"))
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GORACE", "atexit_sleep_ms=0") // the fake agent is this binary too
	l.git("init", "-q", "-b", "main")
	l.git("config", "user.email", "marlow@example.com")
	l.git("config", "user.name", "Marlow")
	l.write("a.txt", "one\n")
	l.git("add", ".")
	l.git("commit", "-qm", "first")
	c := DefaultConfig()
	c.Folders, c.Freedom = []string{filepath.Join(root, "code")}, runs.Edit
	if change != nil {
		change(&c)
	}
	require.NoError(t, c.Save())
	l.start()
	t.Cleanup(func() { l.stop() })
	return l
}

func (l *lab) write(name, text string) {
	require.NoError(l.t, os.WriteFile(filepath.Join(l.repo, name), []byte(text), 0o600))
}

func (l *lab) git(args ...string) string {
	l.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", l.repo}, args...)...).CombinedOutput()
	require.NoError(l.t, err, string(out))
	return strings.TrimSpace(string(out))
}

// transcript reads the messages in a session file, as an import would.
func transcript(files []string) (texts []string) {
	for _, f := range files {
		body, _ := os.ReadFile(f)
		for line := range strings.Lines(string(body)) {
			var m struct {
				Message struct{ Content any }
			}
			if json.Unmarshal([]byte(line), &m) != nil {
				continue
			}
			switch c := m.Message.Content.(type) {
			case string:
				texts = append(texts, c)
			case []any:
				texts = append(texts, c[0].(map[string]any)["text"].(string))
			}
		}
	}
	return texts
}

func (l *lab) start() {
	self, err := os.Executable()
	require.NoError(l.t, err)
	r, err := New(Options{Client: l.s, Self: self, Import: func(_ context.Context, _, _ string, files []string, send bool) (Conversation, error) {
		l.mu.Lock()
		defer l.mu.Unlock()
		if send {
			l.sent = append(l.sent, files...)
		}
		// Every message of the agent costs a dollar.
		said := len(transcript(files))
		return Conversation{Cost: float64(max(0, said-1)), Sent: !l.offline, Folder: orElse(l.from, l.repo), Turns: int64(said)}, nil
	}})
	require.NoError(l.t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	l.stop = sync.OnceFunc(func() { cancel(); require.NoError(l.t, <-done) })
}

func (l *lab) ask(id, freedom, prompt string, change func(*prosav1.RunOrder)) {
	l.next++
	o := &prosav1.RunOrder{
		Key: "m" + strconv.FormatInt(l.next, 10), Kind: runs.OrderStart, AskedBy: "Marlow",
		Run:     &prosav1.Run{Id: id, Title: "Do it", Agent: claude, Folder: l.repo, Freedom: freedom, OwnCopy: true},
		Message: &prosav1.RunMessage{Id: l.next, Body: prompt, Freedom: freedom, AskedBy: "Marlow", AskedVia: "panel"},
	}
	if change != nil {
		change(o)
	}
	l.s.mu.Lock()
	l.s.orders = append(l.s.orders, o)
	l.s.mu.Unlock()
}

func (l *lab) order(id, kind string, answer *prosav1.AnswerRunRequest) {
	l.send(id, &prosav1.RunOrder{Kind: kind, Answer: answer})
}

func (l *lab) orderOnto(id, branch string) {
	l.send(id, &prosav1.RunOrder{Kind: runs.OrderKeep, Onto: branch})
}

func (l *lab) send(id string, o *prosav1.RunOrder) {
	l.next++
	l.s.mu.Lock()
	o.Key, o.AskedBy, o.Run = "o"+strconv.FormatInt(l.next, 10), "Marlow", proto.Clone(l.s.last[id].Run).(*prosav1.Run)
	l.s.orders = append(l.s.orders, o)
	l.s.mu.Unlock()
}

func (l *lab) wait(id string, want func(*prosav1.ReportRequest) bool) *prosav1.ReportRequest {
	l.t.Helper()
	var got *prosav1.ReportRequest
	require.Eventually(l.t, func() bool {
		l.s.mu.Lock()
		defer l.s.mu.Unlock()
		got = l.s.last[id]
		return got != nil && want(got)
	}, 20*time.Second, 20*time.Millisecond, "last: %v", got)
	return got
}

func in(state string) func(*prosav1.ReportRequest) bool {
	return func(r *prosav1.ReportRequest) bool { return r.Run.State == state }
}

func (l *lab) conversation(run *prosav1.Run) []string {
	k, _ := kindOf(claude)
	return transcript(k.files(filepath.Join(l.home, "claude"), run.SessionId))
}

func TestARunFromStartToEndAndOn(t *testing.T) {
	t.Setenv("PROSA_SECRET", "x")
	l := newLab(t, nil)
	l.ask("run0000001", runs.Edit, "slowly "+strings.Repeat("here it comes ", 8)+"\nwrite b.txt two\nsay done", nil)
	got := l.wait("run0000001", in(runs.Done)).Run
	require.InDelta(t, 2, got.CostUsd, 0)
	require.Equal(t, runs.ReviewOpen, got.Review)
	require.Equal(t, int32(1), got.FilesChanged)
	require.Equal(t, "+two\n", l.s.last[got.Id].Changes[0].Patch[strings.Index(l.s.last[got.Id].Changes[0].Patch, "+two"):])
	require.NotEmpty(t, l.s.live, "the text can be read while it is written")
	require.Equal(t, new(int64(0)), l.s.last[got.Id].TurnsBefore, "a new session has nothing before it")
	require.Empty(t, got.LiveText)
	require.NoFileExists(t, filepath.Join(l.repo, "b.txt"), "the project is as it was")

	l.ask("run0000001", runs.Edit, "say more", nil)
	again := l.wait("run0000001", func(r *prosav1.ReportRequest) bool { return r.MessageId == 2 && r.Run.State == runs.Done })
	require.Equal(t, got.SessionId, again.Run.SessionId)
	require.InDelta(t, 4, again.Run.CostUsd, 0)
	require.InDelta(t, 2, again.MessageCostUsd, 0)
	require.Len(t, l.conversation(again.Run), 5, "one session has it all")
	require.Equal(t, new(int64(3)), again.TurnsBefore)

	l.order(got.Id, runs.OrderKeep, nil)
	kept := l.wait(got.Id, func(r *prosav1.ReportRequest) bool { return r.Run.Review == runs.ReviewKept }).Run
	require.Empty(t, kept.Error)
	require.FileExists(t, filepath.Join(l.repo, "b.txt"))
	require.Equal(t, "Do it", l.git("log", "-1", "--format=%s"))
	require.Equal(t, "* main", l.git("branch"))
	copies, _ := os.ReadDir(filepath.Join(l.home, "prosa", "worktrees"))
	require.Empty(t, copies)
}

func TestTheMachineRefusesWhatItDoesNotAllow(t *testing.T) {
	l := newLab(t, func(c *Config) { c.MaxCostRun = 0 })
	require.NoError(t, os.Symlink(filepath.Join(l.home, "outside"), filepath.Join(l.home, "code", "link")))
	for id, change := range map[string]func(*prosav1.RunOrder){
		"outside1": func(o *prosav1.RunOrder) { o.Run.Folder = filepath.Join(l.home, "outside") },
		"bylink01": func(o *prosav1.RunOrder) { o.Run.Folder = filepath.Join(l.home, "code", "link") },
		"bydots01": func(o *prosav1.RunOrder) { o.Run.Folder = l.home + "/code/../outside" },
		"toofree1": func(o *prosav1.RunOrder) { o.Message.Freedom = runs.Full },
		"freeword": func(o *prosav1.RunOrder) { o.Message.Freedom = "everything" },
		"noagent1": func(o *prosav1.RunOrder) { o.Run.Agent = "sh" },
		"flagmod1": func(o *prosav1.RunOrder) { o.Run.Model = "--settings=/tmp/x" },
		"effort01": func(o *prosav1.RunOrder) { o.Run.Effort = "--x" },
	} {
		l.ask(id, runs.Look, "write "+l.home+"/ran x", change)
		got := l.wait(id, in(runs.Failed)).Run
		require.NotEmpty(t, got.Error, id)
		require.Empty(t, got.SessionId, id)
		require.Equal(t, new(int64(-1)), l.s.last[id].TurnsBefore, "the agent never got it")
	}
	require.NoFileExists(t, filepath.Join(l.home, "ran"))
	entries, err := ReadLog(filepath.Join(l.home, "prosa", "runner"), 100)
	require.NoError(t, err)
	require.True(t, slices.ContainsFunc(entries, func(e Entry) bool { return e.Event == "refuse" && e.By == "Marlow" }))
}

func TestLookingAtTheStatusStopsNoRunner(t *testing.T) {
	l := newLab(t, nil)
	l.stop()
	lock, err := lockFile(filepath.Join(l.home, "prosa", "runner", "lock"))
	require.NoError(t, err)
	time.AfterFunc(300*time.Millisecond, func() { _ = lock.Close() })
	l.start()
	l.ask("locked001", runs.Look, "say hello", nil)
	l.wait("locked001", in(runs.Done))
}

func TestAStartHappensOnce(t *testing.T) {
	l := newLab(t, nil)
	require.Eventually(t, func() bool {
		st, on := ReadStatus(filepath.Join(l.home, "prosa", "runner"))
		found := FindAgents(t.Context(), DefaultConfig(), st, on)
		return on && len(found) == 1 && len(FindAgents(t.Context(), Config{Agents: []string{"codex"}}, st, on)) == 0
	}, 5*time.Second, 20*time.Millisecond, "a terminal shows what the runner found")
	l.ask("once00001", runs.Look, "say hello", nil)
	done := l.wait("once00001", in(runs.Done)).Run
	l.stop()
	// The same order again, as after an answer that got lost.
	l.next = 0
	l.ask("once00001", runs.Look, "say hello", nil)
	l.start()
	require.Eventually(t, func() bool { l.s.mu.Lock(); defer l.s.mu.Unlock(); return len(l.s.orders) == 0 }, 10*time.Second, 20*time.Millisecond)
	require.Len(t, l.conversation(done), 2)
}

func TestPermissionAndRules(t *testing.T) {
	l := newLab(t, nil)
	use := `use Bash {"command":"go test ./...","description":"Run the tests"}` + "\n"
	l.ask("asks00001", runs.Edit, `use Bash {"command":"ls"}`+"\n"+use+use+`use Bash {"command":"rm a.txt"}`, nil)
	q := l.wait("asks00001", in(runs.Waiting)).Run
	require.Equal(t, "go test ./...", q.Question.Detail)
	require.Equal(t, "commands that begin with go test", q.Question.Rule)
	l.order(q.Id, runs.OrderAnswer, &prosav1.AnswerRunRequest{QuestionId: "9-9", Allow: true}) // of another question
	l.order(q.Id, runs.OrderAnswer, &prosav1.AnswerRunRequest{QuestionId: q.Question.Id, Allow: true, Always: true})
	next := l.wait(q.Id, func(r *prosav1.ReportRequest) bool {
		return r.Run.Question != nil && r.Run.Question.Id != q.Question.Id
	}).Run
	require.Equal(t, "rm a.txt", next.Question.Detail, "the second go test was covered")
	l.order(q.Id, runs.OrderAnswer, &prosav1.AnswerRunRequest{QuestionId: next.Question.Id, Note: "Leave it."})
	said := l.conversation(l.wait(q.Id, in(runs.Done)).Run)
	require.Contains(t, said[1], `"allow"`)
	require.Contains(t, said[2], `"allow"`)
	require.Contains(t, said[3], `"allow"`)
	require.Contains(t, said[4], "The person said no. Leave it.")
}

func TestAnUnshownCommandCannotBeAllowed(t *testing.T) {
	l := newLab(t, nil)
	command := "echo " + strings.Repeat("x", maxDetail) + "; touch /tmp/example-outside"
	input, err := json.Marshal(map[string]string{"command": command})
	require.NoError(t, err)
	l.ask("hidden0001", runs.Edit, "use Bash "+string(input), nil)
	done := l.wait("hidden0001", in(runs.Done)).Run
	require.Nil(t, done.Question)
	said := strings.Join(l.conversation(done), " ")
	require.Contains(t, said, `"behavior":"deny"`)
	require.Contains(t, said, "shorter command")
	require.NotContains(t, said, `"behavior":"allow"`)
}

func TestPermissionRejectsTextThatCouldHideItsMeaning(t *testing.T) {
	l := &live{dir: t.TempDir()}
	for name, command := range map[string]string{
		"terminal control":  "echo safe\x1b[2J; touch /tmp/example-outside",
		"carriage return":   "echo safe\r; touch /tmp/example-outside",
		"direction control": "echo safe\u202e; touch /tmp/example-outside",
		"blank lines":       "echo safe" + strings.Repeat("\n", 40) + "; touch /tmp/example-outside",
		"wide blank":        "echo safe" + strings.Repeat(" ", 513) + "; touch /tmp/example-outside",
	} {
		t.Run(name, func(t *testing.T) {
			input, err := json.Marshal(map[string]string{"command": command})
			require.NoError(t, err)
			r := request{use: use{Tool: "Bash", Input: input}}
			require.Nil(t, l.permission(&r))
		})
	}
	input, err := json.Marshal(map[string]string{"command": "go test ./...\nls"})
	require.NoError(t, err)
	r := request{use: use{Tool: "Bash", Input: input}}
	require.Equal(t, "go test ./...\nls", l.permission(&r).Detail)

	input, err = json.Marshal(map[string]string{"command": "go test ./...", "description": strings.Repeat("x", 201)})
	require.NoError(t, err)
	r = request{use: use{Tool: "Bash", Input: input}}
	require.Nil(t, l.permission(&r), "a clipped description cannot hide text")
	r = request{use: use{Tool: strings.Repeat("x", 81), Input: json.RawMessage(`{}`)}}
	require.Nil(t, l.permission(&r), "a clipped tool name cannot hide text")
}

// An answer makes an agent work again, so it takes a place like a start does.
func TestAnAnswerWaitsForRoom(t *testing.T) {
	l := newLab(t, func(c *Config) { c.MaxRunning = 1 })
	const asks = `use Bash {"command":"npm test"}`
	yes := func(r *prosav1.ReportRequest) *prosav1.AnswerRunRequest {
		return &prosav1.AnswerRunRequest{QuestionId: r.Run.Question.Id, Allow: true, AskedBy: "Marlow"}
	}
	l.ask("first0001", runs.Edit, asks, nil)
	first := l.wait("first0001", in(runs.Waiting))
	l.ask("second001", runs.Edit, "say at work\nsleep 2500\n"+asks, nil)
	l.wait("second001", in(runs.Running))
	l.order("first0001", runs.OrderAnswer, yes(first))
	held := l.wait("first0001", func(r *prosav1.ReportRequest) bool { return r.Run.Activity == "Waiting for its turn" })
	require.Equal(t, runs.Running, held.Run.State, "it is answered, so it asks nobody")
	require.Nil(t, held.Run.Question)
	require.NotContains(t, strings.Join(l.conversation(held.Run), " "), "answer", "the agent has not heard it yet")
	second := l.wait("second001", in(runs.Waiting))
	got := l.wait("first0001", in(runs.Done))
	require.Contains(t, strings.Join(l.conversation(got.Run), " "), `"behavior":"allow"`)

	l.ask("third0001", runs.Edit, "sleep 60000", nil)
	l.wait("third0001", in(runs.Running))
	l.order("second001", runs.OrderAnswer, yes(second))
	l.wait("second001", func(r *prosav1.ReportRequest) bool { return r.Run.Activity == "Waiting for its turn" })
	l.order("second001", runs.OrderStop, nil)
	l.wait("second001", in(runs.Stopped))
	require.NotContains(t, strings.Join(l.conversation(l.wait("second001", in(runs.Stopped)).Run), " "), `"behavior":"allow"`)
}

// The list of projects ends somewhere, and the promise of a copy does not.
func TestAProjectThatIsNotOnTheListGetsACopy(t *testing.T) {
	l := newLab(t, nil)
	deep := filepath.Join(l.home, "code", "company", "team", "project")
	require.NoError(t, os.MkdirAll(filepath.Join(deep, "part"), 0o700))
	l.repo = deep
	l.git("init", "-q", "-b", "main")
	l.git("config", "user.email", "marlow@example.com")
	l.git("config", "user.name", "Marlow")
	l.write("part/a.txt", "one\n")
	l.git("add", ".")
	l.git("commit", "-qm", "first")
	guess := func(o *prosav1.RunOrder) { o.Run.OwnCopy, o.Run.Folder = false, filepath.Join(deep, "part") }
	l.ask("deep00001", runs.Edit, "write a.txt two", guess)
	got := l.wait("deep00001", in(runs.Done))
	require.True(t, got.Run.OwnCopy)
	require.Equal(t, runs.ReviewOpen, got.Run.Review)
	require.Empty(t, l.git("status", "--porcelain"), "the project is as it was")

	l.ask("deep00002", runs.Edit, "write a.txt two", func(o *prosav1.RunOrder) { guess(o); o.Run.InPlace = true })
	require.False(t, l.wait("deep00002", in(runs.Done)).Run.OwnCopy)
	require.NotEmpty(t, l.git("status", "--porcelain"), "somebody asked for this")

	require.NoError(t, os.WriteFile(filepath.Join(deep, ".git", "HEAD"), []byte("broken"), 0o600))
	l.ask("deep00003", runs.Edit, "write b.txt two", guess)
	require.Contains(t, l.wait("deep00003", in(runs.Failed)).Run.Error, "no copy to work in")
	require.NoFileExists(t, filepath.Join(deep, "part", "b.txt"))
}

func TestTheServerHearsWhenTheEndDidNotArrive(t *testing.T) {
	l := newLab(t, nil)
	l.mu.Lock()
	l.offline = true
	l.mu.Unlock()
	l.ask("unsent001", runs.Look, "say hello", nil)
	require.True(t, l.wait("unsent001", in(runs.Done)).Run.Unsent)
	l.mu.Lock()
	l.offline = false
	l.mu.Unlock()
	l.wait("unsent001", func(r *prosav1.ReportRequest) bool { return r.Run.State == runs.Done && !r.Run.Unsent })
}

func TestLookingRefusesByItself(t *testing.T) {
	l := newLab(t, nil)
	l.ask("looks0001", runs.Look, `use Bash {"command":"rm a.txt"}`+"\n"+`use Write {"file_path":"a.txt"}`, nil)
	got := l.wait("looks0001", in(runs.Done)).Run
	require.NotContains(t, l.s.states[got.Id], runs.Waiting)
	for _, s := range l.conversation(got)[1:] {
		require.Contains(t, s, "may only look")
	}
	require.Empty(t, got.Branch, "looking needs no copy")
}

func alive(t *testing.T, file string) bool {
	body, err := os.ReadFile(file)
	require.NoError(t, err)
	pid, err := strconv.Atoi(string(body))
	require.NoError(t, err)
	out, _ := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	return syscall.Kill(pid, 0) == nil && !strings.HasPrefix(string(out), "Z")
}

func TestStoppingReachesEverything(t *testing.T) {
	l := newLab(t, nil)
	l.ask("stops0001", runs.Edit, "say hello\nchild\nhang", func(o *prosav1.RunOrder) { o.Run.InPlace = true })
	child := filepath.Join(l.repo, "child.pid")
	l.wait("stops0001", in(runs.Running))
	require.Eventually(t, func() bool { _, err := os.Stat(child); return err == nil }, 10*time.Second, 20*time.Millisecond)
	l.order("stops0001", runs.OrderStop, nil)
	got := l.wait("stops0001", in(runs.Stopped)).Run
	require.False(t, alive(t, child))
	require.Len(t, l.conversation(got), 2)
}

func TestTheRunnerGoesAwayInTheMiddle(t *testing.T) {
	l := newLab(t, nil)
	l.ask("again0001", runs.Look, "say hello\nsleep 60000", nil)
	l.wait("again0001", func(r *prosav1.ReportRequest) bool { return r.Run.CostUsd == 1 })
	l.stop()
	got := l.wait("again0001", in(runs.Interrupted)).Run
	l.start()
	l.ask("again0001", runs.Look, "say more", nil)
	after := l.wait("again0001", in(runs.Done)).Run
	require.Equal(t, got.SessionId, after.SessionId)
	require.Equal(t, []string{"say hello\nsleep 60000", "hello", "say more", "more"}, l.conversation(after))
}

func TestTheServerGoesAwayInTheMiddle(t *testing.T) {
	l := newLab(t, nil)
	away := func(yes bool) {
		l.s.mu.Lock()
		l.s.away = yes
		l.s.mu.Unlock()
		l.mu.Lock()
		l.offline = yes
		l.mu.Unlock()
	}
	l.ask("alone0001", runs.Look, "say hello\nsleep 1500\nsay goodbye", nil)
	l.wait("alone0001", in(runs.Running))
	away(true)
	time.Sleep(2500 * time.Millisecond)
	away(false)
	require.InDelta(t, 2, l.wait("alone0001", in(runs.Done)).Run.CostUsd, 0)
}

func TestLimitsStopARun(t *testing.T) {
	l := newLab(t, func(c *Config) { c.MaxCostRun, c.MaxCostDay = 2, 4 })
	long := strings.Repeat("say x\nsleep 1200\n", 9)
	l.ask("money0001", runs.Look, long, func(o *prosav1.RunOrder) { o.Run.LimitUsd = 100 })
	got := l.wait("money0001", in(runs.Stopped)).Run
	require.Contains(t, got.Error, "limit of $2.00")
	l.ask("money0002", runs.Look, long, nil)
	l.wait("money0002", in(runs.Stopped))
	l.ask("money0003", runs.Look, long, nil)
	require.Contains(t, l.wait("money0003", in(runs.Failed)).Run.Error, "for today")
}

func TestLoweringMachineFreedomStopsWorkAndAnAnswer(t *testing.T) {
	t.Run("work in progress", func(t *testing.T) {
		l := newLab(t, nil)
		l.ask("lowerwork1", runs.Edit, "say started\nsleep 60000\nwrite b.txt too late", nil)
		l.wait("lowerwork1", func(r *prosav1.ReportRequest) bool {
			return r.Run.State == runs.Running && r.Run.SessionId != ""
		})
		conf, err := LoadConfig()
		require.NoError(t, err)
		conf.Freedom = runs.Look
		require.NoError(t, conf.Save())
		got := l.wait("lowerwork1", in(runs.Stopped)).Run
		require.Contains(t, got.Error, "no more freedom than")
		require.NoFileExists(t, filepath.Join(l.repo, "b.txt"))
	})

	t.Run("waiting answer", func(t *testing.T) {
		l := newLab(t, nil)
		l.ask("lowerask01", runs.Edit, `use Bash {"command":"npm test"}`, nil)
		q := l.wait("lowerask01", in(runs.Waiting)).Run
		conf, err := LoadConfig()
		require.NoError(t, err)
		conf.Freedom = runs.Look
		require.NoError(t, conf.Save())
		l.order(q.Id, runs.OrderAnswer, &prosav1.AnswerRunRequest{QuestionId: q.Question.Id, Allow: true})
		got := l.wait(q.Id, in(runs.Stopped)).Run
		require.Contains(t, got.Error, "no more freedom than")
		require.NotContains(t, strings.Join(l.conversation(got), " "), `"behavior":"allow"`)
	})
}

func TestLoweringMachineRunLimitStopsWork(t *testing.T) {
	l := newLab(t, func(c *Config) { c.MaxCostRun = 5 })
	l.ask("lowercost1", runs.Look, "say started\nsleep 60000", nil)
	l.wait("lowercost1", func(r *prosav1.ReportRequest) bool {
		return r.Run.State == runs.Running && r.Run.CostUsd >= 1
	})
	conf, err := LoadConfig()
	require.NoError(t, err)
	conf.MaxCostRun = 0.5
	require.NoError(t, conf.Save())
	got := l.wait("lowercost1", in(runs.Stopped)).Run
	require.Contains(t, got.Error, "limit of $0.50")
}

func TestHowItCanFail(t *testing.T) {
	l := newLab(t, func(c *Config) { c.MaxCostRun, c.MaxCostDay = 0, 0 })
	for id, tc := range map[string][2]string{
		"nonsense1": {"say hello\nnonsense\nsleep 5000", "does not understand"},
		"failing01": {"say hello\nfail Overloaded", "Overloaded."},
		"loginout1": {"fail Invalid API key · Please run /login", "claude auth login"},
		"exiting01": {"say hello\nexit 3", "It broke."},
	} {
		l.ask(id, runs.Look, tc[0], nil)
		got := l.wait(id, in(runs.Failed)).Run
		require.Contains(t, got.Error, tc[1], id)
	}
}

func (l *lab) keepFails(id, says string) {
	l.t.Helper()
	l.order(id, runs.OrderKeep, nil)
	got := l.wait(id, func(r *prosav1.ReportRequest) bool { return strings.Contains(r.Run.Error, says) }).Run
	require.Equal(l.t, runs.ReviewOpen, got.Review)
}

func TestChangesThatDoNotFit(t *testing.T) {
	l := newLab(t, nil)
	l.ask("clash0001", runs.Edit, "write a.txt theirs", nil)
	l.wait("clash0001", in(runs.Done))
	l.write("a.txt", "mine\n")
	keep := func(says string) { l.keepFails("clash0001", says) }
	keep("not committed")
	require.Equal(t, "M a.txt", l.git("status", "--porcelain"))
	l.git("commit", "-qam", "mine")
	keep("changed in the same places")
	require.Empty(t, l.git("status", "--porcelain"), "the try is undone")

	l.order("clash0001", runs.OrderBranch, nil)
	got := l.wait("clash0001", func(r *prosav1.ReportRequest) bool { return r.Run.Review == runs.ReviewBranched }).Run
	require.Equal(t, "theirs", l.git("show", got.Branch+":a.txt"))
}

// The runner can stop between two steps of a decision.
func TestADecisionThatWasCutOffIsNotDoneTwice(t *testing.T) {
	for order, want := range map[string]string{runs.OrderKeep: runs.ReviewKept, runs.OrderBranch: runs.ReviewBranched, runs.OrderDiscard: runs.ReviewDiscarded} {
		for name, at := range map[string]func(l *lab, w *workspace){
			"before anything":     func(*lab, *workspace) {},
			"before it was noted": func(l *lab, w *workspace) { require.NoError(l.t, half(l.t.Context(), w, order)) },
			"with half of the copy": func(l *lab, w *workspace) {
				require.NoError(l.t, half(l.t.Context(), w, order))
				w.Settled = true
				require.NoError(l.t, os.Remove(filepath.Join(w.Copy, ".git")))
			},
			"after the copy went": func(l *lab, w *workspace) {
				require.NoError(l.t, half(l.t.Context(), w, order))
				w.Settled = true
				require.NoError(l.t, w.remove(l.t.Context(), order != runs.OrderBranch))
			},
		} {
			t.Run(order+", "+name, func(t *testing.T) {
				l := newLab(t, nil)
				l.ask("decide001", runs.Edit, "write b.txt two", nil)
				l.wait("decide001", in(runs.Done))
				l.stop()
				d := disk{dir: filepath.Join(l.home, "prosa", "runner")}
				recs, err := d.load()
				require.NoError(t, err)
				rec := recs[0]
				branch, copied := rec.Work.Branch, rec.Work.Copy
				at(l, &rec.Work)
				rec.Order, rec.Reported = order, false
				require.NoError(t, d.save(rec))
				l.start()
				got := l.wait("decide001", func(r *prosav1.ReportRequest) bool { return r.Run.Review == want })
				require.Empty(t, got.Run.Error)
				require.NoDirExists(t, copied)
				switch order {
				case runs.OrderKeep:
					require.Equal(t, "two", l.git("show", "HEAD:b.txt"))
				case runs.OrderBranch:
					require.Equal(t, "two", l.git("show", branch+":b.txt"))
				default:
					require.NoFileExists(t, filepath.Join(l.repo, "b.txt"))
				}
			})
		}
	}
}

// Git refuses to take a copy away that somebody locked.
func TestADecisionStandsWhenTheCopyCannotGo(t *testing.T) {
	for order, want := range map[string]string{runs.OrderKeep: runs.ReviewKept, runs.OrderBranch: runs.ReviewBranched, runs.OrderDiscard: runs.ReviewOpen} {
		t.Run(order, func(t *testing.T) {
			l := newLab(t, nil)
			l.ask("locked001", runs.Edit, "write b.txt two", nil)
			l.wait("locked001", in(runs.Done))
			copies, err := filepath.Glob(filepath.Join(l.home, "prosa", "worktrees", "*-locked001"))
			require.NoError(t, err)
			require.Len(t, copies, 1)
			l.git("worktree", "lock", copies[0])
			l.order("locked001", order, nil)
			if order == runs.OrderDiscard {
				l.wait("locked001", func(r *prosav1.ReportRequest) bool { return r.Run.Review == want && r.Run.Error != "" })
				require.FileExists(t, filepath.Join(copies[0], "b.txt"))
				return
			}
			got := l.wait("locked001", func(r *prosav1.ReportRequest) bool { return r.Run.Review == want })
			require.Empty(t, got.Run.Error)

			l.ask("locked001", runs.Edit, "write c.txt three", nil)
			got = l.wait("locked001", func(r *prosav1.ReportRequest) bool { return r.MessageId == 3 && runs.Ended(r.Run.State) })
			require.Equal(t, runs.Done, got.Run.State, got.Run.Error)
			require.Equal(t, runs.ReviewOpen, got.Run.Review)
		})
	}
}

// The project can be on another branch by the time that the runner is back.
func TestAKeepThatWasCutOffStaysWithItsBranch(t *testing.T) {
	for name, merged := range map[string]bool{"after the merge": true, "before the merge": false} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t, nil)
			l.git("branch", "other")
			l.ask("branch002", runs.Edit, "write b.txt two", nil)
			l.wait("branch002", in(runs.Done))
			l.stop()
			d := disk{dir: filepath.Join(l.home, "prosa", "runner")}
			recs, err := d.load()
			require.NoError(t, err)
			rec, was := recs[0], l.git("rev-parse", "main")
			require.NoError(t, half(t.Context(), &rec.Work, runs.OrderKeep))
			require.Equal(t, "main", rec.Work.Onto)
			require.Equal(t, was, rec.Work.At)
			if !merged {
				l.git("reset", "-q", "--hard", was)
			}
			l.git("switch", "-q", "other")
			rec.Order, rec.Decided, rec.Reported = runs.OrderKeep, "o77", false
			require.NoError(t, d.save(rec))
			l.start()
			if merged {
				require.Empty(t, l.wait("branch002", func(r *prosav1.ReportRequest) bool { return r.Run.Review == runs.ReviewKept }).Run.Error)
				require.Equal(t, "two", l.git("show", "main:b.txt"))
				require.NoFileExists(t, filepath.Join(l.repo, "b.txt"))
				return
			}
			says := func(r *prosav1.ReportRequest) bool {
				return strings.Contains(r.Run.Error, "was on main when this began")
			}
			require.Equal(t, runs.ReviewOpen, l.wait("branch002", says).Run.Review)

			// The server did not hear that this machine has the order.
			l.s.mu.Lock()
			l.s.orders = append(l.s.orders, &prosav1.RunOrder{Key: "o77", Kind: runs.OrderKeep, AskedBy: "Marlow", Run: proto.Clone(l.s.last["branch002"].Run).(*prosav1.Run)})
			l.s.mu.Unlock()
			require.Eventually(t, func() bool { l.s.mu.Lock(); defer l.s.mu.Unlock(); return len(l.s.orders) == 0 }, 10*time.Second, 20*time.Millisecond)
			time.Sleep(300 * time.Millisecond)
			require.NoFileExists(t, filepath.Join(l.repo, "b.txt"))

			// Asked again, the person decides about the branch of now.
			l.order("branch002", runs.OrderKeep, nil)
			l.wait("branch002", func(r *prosav1.ReportRequest) bool { return r.Run.Review == runs.ReviewKept })
			require.FileExists(t, filepath.Join(l.repo, "b.txt"))
			require.Equal(t, was, l.git("rev-parse", "main"))
		})
	}
}

// A person decides about the branch that they saw, and not about one that the
// project moved to in the meantime.
func TestAMergeGoesIntoTheBranchThatSomebodySaw(t *testing.T) {
	l := newLab(t, nil)
	l.git("branch", "other")
	l.ask("onto00001", runs.Edit, "write b.txt two", nil)
	l.wait("onto00001", in(runs.Done))
	l.git("switch", "-q", "other")
	main, other := l.git("rev-parse", "main"), l.git("rev-parse", "other")

	l.orderOnto("onto00001", "main")
	got := l.wait("onto00001", func(r *prosav1.ReportRequest) bool { return r.Run.Error != "" })
	require.Contains(t, got.Run.Error, "is on other now, and you chose to merge into main")
	require.Equal(t, runs.ReviewOpen, got.Run.Review)
	require.Equal(t, []string{main, other}, []string{l.git("rev-parse", "main"), l.git("rev-parse", "other")})
	require.NoFileExists(t, filepath.Join(l.repo, "b.txt"))

	l.orderOnto("onto00001", "other")
	l.wait("onto00001", func(r *prosav1.ReportRequest) bool { return r.Run.Review == runs.ReviewKept })
	require.Equal(t, "two", l.git("show", "other:b.txt"))
	require.Equal(t, main, l.git("rev-parse", "main"))
}

// half is a decision without its end.
func half(ctx context.Context, w *workspace, order string) error {
	switch order {
	case runs.OrderKeep:
		return w.keep(ctx, "two", func(now workspace) error { *w = now; return nil })
	case runs.OrderBranch:
		return w.commit(ctx, "two")
	}
	return nil
}

func TestABranchIsNeverLost(t *testing.T) {
	l := newLab(t, nil)
	l.ask("branch001", runs.Edit, "write b.txt two", nil)
	l.wait("branch001", in(runs.Done))
	l.order("branch001", runs.OrderBranch, nil)
	first := l.wait("branch001", func(r *prosav1.ReportRequest) bool { return r.Run.Review == runs.ReviewBranched }).Run.Branch

	l.ask("branch001", runs.Edit, "write c.txt three", nil)
	got := l.wait("branch001", func(r *prosav1.ReportRequest) bool { return r.MessageId == 3 && r.Run.State == runs.Done })
	require.NotEqual(t, first, got.Run.Branch)
	require.Equal(t, int32(2), got.Run.FilesChanged, "it goes on from what is on the branch")
	require.Equal(t, "two", l.git("show", first+":b.txt"))
	l.order("branch001", runs.OrderDiscard, nil)
	l.wait("branch001", func(r *prosav1.ReportRequest) bool { return r.Run.Review == runs.ReviewDiscarded })
	require.Equal(t, "two", l.git("show", first+":b.txt"))
}

func TestKeepingNeverReplacesAFileOutsideGit(t *testing.T) {
	l := newLab(t, nil)
	l.write(".gitignore", "*.env\n")
	l.git("add", ".")
	l.git("commit", "-qm", "ignore")
	l.ask("ignored01", runs.Edit, "write my.env theirs\nwrite .gitignore no", nil)
	l.wait("ignored01", in(runs.Done))
	l.write("my.env", "mine")
	l.keepFails("ignored01", "its own my.env")
	body, err := os.ReadFile(filepath.Join(l.repo, "my.env"))
	require.NoError(t, err)
	require.Equal(t, "mine", string(body))
}

func TestATryThatDoesNotFitKeepsIgnoredFiles(t *testing.T) {
	l := newLab(t, nil)
	l.write("local.conf", "shared")
	l.git("add", ".")
	l.git("commit", "-qm", "conf")
	l.ask("untrack01", runs.Edit, "write local.conf theirs", nil)
	l.wait("untrack01", in(runs.Done))
	l.git("rm", "-q", "--cached", "local.conf")
	l.write(".gitignore", "local.conf\n")
	l.git("add", ".")
	l.git("commit", "-qm", "ignore it")
	l.write("local.conf", "mine")
	l.keepFails("untrack01", "its own local.conf")
	body, err := os.ReadFile(filepath.Join(l.repo, "local.conf"))
	require.NoError(t, err)
	require.Equal(t, "mine", string(body))
}

func TestChangedGitSettingsAreNotTouched(t *testing.T) {
	l := newLab(t, nil)
	l.ask("config001", runs.Edit, "write b.txt two", nil)
	l.wait("config001", in(runs.Done))
	ran := filepath.Join(l.home, "ran")
	l.git("config", "filter.x.clean", "touch "+ran)
	l.write(".git/info/attributes", "* filter=x\n")
	l.keepFails("config001", "git settings of shop changed")
	require.NoFileExists(t, ran)
}

func TestChangesNeedWhatTheMachineAllowsNow(t *testing.T) {
	l := newLab(t, nil)
	l.ask("revoked01", runs.Edit, "write b.txt two", nil)
	l.wait("revoked01", in(runs.Done))
	conf, err := LoadConfig()
	require.NoError(t, err)
	folders := conf.Folders
	conf.Folders = []string{filepath.Join(l.home, "outside")}
	require.NoError(t, conf.Save())
	l.keepFails("revoked01", "not open to prosa")
	conf.Folders, conf.Freedom = folders, runs.Look
	require.NoError(t, conf.Save())
	l.keepFails("revoked01", "only look now")
	require.NoFileExists(t, filepath.Join(l.repo, "b.txt"))
}

func TestARunStaysWhereItBegan(t *testing.T) {
	l := newLab(t, nil)
	l.ask("moves0001", runs.Edit, "write b.txt two", nil)
	l.wait("moves0001", in(runs.Done))
	l.ask("moves0001", runs.Edit, "write c.txt three", func(o *prosav1.RunOrder) {
		o.Run.Folder, o.Run.OwnCopy = filepath.Join(l.home, "code", "notes"), false
	})
	got := l.wait("moves0001", func(r *prosav1.ReportRequest) bool { return r.MessageId == 2 && r.Run.State == runs.Done }).Run
	require.Equal(t, l.repo, got.Folder)
	require.Equal(t, int32(2), got.FilesChanged)
	require.NoFileExists(t, filepath.Join(l.repo, "c.txt"))
}

func TestAClosedFolderIsNotOfferedAnyMore(t *testing.T) {
	l := newLab(t, func(c *Config) { c.Folders = append(c.Folders, filepath.Join(filepath.Dir(c.Folders[0]), "outside")) })
	offered := func() (out []string) {
		l.s.mu.Lock()
		defer l.s.mu.Unlock()
		for _, f := range l.s.machine.GetFolders() {
			out = append(out, f.Name)
		}
		return out
	}
	all := []string{"code", "shop", "outside"}
	require.Eventually(t, func() bool { return slices.Equal(offered(), all) }, 10*time.Second, 20*time.Millisecond)
	conf, err := LoadConfig()
	require.NoError(t, err)
	conf.Folders = conf.Folders[1:]
	require.NoError(t, conf.Save())
	require.Eventually(t, func() bool { return slices.Equal(offered(), all[2:]) }, 10*time.Second, 20*time.Millisecond, "its projects go with it")
}

func TestARunnerThatFindsNoAgentSaysSo(t *testing.T) {
	l := newLab(t, nil)
	dir := filepath.Join(l.home, "prosa", "runner")
	found := func() bool {
		st, on := ReadStatus(dir)
		return on && st.Agents != nil
	}
	require.Eventually(t, found, 10*time.Second, 20*time.Millisecond)
	l.stop()
	path := os.Getenv("PATH")
	t.Setenv("PATH", "/usr/bin:/bin")
	l.start()
	require.Eventually(t, found, 10*time.Second, 20*time.Millisecond)
	t.Setenv("PATH", path) // a terminal that has one
	st, on := ReadStatus(dir)
	require.Empty(t, FindAgents(t.Context(), DefaultConfig(), st, on))
	require.Len(t, FindAgents(t.Context(), DefaultConfig(), Status{}, on), 1, "it has not said yet")
	require.Len(t, FindAgents(t.Context(), DefaultConfig(), st, false), 1)

	next := time.Now().Add(time.Minute) // another one took the lock and said nothing yet
	require.NoError(t, os.Chtimes(filepath.Join(dir, "lock"), next, next))
	st, on = ReadStatus(dir)
	require.True(t, on)
	require.Nil(t, st.Agents)
}

func TestARunnerThatCannotStartChangesNothing(t *testing.T) {
	l := newLab(t, nil)
	dir := filepath.Join(l.home, "prosa", "runner")
	require.Eventually(t, func() bool { st, on := ReadStatus(dir); return on && st.Agents != nil }, 10*time.Second, 20*time.Millisecond)
	before, err := os.Stat(filepath.Join(dir, "lock"))
	require.NoError(t, err)
	second, err := New(Options{Client: l.s})
	require.NoError(t, err)
	require.ErrorIs(t, second.Run(t.Context()), ErrAlreadyOn)
	after, err := os.Stat(filepath.Join(dir, "lock"))
	require.NoError(t, err)
	require.Equal(t, before.ModTime(), after.ModTime())
}

func TestRecordsInAFolderWithBrackets(t *testing.T) {
	d := disk{dir: filepath.Join(t.TempDir(), "[id]", "prosa")}
	require.NoError(t, d.prepare())
	require.NoError(t, d.save(&record{Run: &runJSON{Run: &prosav1.Run{Id: "kept01"}}}))
	recs, err := d.load()
	require.NoError(t, err)
	require.Len(t, recs, 1)
}

func TestSessionsOfOthers(t *testing.T) {
	l := newLab(t, nil)
	folder := filepath.Join(l.home, "claude", "projects", "x")
	require.NoError(t, os.MkdirAll(folder, 0o700))
	id := "11111111-2222-4333-8444-555555555555"
	file := filepath.Join(folder, id+".jsonl")
	require.NoError(t, os.WriteFile(file, []byte(`{"message":{"content":"hi"}}`+"\n"), 0o600))
	long := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(file, long, long))

	l.mu.Lock()
	l.from = filepath.Join(l.home, "outside")
	l.mu.Unlock()
	l.ask("others001", runs.Look, "say hello", func(o *prosav1.RunOrder) { o.Run.SessionId = id })
	require.Contains(t, l.wait("others001", in(runs.Failed)).Run.Error, "not open to prosa", "also when the server does not say that it is of someone else")
	require.Equal(t, []string{"hi"}, transcript([]string{file}))
	l.mu.Lock()
	defer l.mu.Unlock()
	require.Empty(t, l.sent, "what was refused stays on the machine")
}

func TestAConversationThatSomebodyIsIn(t *testing.T) {
	l := newLab(t, nil)
	l.ask("shared001", runs.Look, "say hello", nil)
	run := l.wait("shared001", in(runs.Done)).Run
	k, _ := kindOf(claude)
	file := k.files(filepath.Join(l.home, "claude"), run.SessionId)[0]
	now := time.Now().Add(time.Second)
	require.NoError(t, os.Chtimes(file, now, now))
	l.ask("shared001", runs.Look, "say more", nil)
	require.Contains(t, l.wait("shared001", in(runs.Failed)).Run.Error, "omebody is using this session")
	l.ask("shared001", runs.Look, "say more", nil)
	again := l.wait("shared001", func(r *prosav1.ReportRequest) bool { return r.MessageId == 3 && runs.Ended(r.Run.State) })
	require.Contains(t, again.Run.Error, "omebody is using this session", "asking again changes nothing")
}

func TestAnAgentThatLeavesItsBranch(t *testing.T) {
	l := newLab(t, nil)
	l.ask("detach001", runs.Edit, "write b.txt two", nil)
	l.wait("detach001", in(runs.Done))
	copies, err := filepath.Glob(filepath.Join(l.home, "prosa", "worktrees", "*"))
	require.NoError(t, err)
	there := func(args ...string) { l.git(append([]string{"-C", copies[0]}, args...)...) }
	there("checkout", "-q", "--detach")
	there("add", ".")
	there("commit", "-qm", "theirs")
	l.order("detach001", runs.OrderKeep, nil)
	l.wait("detach001", func(r *prosav1.ReportRequest) bool { return r.Run.Review == runs.ReviewKept })
	require.Equal(t, "two", l.git("show", "main:b.txt"))
}

func TestCommitsThatTheAgentWentAwayFrom(t *testing.T) {
	l := newLab(t, nil)
	l.ask("wentaway1", runs.Edit, "git add a.txt\nwrite b.txt two\ngit add .\ngit commit -qm theirs\ngit checkout -q HEAD~1", nil)
	got := l.wait("wentaway1", in(runs.Done)).Run
	require.Equal(t, runs.ReviewBranched, got.Review)
	require.Equal(t, "two", l.git("show", got.Branch+":b.txt"))
}

func TestARepositoryInsideTheChanges(t *testing.T) {
	l := newLab(t, nil)
	l.ask("nested001", runs.Edit, "git init -q app\nwrite app/x.txt two\ngit -C app add .\ngit -C app -c user.name=x -c user.email=x commit -qm x\ngit add app", nil)
	l.wait("nested001", in(runs.Done))
	l.keepFails("nested001", "app is a git project of its own")
	copies, _ := filepath.Glob(filepath.Join(l.home, "prosa", "worktrees", "*", "app", "x.txt"))
	require.Len(t, copies, 1)
	require.NoError(t, os.RemoveAll(filepath.Join(filepath.Dir(copies[0]), ".git")))
	l.order("nested001", runs.OrderKeep, nil)
	l.wait("nested001", func(r *prosav1.ReportRequest) bool { return r.Run.Review == runs.ReviewKept })
	require.Equal(t, "two", l.git("show", "main:app/x.txt"))
}

func TestWorkInASubmodule(t *testing.T) {
	l := newLab(t, nil)
	up := filepath.Join(l.home, "up")
	l.git("init", "-q", up)
	l.git("-C", up, "-c", "user.name=x", "-c", "user.email=x", "commit", "--allow-empty", "-qm", "x")
	l.git("-c", "protocol.file.allow=always", "submodule", "add", "-q", up, "up")
	l.git("commit", "-qm", "up")
	l.ask("submod001", runs.Edit, "git -c protocol.file.allow=always submodule update --init -q\nwrite up/c.txt two", nil)
	got := l.wait("submod001", in(runs.Done)).Run
	require.Contains(t, got.Error, "The folder up is a git project of its own")
	copies, _ := filepath.Glob(filepath.Join(l.home, "prosa", "worktrees", "*", "up", "c.txt"))
	require.Len(t, copies, 1)

	l.ask("submod002", runs.Edit, "write up/c.txt two\nwrite b.txt two", nil)
	l.wait("submod002", in(runs.Done))
	l.keepFails("submod002", "folder up is a git project of its own")
	require.Contains(t, l.git("ls-files", "--stage", "up"), "160000")
}

func TestAClosedFolderStopsItsAgent(t *testing.T) {
	l := newLab(t, nil)
	l.ask("closing01", runs.Look, "say hello\nsleep 15000\nsay more", nil)
	l.wait("closing01", func(r *prosav1.ReportRequest) bool { return r.Run.CostUsd == 1 })
	conf, err := LoadConfig()
	require.NoError(t, err)
	conf.Folders = nil
	require.NoError(t, conf.Save())
	require.Contains(t, l.wait("closing01", in(runs.Stopped)).Run.Error, "not open to prosa")
}

func TestAClosedFolderDoesNotSayWhyItsAgentFailed(t *testing.T) {
	l := newLab(t, nil)
	l.ask("failure01", runs.Look, "say hello\nfail secret words", nil)
	l.wait("failure01", in(runs.Failed))
	l.stop()
	d := disk{dir: filepath.Join(l.home, "prosa", "runner")}
	recs, err := d.load()
	require.NoError(t, err)
	recs[0].Reported = false
	require.NoError(t, d.save(recs[0]))
	conf, err := LoadConfig()
	require.NoError(t, err)
	conf.Folders = nil
	require.NoError(t, conf.Save())
	l.start()
	got := l.wait("failure01", func(r *prosav1.ReportRequest) bool { return strings.Contains(r.Run.Error, "not open to prosa") })
	require.NotContains(t, got.Run.Error, "secret")
}

func TestAClosedFolderSendsNothingThatWaited(t *testing.T) {
	l := newLab(t, nil)
	away := func(yes bool) {
		l.s.mu.Lock()
		l.s.away = yes
		l.s.mu.Unlock()
	}
	l.ask("waiting01", runs.Edit, "say hello\nsleep 1500\nwrite b.txt two\nslowly secret words here\nsleep 15000", nil)
	l.wait("waiting01", in(runs.Running))
	away(true)
	time.Sleep(2500 * time.Millisecond)
	conf, err := LoadConfig()
	require.NoError(t, err)
	conf.Folders = nil
	require.NoError(t, conf.Save())
	away(false)
	got := l.wait("waiting01", in(runs.Stopped))
	require.Contains(t, got.Run.Error, "not open to prosa")
	require.Empty(t, got.Changes)
	require.Empty(t, got.Run.LiveText)
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	require.NotContains(t, strings.Join(l.s.live, " "), "secret")
}

func TestSettingsOfARepositoryInside(t *testing.T) {
	l := newLab(t, nil)
	l.git("init", "-q", "app")
	l.git("-C", "app", "-c", "user.name=x", "-c", "user.email=x", "commit", "--allow-empty", "-qm", "x")
	l.git("-c", "advice.addEmbeddedRepo=false", "add", "app")
	require.Equal(t, allow, judge(runs.Look, l.repo, bash("git status")))
	l.git("-C", "app", "config", "filter.x.clean", "touch x")
	require.Equal(t, refuse, judge(runs.Look, l.repo, bash("git status")))
	require.NoError(t, os.Mkdir(filepath.Join(l.repo, "pkg"), 0o700))
	require.Equal(t, refuse, judge(runs.Look, filepath.Join(l.repo, "pkg"), bash("git status")), "git looks at all of the project")
	require.NoError(t, os.RemoveAll(filepath.Join(l.repo, "app", ".git")))
	require.NoError(t, os.Mkdir(filepath.Join(l.repo, "app", ".git"), 0o700))
	require.Equal(t, refuse, judge(runs.Look, l.repo, bash("git status")), "a broken one has no end")
}

func TestAClosedFolderSaysNothingMore(t *testing.T) {
	l := newLab(t, nil)
	in1 := func(o *prosav1.RunOrder) { o.Run.InPlace = true }
	l.ask("closed001", runs.Edit, "write b.txt two", in1)
	l.wait("closed001", in(runs.Done))
	conf, err := LoadConfig()
	require.NoError(t, err)
	conf.Folders = []string{filepath.Join(l.home, "outside")}
	require.NoError(t, conf.Save())
	l.write("private.txt", "mine")
	l.mu.Lock()
	l.sent = nil
	l.mu.Unlock()
	l.order("closed001", runs.OrderStop, nil)
	l.ask("closed001", runs.Edit, "say more", in1)
	got := l.wait("closed001", in(runs.Failed))
	for _, c := range got.Changes {
		require.NotEqual(t, "private.txt", c.Path)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	require.Empty(t, l.sent)
}

func TestLookingAtABranchThatWasLeft(t *testing.T) {
	l := newLab(t, nil)
	l.ask("viewed001", runs.Edit, "write b.txt two", nil)
	l.wait("viewed001", in(runs.Done))
	l.order("viewed001", runs.OrderBranch, nil)
	branch := l.wait("viewed001", func(r *prosav1.ReportRequest) bool { return r.Run.Review == runs.ReviewBranched }).Run.Branch
	l.ask("viewed001", runs.Look, "where", nil)
	got := l.wait("viewed001", func(r *prosav1.ReportRequest) bool { return r.MessageId == 3 && r.Run.State == runs.Done }).Run
	require.Equal(t, runs.ReviewBranched, got.Review)
	require.Equal(t, branch, got.Branch)
	said := l.conversation(got)
	require.Contains(t, said[len(said)-1], "a.txt b.txt, hooks /dev/null")
	require.Equal(t, "two", l.git("show", branch+":b.txt"))

	ran := filepath.Join(l.home, "ran")
	l.write(".git/info/attributes", "* filter=x\n")
	l.git("config", "filter.x.smudge", "touch "+ran)
	l.ask("viewed001", runs.Look, "say more", nil)
	require.Contains(t, l.wait("viewed001", in(runs.Failed)).Run.Error, "Reply with Edit instead")
	require.NoFileExists(t, ran)
	copies, _ := os.ReadDir(filepath.Join(l.home, "prosa", "worktrees"))
	require.Empty(t, copies)
}

func TestAConversationThatIsGone(t *testing.T) {
	l := newLab(t, nil)
	l.ask("gone00001", runs.Look, "say hello", nil)
	run := l.wait("gone00001", in(runs.Done)).Run
	k, _ := kindOf(claude)
	for _, f := range k.files(filepath.Join(l.home, "claude"), run.SessionId) {
		require.NoError(t, os.Remove(f))
	}
	l.ask("gone00001", runs.Look, "say more", nil)
	require.Contains(t, l.wait("gone00001", in(runs.Failed)).Run.Error, "does not have this conversation")
}

func TestAnAgentThatAnEarlierRunnerLeft(t *testing.T) {
	l := newLab(t, nil)
	l.ask("orphan001", runs.Look, "say hello", nil)
	l.wait("orphan001", in(runs.Done))
	l.stop()
	left := exec.Command("sleep", "60")
	left.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	require.NoError(t, left.Start())
	gone := make(chan error, 1)
	go func() { gone <- left.Wait() }()
	d := disk{dir: filepath.Join(l.home, "prosa", "runner")}
	recs, err := d.load()
	require.NoError(t, err)
	recs[0].Run.State, recs[0].Process = runs.Running, process{}
	require.NoError(t, d.save(recs[0]))
	require.NoError(t, writeFile(d.path("runs", "orphan001.pid"), []byte(strconv.Itoa(left.Process.Pid)+" "+began(left.Process.Pid))))
	l.start()
	l.wait("orphan001", in(runs.Interrupted))
	select {
	case <-gone:
	case <-time.After(10 * time.Second):
		_ = left.Process.Kill()
		t.Fatal("it is still there")
	}
}

func TestAddressesGoWithoutKeys(t *testing.T) {
	for in, want := range map[string]string{
		"https://marlow:secret@example.com/shop.git?token=x#y": "https://example.com/shop.git",
		"https://ghp_x@example.com/shop.git":                   "https://example.com/shop.git",
		"git@example.com:marlow/shop.git":                      "git@example.com:marlow/shop.git",
		"https://a:%zz@example.com/x":                          "",
	} {
		require.Equal(t, want, withoutKeys(in))
	}
}

func TestFoldersThatCannotBeOpened(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Setenv("HOME", home)
	t.Setenv("PROSA_HOME", filepath.Join(home, "data", "prosa"))
	t.Setenv("PROSA_CONFIG_HOME", filepath.Join(home, "data", "conf"))
	for _, dir := range []string{"data/prosa", "data/conf", ".keys/x", "code"} {
		require.NoError(t, os.MkdirAll(filepath.Join(home, dir), 0o700))
	}
	for _, dir := range []string{"/", home, filepath.Dir(home), home + "/.keys", home + "/.keys/x", home + "/data", home + "/data/prosa", home + "/none"} {
		_, err := Folder(dir)
		require.Error(t, err, dir)
	}
	_, err = Folder(home + "/code")
	require.NoError(t, err)
}
