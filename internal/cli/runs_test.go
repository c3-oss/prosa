package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/cli/rpc"
	"github.com/c3-oss/prosa/internal/runner"
	"github.com/c3-oss/prosa/internal/runs"
)

func TestPromptTakesAPipeOnlyWhenAsked(t *testing.T) {
	got, err := promptFrom([]string{"review", "this", "-"}, strings.NewReader("a diff\n"))
	require.NoError(t, err)
	require.Equal(t, "review this\n\na diff", got)
	got, err = promptFrom([]string{"look"}, strings.NewReader("not read"))
	require.NoError(t, err)
	require.Equal(t, "look", got)
	_, err = promptFrom(nil, strings.NewReader("not read"))
	require.ErrorContains(t, err, "prosa run")
}

func TestPickMachineAndFolder(t *testing.T) {
	here := t.TempDir()
	mine := &prosav1.Machine{DeviceId: "aa1", Name: "Laptop", Folders: []*prosav1.MachineFolder{{Path: here, Name: "code"}}}
	box := &prosav1.Machine{DeviceId: "bb2", Name: "Workshop", Folders: []*prosav1.MachineFolder{{Path: "/w/dungeon", Name: "dungeon"}, {Path: "/w/old/dungeon", Name: "dungeon"}, {Path: "/w/radio", Name: "radio"}}}
	both := []*prosav1.Machine{mine, box}

	m, err := pickMachine(both, "", "aa1")
	require.NoError(t, err)
	require.Same(t, mine, m)
	m, err = pickMachine(both, "workshop", "aa1")
	require.NoError(t, err)
	require.Same(t, box, m)
	_, err = pickMachine(both, "", "cc3")
	require.ErrorContains(t, err, "Laptop, Workshop")
	_, err = pickMachine(nil, "", "aa1")
	require.ErrorContains(t, err, "prosa runner on")

	dir, err := pickFolder(mine, "", here, true)
	require.NoError(t, err)
	require.True(t, isOpen(mine, dir))
	_, err = pickFolder(mine, t.TempDir(), here, true)
	require.ErrorContains(t, err, "prosa runner allow")
	dir, err = pickFolder(box, "radio", here, false)
	require.NoError(t, err)
	require.Equal(t, "/w/radio", dir)
	_, err = pickFolder(box, "dungeon", here, false)
	require.ErrorContains(t, err, "more than one")
	dir, err = pickFolder(box, "old/dungeon", here, false)
	require.NoError(t, err)
	require.Equal(t, "/w/old/dungeon", dir)
}

func TestAnswerFromWords(t *testing.T) {
	run := &prosav1.Run{Id: "r", Question: &prosav1.RunQuestion{Id: "q", Kind: "permission"}}
	for words, want := range map[string]*prosav1.AnswerRunRequest{
		"yes":               {Id: "r", QuestionId: "q", Allow: true},
		"Always":            {Id: "r", QuestionId: "q", Allow: true, Always: true},
		"no":                {Id: "r", QuestionId: "q"},
		"no, use the other": {Id: "r", QuestionId: "q", Note: "use the other"},
		"yesterday":         {Id: "r", QuestionId: "q", Note: "yesterday"},
	} {
		got, err := answerFrom(run, []string{words})
		require.NoError(t, err)
		require.Equal(t, want, got, words)
	}
	run.Question.Kind = "choice"
	run.Question.Choices = []*prosav1.RunChoice{{Options: []*prosav1.RunOption{{Label: "Longer"}, {Label: "Higher"}}}}
	two := &prosav1.RunChoice{Multiple: true, Options: []*prosav1.RunOption{{Label: "North"}, {Label: "East"}, {Label: "South"}}}
	for _, tc := range []struct {
		words, want []string
		says        string
	}{
		{[]string{"2"}, []string{"Higher"}, ""},
		{[]string{"a", "bit of", "both"}, []string{"a bit of both"}, ""},
		{[]string{"3"}, nil, "no option 3"},
	} {
		got, err := answerFrom(run, tc.words)
		if tc.says != "" {
			require.ErrorContains(t, err, tc.says)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, tc.want, got.Answers)
	}
	run.Question.Choices = append(run.Question.Choices, two)
	got, err := answerFrom(run, []string{"1", "1, 3"})
	require.NoError(t, err)
	require.Equal(t, []string{"Longer", "North, South"}, got.Answers)
	_, err = answerFrom(run, []string{"1"})
	require.ErrorContains(t, err, "Give 2 answers", "half an answer is not sent")
}

