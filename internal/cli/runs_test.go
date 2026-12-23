package cli

import (
	"bytes"
	"context"
	"errors"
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
		require.Equal(t, want, answerFrom(run, []string{words}), words)
	}
	run.Question.Kind = "choice"
	run.Question.Choices = []*prosav1.RunChoice{{Options: []*prosav1.RunOption{{Label: "Longer"}, {Label: "Higher"}}}}
	require.Equal(t, []string{"Higher"}, answerFrom(run, []string{"2"}).Answers)
	require.Equal(t, []string{"a bit of both"}, answerFrom(run, []string{"a", "bit of", "both"}).Answers)
	require.Equal(t, []string{"3"}, answerFrom(run, []string{"3"}).Answers)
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
	turns    []*prosav1.Turn
	answered *prosav1.AnswerRunRequest
}

func (s *scriptedRuns) GetRun(context.Context, *connect.Request[prosav1.GetRunRequest]) (*connect.Response[prosav1.GetRunResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run := s.states[0]
	if len(s.states) > 1 && (run == nil || run.Question == nil || s.answered != nil) {
		s.states = s.states[1:]
	}
	if run == nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("restarting"))
	}
	return connect.NewResponse(&prosav1.GetRunResponse{Run: run}), nil
}

func (s *scriptedRuns) AnswerRun(_ context.Context, req *connect.Request[prosav1.AnswerRunRequest]) (*connect.Response[prosav1.AnswerRunResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answered = req.Msg
	return connect.NewResponse(&prosav1.AnswerRunResponse{}), nil
}

func (s *scriptedRuns) Get(_ context.Context, req *connect.Request[prosav1.GetRequest]) (*connect.Response[prosav1.GetResponse], error) {
	turns := s.turns
	if !req.Msg.TurnTail {
		turns = turns[min(int(req.Msg.TurnOffset), len(turns)):]
	}
	return connect.NewResponse(&prosav1.GetResponse{Session: &prosav1.Session{Id: "s"}, Turns: turns, TotalTurns: int64(len(s.turns))}), nil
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
	mux := http.NewServeMux()
	mux.Handle(prosav1connect.NewRunsServiceHandler(s))
	mux.Handle(prosav1connect.NewSessionsServiceHandler(s))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	var out, status bytes.Buffer
	lines := make(chan string, 1)
	lines <- "early" // typed before there was a question
	w := &watcher{r: &remoteRuns{runs: rpc.Runs(srv.URL, "t"), sessions: rpc.Sessions(srv.URL, "t")}, out: &out, status: &status, id: "r", next: -1, lines: lines}
	go func() {
		time.Sleep(3 * watchEvery)
		lines <- "yes"
	}()
	got, err := w.follow(t.Context())
	require.NoError(t, err)
	require.Equal(t, "done", got.State)
	require.Equal(t, 1, strings.Count(out.String(), "one answer"))
	require.NotContains(t, out.String(), "hello", "the person knows what they wrote")
	require.Contains(t, status.String(), "Run the tests")
	require.NotContains(t, status.String(), "\x1b", "a command cannot draw on the terminal")
	require.True(t, s.answered.Allow)
}
