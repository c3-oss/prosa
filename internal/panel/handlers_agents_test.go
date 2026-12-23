package panel

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
)

type fakeRuns struct {
	prosav1connect.UnimplementedRunsServiceHandler
	machines []*prosav1.Machine
	runs     []*prosav1.Run
	messages []*prosav1.RunMessage
	changes  []*prosav1.RunChange
	refuse   error
	created  *prosav1.CreateRunRequest
	replied  *prosav1.ReplyToRunRequest
	answered *prosav1.AnswerRunRequest
	control  *prosav1.ControlRunRequest
}

func (f *fakeRuns) ListMachines(context.Context, *connect.Request[prosav1.ListMachinesRequest]) (*connect.Response[prosav1.ListMachinesResponse], error) {
	return connect.NewResponse(&prosav1.ListMachinesResponse{Machines: f.machines}), nil
}

func (f *fakeRuns) ListRuns(context.Context, *connect.Request[prosav1.ListRunsRequest]) (*connect.Response[prosav1.ListRunsResponse], error) {
	return connect.NewResponse(&prosav1.ListRunsResponse{Runs: f.runs}), nil
}

func (f *fakeRuns) GetRun(_ context.Context, req *connect.Request[prosav1.GetRunRequest]) (*connect.Response[prosav1.GetRunResponse], error) {
	for _, r := range f.runs {
		if r.Id == req.Msg.Id {
			return connect.NewResponse(&prosav1.GetRunResponse{Run: r, Messages: f.messages, Changes: f.changes}), nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, errors.New("no run"))
}

func (f *fakeRuns) CreateRun(_ context.Context, req *connect.Request[prosav1.CreateRunRequest]) (*connect.Response[prosav1.CreateRunResponse], error) {
	f.created = req.Msg
	if f.refuse != nil {
		return nil, f.refuse
	}
	return connect.NewResponse(&prosav1.CreateRunResponse{Run: &prosav1.Run{Id: "new1"}}), nil
}

func (f *fakeRuns) ReplyToRun(_ context.Context, req *connect.Request[prosav1.ReplyToRunRequest]) (*connect.Response[prosav1.ReplyToRunResponse], error) {
	f.replied = req.Msg
	return connect.NewResponse(&prosav1.ReplyToRunResponse{}), nil
}

func (f *fakeRuns) AnswerRun(_ context.Context, req *connect.Request[prosav1.AnswerRunRequest]) (*connect.Response[prosav1.AnswerRunResponse], error) {
	f.answered = req.Msg
	return connect.NewResponse(&prosav1.AnswerRunResponse{}), f.refuse
}

func (f *fakeRuns) ControlRun(_ context.Context, req *connect.Request[prosav1.ControlRunRequest]) (*connect.Response[prosav1.ControlRunResponse], error) {
	f.control = req.Msg
	return connect.NewResponse(&prosav1.ControlRunResponse{}), nil
}

type oneSession struct {
	prosav1connect.UnimplementedSessionsServiceHandler
}

func (oneSession) Get(context.Context, *connect.Request[prosav1.GetRequest]) (*connect.Response[prosav1.GetResponse], error) {
	return connect.NewResponse(&prosav1.GetResponse{Session: &prosav1.Session{
		Id: "s-1", DeviceId: "dev-1", Agent: "claude-code", ProjectPath: "/work/dungeon", FirstPrompt: "Draw a map",
		StartedAt: timestamppb.Now(), LastActivityAt: timestamppb.Now(),
	}}), nil
}

func testMachine() *prosav1.Machine {
	return &prosav1.Machine{
		DeviceId: "dev-1", Name: "Workshop", Online: true, MaxFreedom: "edit", MaxCostRun: 5, LastSeen: timestamppb.Now(),
		Agents: []*prosav1.MachineAgent{
			{Name: "codex", Efforts: []string{"low"}, Problem: "Codex is not signed in on this machine. Run there: codex login"},
			{Name: "claude-code", Models: []string{"haiku"}, Efforts: []string{"low", "high"}},
		},
		Folders: []*prosav1.MachineFolder{{Path: "/work", Name: "work"}, {Path: "/work/dungeon", Name: "dungeon", Git: true}},
	}
}

func newAgentsPanel(t *testing.T, f *fakeRuns) *Panel {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(prosav1connect.NewRunsServiceHandler(f))
	mux.Handle(prosav1connect.NewSessionsServiceHandler(oneSession{}))
	upstream := httptest.NewServer(mux)
	t.Cleanup(upstream.Close)
	p, err := New(Config{
		ServerURL: upstream.URL, AdminToken: "secret", ListenAddr: ":0", PublicBaseURL: "http://panel.test",
		CookieKey: strings.Repeat("0123456789abcdef", 4), OwnerEmails: []string{"owner@example.com"},
	})
	require.NoError(t, err)
	return p
}

func postForm(t *testing.T, p *Panel, path string, form url.Values, script bool) *httptest.ResponseRecorder {
	t.Helper()
	cookie := cookieFor(t, p, "owner@example.com")
	probe := httptest.NewRequest(http.MethodGet, "/", nil)
	probe.AddCookie(cookie)
	if form.Get("csrf") != "stolen" {
		form.Set("csrf", p.csrfFromRequest(probe))
	}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if script {
		req.Header.Set("HX-Request", "true")
	}
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	return rec
}

func TestAgentsPageStartsWithTheLeastFreedom(t *testing.T) {
	last := &prosav1.Run{Id: "r1", DeviceId: "dev-1", Agent: "claude-code", Folder: "/work/dungeon", Model: "haiku", Freedom: "edit", State: "done", Title: "Fix <b>", UpdatedAt: timestamppb.Now(), CreatedAt: timestamppb.Now()}
	body := getPage(t, newAgentsPanel(t, &fakeRuns{machines: []*prosav1.Machine{testMachine()}, runs: []*prosav1.Run{last}}), "/agents")
	require.Contains(t, body, `value="look" checked`)
	require.Contains(t, body, `value="full" disabled`)
	require.Contains(t, body, "Not allowed on Workshop.")
	require.Contains(t, body, `value="dev-1|/work/dungeon" selected`, "the last project")
	require.Contains(t, body, `value="haiku" selected`)
	require.Contains(t, body, "Fix &lt;b&gt;")
	require.Contains(t, body, "codex login")
}

func TestAgentsPageWithoutMachinesSaysHowToStart(t *testing.T) {
	body := getPage(t, newAgentsPanel(t, &fakeRuns{}), "/agents")
	require.Contains(t, body, "prosa runner on ~/code")
	require.NotContains(t, body, "run-prompt")
}

func TestStartingARunNeedsTheFormOfThePanel(t *testing.T) {
	f := &fakeRuns{machines: []*prosav1.Machine{testMachine()}}
	p := newAgentsPanel(t, f)
	form := url.Values{"prompt": {"Fix it"}, "project": {"dev-1|/work/dungeon"}, "agent": {"claude-code"}, "freedom": {"edit"}, "limit": {"2.5"}, "request": {"q1"}}
	form.Set("csrf", "stolen")
	require.Equal(t, http.StatusForbidden, postForm(t, p, "/agents/start", form, false).Code)
	require.Nil(t, f.created)

	form.Del("csrf") // postForm puts in the right one
	rec := postForm(t, p, "/agents/start", form, false)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Equal(t, "/agents/runs/new1", rec.Header().Get("Location"))
	require.Equal(t, "owner@example.com", f.created.AskedBy)
	require.Equal(t, "/work/dungeon", f.created.Folder)
	require.Equal(t, "edit", f.created.Freedom)
	require.InDelta(t, 2.5, f.created.LimitUsd, 0.001)
	require.Equal(t, "q1", f.created.RequestId)

	f.refuse = connect.NewError(connect.CodeFailedPrecondition, errors.New("this machine allows up to $5.00 per run"))
	rec = postForm(t, p, "/agents/start", form, false)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	require.Contains(t, rec.Body.String(), "This machine allows up to $5.00 per run.")
	require.Contains(t, rec.Body.String(), ">Fix it</textarea>", "what was written stays")
}

func TestGoingOnWithASession(t *testing.T) {
	f := &fakeRuns{machines: []*prosav1.Machine{testMachine()}}
	p := newAgentsPanel(t, f)
	require.Contains(t, getPage(t, p, "/agents?session=s-1"), "Goes on in the same session")

	form := url.Values{"prompt": {"More"}, "project": {"dev-1|/work/dungeon"}, "agent": {"claude-code"}, "freedom": {"look"}, "session": {"s-1"}}
	postForm(t, p, "/agents/start", form, false)
	require.Equal(t, "s-1", f.created.ResumeSessionId)
	require.Empty(t, f.created.ContextSessionId)

	form.Set("agent", "codex")
	postForm(t, p, "/agents/start", form, false)
	require.Empty(t, f.created.ResumeSessionId)
	require.Equal(t, "s-1", f.created.ContextSessionId, "another agent gets it as text")
}

func TestGoingOnElsewhereNeverGuessesTheProject(t *testing.T) {
	m := testMachine()
	at := func(remote string) *composer {
		return newComposer(url.Values{}, []*prosav1.Machine{m}, newRunSource(&prosav1.Session{
			Id: "s-9", Agent: "claude-code", DeviceId: "dev-2", Model: "claude-haiku-4-5", ProjectPath: "/home/marlow/there", ProjectRemote: remote,
		}), nil)
	}
	c := at("git@example.com:marlow/other.git")
	require.True(t, c.Source.Elsewhere)
	require.Empty(t, c.folder)
	_, err := c.request(url.Values{"project": {""}, "prompt": {"Go on"}}, "marlow")
	require.ErrorContains(t, err, "choose a project")

	c = at("git@example.com:marlow/dungeon.git")
	require.Equal(t, "/work/dungeon", c.folder)
	require.True(t, slices.ContainsFunc(c.Models, func(o option) bool { return o.Value == "claude-haiku-4-5" && o.Selected }), "the model stays the same")
}

func TestRunPageAsksAndAnswers(t *testing.T) {
	run := &prosav1.Run{
		Id: "r1", DeviceId: "dev-1", Agent: "claude-code", Folder: "/work/dungeon", Freedom: "edit", State: "waiting", Title: "Fix", OwnCopy: true,
		UpdatedAt: timestamppb.Now(), CreatedAt: timestamppb.Now(),
		Question: &prosav1.RunQuestion{Id: "7-1", Kind: "permission", Title: "Run the tests", Detail: "npm test </pre><script>x()</script>", Rule: "commands that begin with npm test"},
	}
	f := &fakeRuns{machines: []*prosav1.Machine{testMachine()}, runs: []*prosav1.Run{run}, messages: []*prosav1.RunMessage{{Body: "Fix the door", CreatedAt: timestamppb.Now(), AskedBy: "owner@example.com"}}}
	p := newAgentsPanel(t, f)
	body := getPage(t, p, "/agents/runs/r1")
	require.Contains(t, body, "Fix the door", "what was asked shows before the transcript has it")
	require.Contains(t, body, "npm test &lt;/pre&gt;")
	require.Contains(t, body, "Always allow commands that begin with npm test")

	require.Equal(t, http.StatusNoContent, postForm(t, p, "/agents/runs/r1/answer", url.Values{"question": {"7-1"}, "allow": {"always"}}, true).Code)
	require.True(t, f.answered.Allow && f.answered.Always)
	postForm(t, p, "/agents/runs/r1/answer", url.Values{"question": {"7-1"}, "allow": {""}, "note": {"No"}}, true)
	require.False(t, f.answered.Allow || f.answered.Always)
	require.Equal(t, "No", f.answered.Note)

	f.refuse = connect.NewError(connect.CodeFailedPrecondition, errors.New("this question has been answered already"))
	rec := postForm(t, p, "/agents/runs/r1/answer", url.Values{"question": {"7-1"}, "allow": {"yes"}}, true)
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Contains(t, rec.Body.String(), "This question has been answered already.")

	require.Equal(t, http.StatusNotFound, postForm(t, p, "/agents/runs/r1/explode", url.Values{}, true).Code)
	require.Nil(t, f.control)
}

func TestRunPageShowsWhatChanged(t *testing.T) {
	run := &prosav1.Run{
		Id: "r1", DeviceId: "dev-1", Agent: "claude-code", Folder: "/work/dungeon", Freedom: "full", State: "done", Review: "open", Title: "Fix", OwnCopy: true, FilesChanged: 1, LinesAdded: 1,
		UpdatedAt: timestamppb.Now(), CreatedAt: timestamppb.Now(),
	}
	f := &fakeRuns{machines: []*prosav1.Machine{testMachine()}, runs: []*prosav1.Run{run}, changes: []*prosav1.RunChange{{Path: "door.go", Kind: "changed", Added: 1, Patch: "@@ -1,2 +1,3 @@\n a\n+<i>b</i>\n c\n"}}}
	p := newAgentsPanel(t, f)
	body := getPage(t, p, "/agents/runs/r1")
	require.Contains(t, body, "Keep the changes")
	require.Contains(t, body, "&lt;i&gt;b&lt;/i&gt;")
	require.NotContains(t, body, `value="full"`, "full freedom does not carry over")

	run.Activity = "Bringing the changes into the project"
	require.NotContains(t, getPage(t, p, "/agents/runs/r1"), "Keep the changes", "it is decided")
}

func TestAnswersOfReadsOneForEachQuestion(t *testing.T) {
	form := url.Values{"other-0": {""}, "answer-1": {"a", "b"}, "other-1": {"c"}, "other-2": {"mine"}}
	require.Equal(t, []string{"", "a, b, c", "mine"}, answersOf(form))
}

func TestPendingGroupsLeaveOutWhatTheTranscriptHas(t *testing.T) {
	at := timestamppb.New(time.Now())
	messages := []*prosav1.RunMessage{{Body: "Go  on", Outcome: "done"}, {Body: "Go on", StartedAt: at}, {Body: "Then stop"}}
	turns := []*prosav1.Turn{{Role: "user", Content: "Go on\n"}, {Role: "assistant", Content: "Go on"}}
	out := pendingGroups(messages, turns, true)
	require.Len(t, out, 2)
	require.Contains(t, string(out[0].Turn.Body), "Go on")
	require.Contains(t, string(out[1].Turn.Body), "Then stop")
}

func TestAMessageThatWasNotSentStaysInSight(t *testing.T) {
	at := timestamppb.Now()
	run := &prosav1.Run{
		Id: "r1", DeviceId: "dev-1", Agent: "claude-code", Folder: "/work/dungeon", Freedom: "edit", State: "failed", Title: "Fix", SessionId: "s1", Error: "Overloaded.",
		UpdatedAt: at, CreatedAt: at,
	}
	messages := []*prosav1.RunMessage{
		{Body: "Fix", Outcome: "failed", StartedAt: at, CreatedAt: at},
		{Body: "And the lamp", Outcome: "stopped", Error: "Your last message was not sent, because the run ended before it.", CreatedAt: at},
	}
	out := pendingGroups(messages, nil, false)
	require.Len(t, out, 1)
	require.Contains(t, string(out[0].Turn.Body), "And the lamp")
	_, say := runNews(runLine{Run: run}, messages)
	require.Equal(t, "Overloaded. Your last message was not sent, because the run ended before it. Send it again if you still want it.", say.Text)
	require.Contains(t, askedLines(messages)[1].How, "not sent")
}

func TestParsePatchNumbersLines(t *testing.T) {
	lines := parsePatch("@@ -4,3 +4,3 @@ func open()\n a\n-b\n+c\n\n\\ No newline at end of file\n")
	require.Equal(t, diffLine{Kind: "@", Text: "func open()"}, lines[0])
	require.Equal(t, diffLine{Kind: " ", Old: "4", New: "4", Text: "a"}, lines[1])
	require.Equal(t, diffLine{Kind: "-", Old: "5", Text: "b"}, lines[2])
	require.Equal(t, diffLine{Kind: "+", New: "5", Text: "c"}, lines[3])
	require.Equal(t, "6", lines[4].New)
}