func TestRunListFitsTheTerminal(t *testing.T) {
	now := time.Now()
	list := []*prosav1.Run{{Id: "abcdefghij", State: "done", Review: "open", Folder: "/w/dungeon", Agent: "codex", Title: strings.Repeat("words ", 40), UpdatedAt: timestamppb.New(now.Add(-time.Hour))}}
	for _, width := range []int{80, 140} {
		var b bytes.Buffer
		writeRuns(&b, list, nil, width, now)
		line := strings.TrimSuffix(b.String(), "\n")
		require.LessOrEqual(t, len([]rune(line)), width)
		require.Contains(t, line, "to review")
		require.Equal(t, width > 100, strings.Contains(line, "codex"))
	}
}

// scriptedRuns answers each read of a run with the next state.
type scriptedRuns struct {
	prosav1connect.UnimplementedRunsServiceHandler
	prosav1connect.UnimplementedSessionsServiceHandler
	mu       sync.Mutex
	states   []*prosav1.Run
	messages [][]*prosav1.RunMessage // with each state, the last one stays
	turns    []*prosav1.Turn
	answered *prosav1.AnswerRunRequest
	unread   int   // how often the conversation cannot be read
	arrived  []int // how many turns are there at each read, and then all
}

func (s *scriptedRuns) GetRun(context.Context, *connect.Request[prosav1.GetRunRequest]) (*connect.Response[prosav1.GetRunResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run := s.states[0]
	var messages []*prosav1.RunMessage
	if len(s.messages) > 0 {
		messages = s.messages[0]
	}
	if len(s.messages) > 1 {
		s.messages = s.messages[1:]
	}
	if len(s.states) > 1 && (run == nil || run.Question == nil || s.answered != nil) {
		s.states = s.states[1:]
	}
	if run == nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("restarting"))
	}
	return connect.NewResponse(&prosav1.GetRunResponse{Run: run, Messages: messages}), nil
}

func (s *scriptedRuns) AnswerRun(_ context.Context, req *connect.Request[prosav1.AnswerRunRequest]) (*connect.Response[prosav1.AnswerRunResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answered = req.Msg
	return connect.NewResponse(&prosav1.AnswerRunResponse{}), nil
}

func (s *scriptedRuns) Get(_ context.Context, req *connect.Request[prosav1.GetRequest]) (*connect.Response[prosav1.GetResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unread > 0 {
		s.unread--
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("restarting"))
	}
	turns := s.turns
	if len(s.arrived) > 0 {
		turns, s.arrived = turns[:s.arrived[0]], s.arrived[1:]
	}
	total := int64(len(turns))
	if req.Msg.TurnTail {
		turns = turns[max(0, len(turns)-int(req.Msg.TurnLimit)):]
	}
	if !req.Msg.TurnTail {
		turns = turns[min(int(req.Msg.TurnOffset), len(turns)):]
		turns = turns[:min(int(req.Msg.TurnLimit), len(turns))]
	}
	return connect.NewResponse(&prosav1.GetResponse{Session: &prosav1.Session{Id: "s"}, Turns: turns, TotalTurns: total}), nil
}

func TestWatchPrintsEachTurnOnceAndPassesAnswersOn(t *testing.T) {
	run := func(state string, q *prosav1.RunQuestion) *prosav1.Run {
		return &prosav1.Run{Id: "r", State: state, SessionId: "s", Question: q}
	}
	s := &scriptedRuns{
		states: []*prosav1.Run{
			run("running", nil), nil, run("running", nil),
			run("waiting", &prosav1.RunQuestion{Id: "q", Kind: "permission", Title: "Run the tests", Detail: "npm test\x1b[2J"}), run("done", nil),
		},
		turns: []*prosav1.Turn{{Role: "user", Content: "hello"}, {Role: "assistant", Content: "one answer"}, {Role: "tool", Kind: "tool_result", ToolName: "Bash", Content: "ok"}},
	}
	var out, status bytes.Buffer
	lines := make(chan typed, 2)
	w := s.watcher(t, &out, &status)
	w.lines = lines
	early := time.Now()
	go func() {
		lines <- typed{"always", early} // somebody pressed Enter twice before
		time.Sleep(6 * watchEvery)
		lines <- typed{"yes", time.Now()}
	}()
	got, err := w.follow(t.Context())
	require.NoError(t, err)
	require.Equal(t, "done", got.State)
	require.Equal(t, 1, strings.Count(out.String(), "one answer"))
	require.NotContains(t, out.String(), "hello", "the person knows what they wrote")
	require.Contains(t, status.String(), "Run the tests")
	require.NotContains(t, status.String(), "\x1b", "a command cannot draw on the terminal")
	require.True(t, s.answered.Allow)
	require.False(t, s.answered.Always, "what was typed before the question does not answer it")
}

func (s *scriptedRuns) watcher(t *testing.T, out, status io.Writer) *watcher {
	mux := http.NewServeMux()
	mux.Handle(prosav1connect.NewRunsServiceHandler(s))
	mux.Handle(prosav1connect.NewSessionsServiceHandler(s))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &watcher{r: &remoteRuns{runs: rpc.Runs(srv.URL, "t"), sessions: rpc.Sessions(srv.URL, "t")}, out: out, status: status, id: "r", next: -1}
}

func TestWatchWaitsForTheLastWords(t *testing.T) {
	had := arrives
	t.Cleanup(func() { arrives = had })
	turns := make([]*prosav1.Turn, 0, 700)
	for range 699 {
		turns = append(turns, &prosav1.Turn{Role: "tool", Kind: "tool_result", ToolName: "Bash", Content: "ok"})
	}
	turns = append(turns, &prosav1.Turn{Role: "assistant", Content: "the last words"})
	done := func(unsent bool) *prosav1.Run {
		return &prosav1.Run{Id: "r", State: "done", SessionId: "s", Unsent: unsent}
	}

	var out bytes.Buffer
	s := &scriptedRuns{states: []*prosav1.Run{done(true), done(false)}, turns: turns, unread: 3}
	w := s.watcher(t, &out, io.Discard)
	w.next = 0
	_, err := w.follow(t.Context())
	require.NoError(t, err)
	require.Contains(t, out.String(), "the last words", "it came late, and after more than a page")

	arrives = watchEvery
	s = &scriptedRuns{states: []*prosav1.Run{done(true)}, turns: turns}
	run, err := s.watcher(t, io.Discard, io.Discard).follow(t.Context())
	require.ErrorContains(t, err, "did not reach the server yet")
	require.Equal(t, "done", run.State)
}

func TestAReplyDoesNotShowTheAnswerBeforeIt(t *testing.T) {
	at := func(s int) *timestamppb.Timestamp { return timestamppb.New(time.Unix(1_700_000_000+int64(s), 0)) }
	first := &prosav1.RunMessage{Id: 1, Body: "go on", StartedAt: at(0), Outcome: "done"}
	run := func(state string) *prosav1.Run { return &prosav1.Run{Id: "r", State: state, SessionId: "s"} }
	s := &scriptedRuns{
		states: []*prosav1.Run{run("queued"), run("running"), run("done")},
		messages: [][]*prosav1.RunMessage{
			{first, {Id: 2, Body: "go on"}},
			{first, {Id: 2, Body: "go on", StartedAt: at(600)}},
		},
		turns: []*prosav1.Turn{
			{Role: "user", Content: "go on", Ts: at(0)},
			{Role: "assistant", Content: "old answer", Ts: at(5)},
			{Role: "user", Content: "go on", Ts: at(599)},
			{Role: "assistant", Content: "new answer", Ts: at(605)},
		},
	}
	var out bytes.Buffer
	w := s.watcher(t, &out, io.Discard)
	w.message = 2
	_, err := w.follow(t.Context())
	require.NoError(t, err)
	require.NotContains(t, out.String(), "old answer")
	require.Contains(t, out.String(), "new answer")

	require.Equal(t, -1, turnOf(s.turns[:2], &prosav1.RunMessage{Body: "go on", StartedAt: at(600)}), "the new one is not here yet")

	s = &scriptedRuns{states: []*prosav1.Run{run("done")}, messages: [][]*prosav1.RunMessage{{first, {Id: 2, Outcome: "stopped", Error: "It was not sent."}}}, turns: s.turns}
	out.Reset()
	w = s.watcher(t, &out, io.Discard)
	w.message = 2
	_, err = w.follow(t.Context())
	require.ErrorContains(t, err, "It was not sent.")
	require.Empty(t, out.String())
}

// Somebody else may write to a run before its own terminal looks at it.
func TestANewRunFollowsItsOwnPrompt(t *testing.T) {
	at := timestamppb.Now()
	s := &scriptedRuns{
		states:   []*prosav1.Run{{Id: "r", State: "done", SessionId: "s"}},
		messages: [][]*prosav1.RunMessage{{{Id: 1, Body: "draw a map", StartedAt: at, Outcome: "done", TurnsBefore: new(int64(0))}, {Id: 2, Body: "and a key", Outcome: "stopped", Error: "It was not sent."}}},
		turns:    []*prosav1.Turn{{Role: "user", Content: "draw a map", Ts: at}, {Role: "assistant", Content: "here is the map", Ts: at}},
	}
	var out bytes.Buffer
	w := s.watcher(t, &out, io.Discard)
	w.message = opening
	_, err := w.follow(t.Context())
	require.NoError(t, err)
	require.Contains(t, out.String(), "here is the map")
}

func TestAnswersToSeveralQuestions(t *testing.T) {
	options := []*prosav1.RunOption{{Label: "Red"}, {Label: "Blue"}}
	many, one := &prosav1.RunChoice{Multiple: true, Options: options}, &prosav1.RunChoice{Options: options}
	for line, q := range map[string][]*prosav1.RunChoice{"1,2; 1": {many, one}, "2, 1": {one, one}, "1, 2": {many}} {
		run := &prosav1.Run{Question: &prosav1.RunQuestion{Kind: runs.Choice, Choices: q}}
		req, err := answerFrom(run, splitAnswers(line, q))
		require.NoError(t, err)
		require.Equal(t, map[string][]string{"1,2; 1": {"Red, Blue", "Red"}, "2, 1": {"Blue", "Red"}, "1, 2": {"Red, Blue"}}[line], req.Answers)
	}
}

func TestARunThatGoesToLaterDidNotGoWell(t *testing.T) {
	s := &scriptedRuns{
		states:   []*prosav1.Run{{Id: "r", State: "queued"}, {Id: "r", State: "saved", Error: "This waited for its machine for too long."}},
		messages: [][]*prosav1.RunMessage{{{Id: 1, Body: "draw a map"}}, {{Id: 1, Body: "draw a map"}}},
	}
	w := s.watcher(t, io.Discard, io.Discard)
	w.message = opening
	_, err := w.follow(t.Context())
	require.ErrorContains(t, err, "waited for its machine")

	s = &scriptedRuns{states: []*prosav1.Run{{Id: "r", State: "saved"}}, messages: [][]*prosav1.RunMessage{{{Id: 1}}}}
	_, err = s.watcher(t, io.Discard, io.Discard).follow(t.Context())
	require.NoError(t, err, "somebody who looks at a saved run sees that it is saved")
}

// Two messages with the same words, seconds apart, and an answer that comes later
// than the message.
func TestAQuickReplyDoesNotShowTheAnswerBeforeIt(t *testing.T) {
	at := func(s int) *timestamppb.Timestamp { return timestamppb.New(time.Unix(1_700_000_000+int64(s), 0)) }
	first := &prosav1.RunMessage{Id: 1, Body: "go on", StartedAt: at(0), Outcome: "done", TurnsBefore: new(int64(0))}
	second := func(before *int64) []*prosav1.RunMessage {
		return []*prosav1.RunMessage{first, {Id: 2, Body: "go on", StartedAt: at(12), TurnsBefore: before}}
	}
	run := func(state string) *prosav1.Run { return &prosav1.Run{Id: "r", State: state, SessionId: "s"} }
	for name, message := range map[string]int64{"reply": 2, "watch": 0} {
		t.Run(name, func(t *testing.T) {
			s := &scriptedRuns{
				states:   []*prosav1.Run{run("queued"), run("running"), run("running"), run("done")},
				messages: [][]*prosav1.RunMessage{second(nil), second(new(int64(-1))), second(new(int64(2)))},
				arrived:  []int{2},
				turns: []*prosav1.Turn{
					{Role: "user", Content: "go on", Ts: at(0)},
					{Role: "assistant", Content: "old answer", Ts: at(10)},
					{Role: "user", Content: "go on", Ts: at(13)},
					{Role: "assistant", Content: "new answer", Ts: at(20)},
				},
			}
			var out bytes.Buffer
			w := s.watcher(t, &out, io.Discard)
			w.message = message
			_, err := w.follow(t.Context())
			require.NoError(t, err)
			require.NotContains(t, out.String(), "old answer")
			require.Equal(t, 1, strings.Count(out.String(), "new answer"))
		})
	}
}

func TestARunThatWaitsShowsNothingFromBeforeIt(t *testing.T) {
	at := timestamppb.Now()
	run := func(state string) *prosav1.Run { return &prosav1.Run{Id: "r", State: state, SessionId: "s"} }
	s := &scriptedRuns{
		states:   []*prosav1.Run{run("queued"), run("done")},
		messages: [][]*prosav1.RunMessage{{{Id: 1, Body: "go on"}}, {{Id: 1, Body: "go on", StartedAt: at, Outcome: "done", TurnsBefore: new(int64(1))}}},
		turns:    []*prosav1.Turn{{Role: "assistant", Content: "from before", Ts: at}, {Role: "user", Content: "go on", Ts: at}, {Role: "assistant", Content: "new answer", Ts: at}},
	}
	var out bytes.Buffer
	_, err := s.watcher(t, &out, io.Discard).follow(t.Context())
	require.NoError(t, err)
	require.NotContains(t, out.String(), "from before")
	require.Contains(t, out.String(), "new answer")
}

func TestALongAnswerIsPrintedFromItsBeginning(t *testing.T) {
	at := timestamppb.Now()
	turns := []*prosav1.Turn{{Role: "assistant", Content: "old answer", Ts: at}, {Role: "user", Content: "go on", Ts: at}, {Role: "assistant", Content: "the first words", Ts: at}}
	for range 1200 {
		turns = append(turns, &prosav1.Turn{Role: "tool", Kind: "tool_result", ToolName: "Bash", Content: "ok", Ts: at})
	}
	turns = append(turns, &prosav1.Turn{Role: "assistant", Content: "the last words", Ts: at})
	watch := func(before *int64) (string, error) {
		s := &scriptedRuns{
			states:   []*prosav1.Run{{Id: "r", State: "done", SessionId: "s"}},
			messages: [][]*prosav1.RunMessage{{{Id: 1, Body: "go on", StartedAt: at, Outcome: "done", TurnsBefore: before}}},
			turns:    turns,
		}
		var out bytes.Buffer
		w := s.watcher(t, &out, io.Discard)
		w.message = opening
		_, err := w.follow(t.Context())
		return out.String(), err
	}
	out, err := watch(new(int64(1)))
	require.NoError(t, err)
	require.NotContains(t, out, "old answer")
	require.Contains(t, out, "the first words")
	require.Contains(t, out, "the last words")

	out, err = watch(nil)
	require.Contains(t, out, "the last words")
	require.ErrorContains(t, err, "prosa show s --remote", "a machine that does not say where, so the beginning is not found")
	_, err = watch(new(int64(5000)))
	require.ErrorContains(t, err, "not all that it said")
}

type takenSession struct {
	scriptedRuns
	asked []*prosav1.CreateRunRequest
}

func (s *takenSession) ListMachines(context.Context, *connect.Request[prosav1.ListMachinesRequest]) (*connect.Response[prosav1.ListMachinesResponse], error) {
	return connect.NewResponse(&prosav1.ListMachinesResponse{}), nil
}

func (s *takenSession) CreateRun(_ context.Context, req *connect.Request[prosav1.CreateRunRequest]) (*connect.Response[prosav1.CreateRunResponse], error) {
	s.asked = append(s.asked, req.Msg)
	return nil, connect.NewError(connect.CodeAlreadyExists, errors.New("this session belongs to run r1. Reply there"))
}

func TestContinueNeverTurnsIntoANewConversation(t *testing.T) {
	t.Setenv("PROSA_CONFIG_HOME", t.TempDir())
	s := &takenSession{}
	mux := http.NewServeMux()
	mux.Handle(prosav1connect.NewRunsServiceHandler(s))
	mux.Handle(prosav1connect.NewSessionsServiceHandler(s))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	require.NoError(t, rpc.SaveAuth(rpc.AuthFile{Server: srv.URL, DeviceID: "d", Token: "t"}))

	err := startRun(t.Context(), runFlags{goOn: "s", detach: true}, "more")
	require.ErrorContains(t, err, "belongs to run r1")
	require.ErrorContains(t, err, "--with")
	require.Len(t, s.asked, 1, "nothing else is tried")
	require.Equal(t, "s", s.asked[0].ResumeSessionId)
	require.Empty(t, s.asked[0].ContextSessionId)

	had := g
	t.Cleanup(func() { g = had })
	g.Profile = "work"
	require.ErrorContains(t, startRun(t.Context(), runFlags{goOn: "s", detach: true}, "more"), "its agent and profile")
	require.Len(t, s.asked, 1)
}

func TestOnlyClaudeCodeIsSaidToAsk(t *testing.T) {
	require.Contains(t, freedomOf("edit", "claude-code"), "asks before commands")
	require.Contains(t, freedomOf("edit", "codex"), "without asking")
	for _, all := range []string{freedomOf("edit", ""), newRunCmd().Long} {
		require.Contains(t, all, "Claude Code asks")
		require.Contains(t, all, "sandbox")
	}
}

func TestClosingAFolderSaysWhatIsStillOpen(t *testing.T) {
	c := func(folders ...string) *runner.Config { return &runner.Config{Folders: folders} }
	left, err := closeFolders(c("/w/code", "/w/notes"), []string{"/w/notes"})
	require.NoError(t, err)
	require.Empty(t, left)
	left, err = closeFolders(c("/w/code", "/w/code/shop"), []string{"/w/code/shop"})
	require.NoError(t, err)
	require.Contains(t, left, "may still work in /w/code/shop, because /w/code is open")
	left, err = closeFolders(c("/w/code", "/w/code/shop"), []string{"/w/code"})
	require.NoError(t, err)
	require.Contains(t, left, "may still work in /w/code/shop")
	left, err = closeFolders(c("/w/code", "/w/code/shop"), []string{"/w/code/shop", "/w/code"})
	require.NoError(t, err)
	require.Empty(t, left)
	_, err = closeFolders(c("/w/code"), []string{"/w/code/shop"})
	require.ErrorContains(t, err, "is open because /w/code is")
}
