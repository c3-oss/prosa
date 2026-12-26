package panel

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/runs"
)

type fakeRuns struct {
	prosav1connect.UnimplementedRunsServiceHandler
	machines []*prosav1.Machine
	runs     []*prosav1.Run
	messages []*prosav1.RunMessage
	changes  []*prosav1.RunChange
	refuse   error
	created  *prosav1.CreateRunRequest
	changed  *prosav1.ChangeRunRequest
	replied  *prosav1.ReplyToRunRequest
	answered *prosav1.AnswerRunRequest
	control  *prosav1.ControlRunRequest
}

func (f *fakeRuns) ListMachines(context.Context, *connect.Request[prosav1.ListMachinesRequest]) (*connect.Response[prosav1.ListMachinesResponse], error) {
	return connect.NewResponse(&prosav1.ListMachinesResponse{Machines: f.machines}), nil
}

func (f *fakeRuns) ListRuns(_ context.Context, req *connect.Request[prosav1.ListRunsRequest]) (*connect.Response[prosav1.ListRunsResponse], error) {
	var out []*prosav1.Run
	for _, run := range f.runs {
		if (req.Msg.SessionId == "" || req.Msg.SessionId == run.SessionId) && (len(req.Msg.States) == 0 || slices.Contains(req.Msg.States, run.State)) && (!req.Msg.NeedsYou || runs.NeedsYou(run.State, run.Review)) && len(out) < int(req.Msg.Limit) {
			out = append(out, run)
		}
	}
	return connect.NewResponse(&prosav1.ListRunsResponse{Runs: out}), nil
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

func (f *fakeRuns) ChangeRun(_ context.Context, req *connect.Request[prosav1.ChangeRunRequest]) (*connect.Response[prosav1.ChangeRunResponse], error) {
	f.changed = req.Msg
	return connect.NewResponse(&prosav1.ChangeRunResponse{Run: &prosav1.Run{Id: req.Msg.Id}}), f.refuse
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
	turns int64
}

func (s oneSession) Get(_ context.Context, req *connect.Request[prosav1.GetRequest]) (*connect.Response[prosav1.GetResponse], error) {
	var turns []*prosav1.Turn
	from := req.Msg.TurnOffset
	if req.Msg.TurnTail {
		from = s.turns - int64(req.Msg.TurnLimit)
	}
	for i := max(0, from); i < s.turns && len(turns) < int(req.Msg.TurnLimit); i++ {
		turns = append(turns, &prosav1.Turn{Role: "assistant", Kind: "message", Content: fmt.Sprintf("turn number %d.", i), Ts: timestamppb.Now()})
	}
	return connect.NewResponse(&prosav1.GetResponse{Turns: turns, TotalTurns: s.turns, Session: &prosav1.Session{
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
		Folders: []*prosav1.MachineFolder{{Path: "/work", Name: "work"}, {Path: "/work/dungeon", Name: "dungeon", Git: true, Branch: "main"}},
	}
}

func newAgentsPanel(t *testing.T, f *fakeRuns) *Panel { return newAgentsPanelWith(t, f, oneSession{}) }

func newAgentsPanelWith(t *testing.T, f *fakeRuns, sessions oneSession) *Panel {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(prosav1connect.NewRunsServiceHandler(f))
	mux.Handle(prosav1connect.NewSessionsServiceHandler(sessions))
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

func TestANewRunStartsWithTheLeastFreedom(t *testing.T) {
	last := &prosav1.Run{Id: "r1", DeviceId: "dev-1", Agent: "claude-code", Folder: "/work/dungeon", Model: "haiku", Freedom: "edit", State: "done", Title: "Fix <b>", UpdatedAt: timestamppb.Now(), CreatedAt: timestamppb.Now()}
	body := getPage(t, newAgentsPanel(t, &fakeRuns{machines: []*prosav1.Machine{testMachine()}, runs: []*prosav1.Run{last}}), "/agents/runs/new")
	require.Contains(t, body, `value="look" checked`)
	require.Contains(t, body, `value="full" disabled`)
	require.Contains(t, body, "For <b>Full access</b> on Workshop, run there: <code>prosa runner on --freedom full</code>")
	require.Contains(t, body, `value="dev-1|/work/dungeon" selected`, "the last project")
	require.Contains(t, body, `value="haiku" selected`)
	f := &fakeRuns{machines: []*prosav1.Machine{testMachine()}, runs: []*prosav1.Run{last}}
	require.Contains(t, getPage(t, newAgentsPanel(t, f), "/agents/runs"), "Fix &lt;b&gt;")
	require.Contains(t, getPage(t, newAgentsPanel(t, f), "/agents/machines"), "codex login")
}

// A new machine lets agents only look. Whoever wants more reads what to run there.
func TestAMachineThatOnlyLooksSaysHowToAllowMore(t *testing.T) {
	m := testMachine()
	m.MaxFreedom = "look"
	run := &prosav1.Run{Id: "r1", DeviceId: "dev-1", Agent: "claude-code", Folder: "/work/dungeon", Freedom: "look", State: "done", Title: "Map", UpdatedAt: timestamppb.Now(), CreatedAt: timestamppb.Now()}
	p := newAgentsPanel(t, &fakeRuns{machines: []*prosav1.Machine{m}, runs: []*prosav1.Run{run}})
	body := getPage(t, p, "/agents/runs/new")
	for _, f := range []string{"edit", "full"} {
		require.Contains(t, body, `value="`+f+`" disabled`)
	}
	const how = "For <b>Can edit</b> on Workshop, run there: <code>prosa runner on --freedom edit</code>. For <b>Full access</b>, end it with <code>full</code>."
	require.Equal(t, 1, strings.Count(body, how))
	body = getPage(t, p, "/agents/runs/r1")
	require.NotContains(t, body, `name="freedom" value="edit"`)
}

func TestWithoutMachinesTheRunsLeadToAddingOne(t *testing.T) {
	p := newAgentsPanel(t, &fakeRuns{})
	require.Contains(t, getPage(t, p, "/agents/runs"), `href="/agents/machines/new" data-dialog`)
	body := getPage(t, p, "/agents/machines/new")
	require.Contains(t, body, "prosa runner on ~/code")
	require.Contains(t, body, "prosa runner on --freedom edit")
	require.NotContains(t, body, "run-prompt")
}

func TestStartingARunNeedsTheFormOfThePanel(t *testing.T) {
	f := &fakeRuns{machines: []*prosav1.Machine{testMachine()}}
	p := newAgentsPanel(t, f)
	form := url.Values{"prompt": {"Fix it"}, "project": {"dev-1|/work/dungeon"}, "agent": {"claude-code"}, "freedom": {"edit"}, "limit": {"2.5"}, "request": {"q1"}}
	form.Set("csrf", "stolen")
	require.Equal(t, http.StatusForbidden, postForm(t, p, "/agents/runs/new", form, false).Code)
	require.Nil(t, f.created)

	form.Del("csrf") // postForm puts in the right one
	rec := postForm(t, p, "/agents/runs/new", form, false)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Equal(t, "/agents/runs/new1", rec.Header().Get("Location"))
	require.Equal(t, "owner@example.com", f.created.AskedBy)
	require.Equal(t, "/work/dungeon", f.created.Folder)
	require.Equal(t, "edit", f.created.Freedom)
	require.InDelta(t, 2.5, f.created.LimitUsd, 0.001)
	require.Equal(t, "q1", f.created.RequestId)

	f.refuse = connect.NewError(connect.CodeFailedPrecondition, errors.New("this machine allows up to $5.00 per run"))
	rec = postForm(t, p, "/agents/runs/new", form, false)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	require.Contains(t, rec.Body.String(), "This machine allows up to $5.00 per run.")
	require.Contains(t, rec.Body.String(), ">Fix it</textarea>", "what was written stays")
}

func TestGoingOnWithASession(t *testing.T) {
	f := &fakeRuns{machines: []*prosav1.Machine{testMachine()}}
	p := newAgentsPanel(t, f)
	require.Contains(t, getPage(t, p, "/agents/runs/new?session=s-1"), "Goes on in the same session")

	form := url.Values{"prompt": {"More"}, "project": {"dev-1|/work/dungeon"}, "agent": {"claude-code"}, "freedom": {"look"}, "session": {"s-1"}, "goes": {"same"}}
	postForm(t, p, "/agents/runs/new", form, false)
	require.Equal(t, "s-1", f.created.ResumeSessionId)
	require.Empty(t, f.created.ContextSessionId)

	form.Set("agent", "codex")
	form.Set("goes", "new")
	postForm(t, p, "/agents/runs/new", form, false)
	require.Empty(t, f.created.ResumeSessionId)
	require.Equal(t, "s-1", f.created.ContextSessionId, "another agent gets it as text")
}

func TestTwoFoldersNeverReadTheSame(t *testing.T) {
	t.Parallel()
	labels := func(paths ...string) []string {
		m := &prosav1.Machine{DeviceId: "dev-1", Name: "Workshop", Online: true}
		for _, p := range paths {
			m.Folders = append(m.Folders, &prosav1.MachineFolder{Path: p, Name: path.Base(p), Git: true})
		}
		var out []string
		for _, o := range newComposer(i18n.English, url.Values{}, []*prosav1.Machine{m}, nil, nil).Projects[0].Options {
			out = append(out, o.Label)
		}
		return out
	}
	require.Equal(t, []string{"map", "shop, in a", "shop, in b"}, labels("/work/a/shop", "/work/b/shop", "/work/map"))
	require.Equal(t, []string{"shop, in client-a/src", "shop, in client-b/src", "shop, in tools"},
		labels("/work/client-a/src/shop", "/work/client-b/src/shop", "/work/tools/shop"))
	require.Equal(t, []string{"shop, in old/work", "shop, in /work"}, labels("/old/work/shop", "/work/shop"))
	require.Equal(t, []string{"shop, in ana/code", "shop, in bea/code"}, labels("/home/ana/code/shop", "/home/bea/code/shop"))
	require.Equal(t, []string{"shop, in /", "shop, in work"}, labels("/work/shop", "/shop"))

	one, two := testMachine(), testMachine()
	one.DeviceId, two.DeviceId = "aaaaaaaa11", "bbbbbbbb22"
	projects := newComposer(i18n.English, url.Values{}, []*prosav1.Machine{one, two}, nil, nil).Projects
	require.Equal(t, []string{"Workshop (aaaaaaaa)", "Workshop (bbbbbbbb)"}, []string{projects[0].Label, projects[1].Label})
}

// A form does what it said, or nothing.
func TestAContinuationNeverTurnsIntoANewConversation(t *testing.T) {
	f := &fakeRuns{machines: []*prosav1.Machine{testMachine()}}
	p := newAgentsPanel(t, f)
	require.Contains(t, getPage(t, p, "/agents/runs/new?session=s-1"), `name="goes" value="same"`)
	form := url.Values{"prompt": {"More"}, "project": {"dev-1|/work/dungeon"}, "agent": {"claude-code"}, "freedom": {"look"}, "session": {"s-1"}, "goes": {"same"}}

	// Another tab was faster, so the server has to say no.
	f.runs = []*prosav1.Run{{Id: "r1", DeviceId: "dev-1", Agent: "claude-code", Folder: "/work/dungeon", State: "running", SessionId: "s-1", CreatedAt: timestamppb.Now(), UpdatedAt: timestamppb.Now()}}
	f.refuse = connect.NewError(connect.CodeAlreadyExists, errors.New("this session belongs to run r1. Reply there"))
	rec := postForm(t, p, "/agents/runs/new", form, false)
	require.Equal(t, "s-1", f.created.ResumeSessionId, "the same request again still gets its run")
	require.Empty(t, f.created.ContextSessionId)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	require.Contains(t, rec.Body.String(), ">More</textarea>")
	require.Contains(t, rec.Body.String(), "This session belongs to run r1. Reply there.")
	require.Contains(t, rec.Body.String(), `That session belongs to <a href="/agents/runs/r1">a run</a>.`)
	require.Contains(t, rec.Body.String(), "Starts a new session")
	require.Contains(t, rec.Body.String(), `name="goes" value="new"`, "and the next press means that")
	f.refuse = nil
	form.Set("goes", "new")
	postForm(t, p, "/agents/runs/new", form, false)
	require.Equal(t, "s-1", f.created.ContextSessionId)

	// Without a script the settings can be others than the page was drawn for.
	f.created, f.runs = nil, nil
	form.Set("goes", "same")
	form.Set("agent", "codex")
	require.Contains(t, postForm(t, p, "/agents/runs/new", form, false).Body.String(), "The settings changed with what you chose.")
	form.Del("goes")
	require.Equal(t, http.StatusUnprocessableEntity, postForm(t, p, "/agents/runs/new", form, false).Code)
	require.Nil(t, f.created)
}

func TestChangingASavedRunIsNotANewOne(t *testing.T) {
	saved := &prosav1.Run{
		Id: "r1", DeviceId: "dev-1", Agent: "claude-code", Folder: "/work/dungeon", Freedom: "edit", State: "saved", Title: "Go on", LimitUsd: 2,
		SessionId: "s-1", ResumeSessionId: "s-1", CreatedAt: timestamppb.Now(), UpdatedAt: timestamppb.Now(),
	}
	f := &fakeRuns{machines: []*prosav1.Machine{testMachine()}, runs: []*prosav1.Run{saved}, messages: []*prosav1.RunMessage{{Body: "Go on", CreatedAt: timestamppb.Now()}}}
	p := newAgentsPanel(t, f)
	require.Contains(t, getPage(t, p, "/agents/runs/r1"), `href="/agents/runs/new?change=r1" data-dialog`)
	page := getPage(t, p, "/agents/runs/new?change=r1")
	require.Contains(t, page, `name="change" value="r1"`)
	require.Contains(t, page, "Goes on in the same session")
	require.Contains(t, page, `value="edit" checked`)
	require.Contains(t, page, ">Go on</textarea>")

	form := url.Values{
		"prompt": {"Go on, and test it"}, "project": {"dev-1|/work/dungeon"}, "agent": {"claude-code"}, "freedom": {"edit"},
		"session": {"s-1"}, "goes": {"same"}, "change": {"r1"}, "request": {"q2"}, "then": {"save"},
	}
	require.Equal(t, http.StatusSeeOther, postForm(t, p, "/agents/runs/new", form, false).Code)
	require.Nil(t, f.created, "there is one run, the one that was saved")
	require.Equal(t, "r1", f.changed.Id)
	require.Equal(t, "s-1", f.changed.Run.ResumeSessionId)
	require.True(t, f.changed.Run.SaveOnly)

	// Somebody else may change it first. Sending it again says that this is meant.
	require.Contains(t, page, `name="seen" value="`+saved.UpdatedAt.AsTime().Format(time.RFC3339Nano)+`"`)
	was := saved.UpdatedAt
	form.Set("seen", was.AsTime().Format(time.RFC3339Nano))
	saved.UpdatedAt = timestamppb.New(was.AsTime().Add(time.Minute))
	f.refuse = connect.NewError(connect.CodeAborted, errors.New("somebody changed this run in the meantime. Look at it before you save yours over it"))
	again := postForm(t, p, "/agents/runs/new", form, false).Body.String()
	require.True(t, was.AsTime().Equal(f.changed.Seen.AsTime()))
	require.Contains(t, again, "Somebody changed this run in the meantime.")
	require.Contains(t, again, ">Go on, and test it</textarea>")
	require.Contains(t, again, `name="seen" value="`+saved.UpdatedAt.AsTime().Format(time.RFC3339Nano)+`"`)

	// By the time it is sent, the run may have started or may be gone.
	saved.State = "queued"
	f.refuse = connect.NewError(connect.CodeFailedPrecondition, errors.New("this run has started already"))
	rec := postForm(t, p, "/agents/runs/new", form, false)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	require.Contains(t, rec.Body.String(), "This run has started already.")
	require.Contains(t, rec.Body.String(), ">Go on, and test it</textarea>")
	require.NotContains(t, rec.Body.String(), `name="change"`, "the next try is a run of its own")
	f.runs, f.refuse = nil, connect.NewError(connect.CodeNotFound, errors.New("no run"))
	rec = postForm(t, p, "/agents/runs/new", form, false)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	require.Contains(t, rec.Body.String(), ">Go on, and test it</textarea>")
}

func TestChangingASavedRunShowsTheRepliesBehindIt(t *testing.T) {
	saved := &prosav1.Run{
		Id: "r1", DeviceId: "dev-1", Agent: "claude-code", Folder: "/work/dungeon", Freedom: "look", State: "saved", Title: "Look",
		CreatedAt: timestamppb.Now(), UpdatedAt: timestamppb.Now(),
	}
	f := &fakeRuns{machines: []*prosav1.Machine{testMachine()}, runs: []*prosav1.Run{saved}, messages: []*prosav1.RunMessage{
		{Body: "Find the trap", Freedom: "look"}, {Body: "Then <b>disarm</b> it", Freedom: "edit"},
	}}
	page := getPage(t, newAgentsPanel(t, f), "/agents/runs/new?change=r1")
	require.Contains(t, page, ">Find the trap</textarea>")
	require.Contains(t, page, "These replies wait behind it and stay as they are:")
	require.Contains(t, page, "Then &lt;b&gt;disarm&lt;/b&gt; it<br><small>can edit</small>")
	f.messages = f.messages[:1]
	require.NotContains(t, getPage(t, newAgentsPanel(t, f), "/agents/runs/new?change=r1"), "wait behind it")
}

// The session of a run is its own, so another run gets it as text.
func TestRunningAgainKnowsWhatWasSaid(t *testing.T) {
	old := &prosav1.Run{
		Id: "r1", DeviceId: "dev-1", Agent: "claude-code", Folder: "/work/dungeon", Freedom: "full", State: "done", Title: "Go on",
		SessionId: "s-1", ResumeSessionId: "s-1", CreatedAt: timestamppb.Now(), UpdatedAt: timestamppb.Now(),
	}
	f := &fakeRuns{machines: []*prosav1.Machine{testMachine()}, runs: []*prosav1.Run{old}, messages: []*prosav1.RunMessage{{Body: "Go on", CreatedAt: timestamppb.Now()}}}
	p := newAgentsPanel(t, f)
	page := getPage(t, p, "/agents/runs/new?again=r1")
	require.Contains(t, page, "Starts a new session that knows what was said in")
	require.Contains(t, page, `value="look" checked`, "full freedom was for one time")
	postForm(t, p, "/agents/runs/new", url.Values{"prompt": {"Go on"}, "project": {"dev-1|/work/dungeon"}, "agent": {"claude-code"}, "freedom": {"look"}, "session": {"s-1"}, "goes": {"new"}}, false)
	require.Empty(t, f.created.ResumeSessionId)
	require.Equal(t, "s-1", f.created.ContextSessionId)
}

// The page said "in a copy" about another project than the one that is sent.
func TestNothingStartsOnTermsThatNobodySaw(t *testing.T) {
	f := &fakeRuns{machines: []*prosav1.Machine{testMachine()}}
	p := newAgentsPanel(t, f)
	require.Contains(t, getPage(t, p, "/agents/runs/settings?project=dev-1|/work/dungeon&agent=claude-code"), `name="terms" value="copy asks"`)
	form := url.Values{"prompt": {"Tidy up"}, "project": {"dev-1|/work"}, "agent": {"claude-code"}, "freedom": {"edit"}, "terms": {"copy asks"}}
	rec := postForm(t, p, "/agents/runs/new", form, false)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	require.Nil(t, f.created)
	require.Contains(t, rec.Body.String(), "The settings changed with what you chose.")
	require.Contains(t, rec.Body.String(), "Changes files right in the project.")
	require.Contains(t, rec.Body.String(), `name="terms" value="project asks"`, "so the next press starts it")

	form.Set("freedom", "look")
	require.Equal(t, http.StatusSeeOther, postForm(t, p, "/agents/runs/new", form, false).Code, "looking is the same everywhere")
}

func TestGoingOnElsewhereNeverGuessesTheProject(t *testing.T) {
	m := testMachine()
	at := func(remote string) *composer {
		return newComposer(i18n.English, url.Values{}, []*prosav1.Machine{m}, newRunSource(i18n.English, &prosav1.Session{
			Id: "s-9", Agent: "claude-code", DeviceId: "dev-2", Model: "claude-haiku-4-5", ProjectPath: "/home/marlow/there", ProjectRemote: remote,
		}), nil)
	}
	c := at("git@example.com:marlow/other.git")
	require.True(t, c.Source.Elsewhere)
	require.Empty(t, c.folder)
	_, err := c.request(url.Values{"project": {""}, "prompt": {"Go on"}}, "marlow")
	require.ErrorContains(t, err, "Choose a project")

	const remote = "git@example.com:marlow/dungeon.git"
	require.Empty(t, at(remote).folder, "the same name is not the same project")
	m.Folders[1].Remote = "https://example.com/somebody-else/dungeon"
	require.Empty(t, at(remote).folder)
	m.Folders[1].Remote = "https://example.com/marlow/dungeon"
	m.Folders = append(m.Folders, &prosav1.MachineFolder{Path: "/work/copy", Name: "copy", Git: true, Remote: remote})
	require.Empty(t, at(remote).folder, "there are two, and only a person knows which one")
	m.Folders = m.Folders[:2]
	c = at(remote)
	require.Equal(t, "/work/dungeon", c.folder)
	require.True(t, slices.ContainsFunc(c.Models, func(o option) bool { return o.Value == "claude-haiku-4-5" && o.Selected }), "the model stays the same")
}

func TestTheFormNeverTurnsAChoiceIntoAnother(t *testing.T) {
	p := newAgentsPanel(t, &fakeRuns{machines: []*prosav1.Machine{testMachine()}})
	page := getPage(t, p, "/agents/runs/settings?project=dev-1|/away/closed&agent=claude-code&freedom=edit&limit=1")
	require.Contains(t, page, "closed is not open to agents any more")
	require.Contains(t, page, `<option value="" selected>Choose one</option>`)
	page = getPage(t, p, "/agents/runs/settings?project=&agent=claude-code")
	require.Contains(t, page, `<option value="" selected>Choose one</option>`, "it is still not chosen")

	page = getPage(t, p, "/agents/runs/settings?project=dev-1|/work/dungeon&agent=codex&model=haiku&effort=high&freedom=edit&limit=1")
	require.NotContains(t, page, `value="haiku"`, "a model stays with its agent")
	require.Contains(t, page, `value="edit" checked`)
	require.Contains(t, page, `value="1"`)
	require.Contains(t, getPage(t, p, "/agents/runs/settings?project=dev-1|/work/deep/er&freedom=edit"), "in a copy, or in the folder itself when it has no git")

	for _, limit := range []string{"0", "-1", "NaN"} {
		rec := postForm(t, p, "/agents/runs/new", url.Values{"prompt": {"x"}, "project": {"dev-1|/work/dungeon"}, "agent": {"claude-code"}, "limit": {limit}}, false)
		require.Equal(t, http.StatusUnprocessableEntity, rec.Code, limit)
	}
}

func TestEnterNeverAllowsOrStartsAnything(t *testing.T) {
	first := regexp.MustCompile(`(?s)<form class="(?:run-ask|run-new run-reply)".*?(<button.*?>)`)
	run := &prosav1.Run{
		Id: "r1", DeviceId: "dev-1", Agent: "claude-code", Folder: "/work/dungeon", Freedom: "edit", State: "waiting", Title: "Fix", UpdatedAt: timestamppb.Now(), CreatedAt: timestamppb.Now(),
		Question: &prosav1.RunQuestion{Id: "7-1", Kind: "permission", Title: "Run the tests"},
	}
	p := newAgentsPanel(t, &fakeRuns{machines: []*prosav1.Machine{testMachine()}, runs: []*prosav1.Run{run}})
	for path, want := range map[string][]string{"/inbox": {`value=""`}, "/agents/runs/r1": {`value=""`, "disabled"}} {
		found := first.FindAllStringSubmatch(getPage(t, p, path), -1)
		require.Len(t, found, len(want), path)
		for i, w := range want {
			require.Contains(t, found[i][1], w, path)
		}
	}
	form := getPage(t, p, "/agents/runs/new")
	require.Contains(t, regexp.MustCompile(`(?s)id="new".*?(<button.*?>)`).FindStringSubmatch(form)[1], "disabled")

	// In a question it sends what is written, and never the first answer.
	run.Question = &prosav1.RunQuestion{Id: "7-1", Kind: "choice", Choices: []*prosav1.RunChoice{{Question: "Which?", Options: []*prosav1.RunOption{{Label: "This"}, {Label: "That"}}}}}
	require.Contains(t, first.FindStringSubmatch(getPage(t, p, "/inbox"))[1], `name="allow" value="yes"`)
}

func TestTheInboxShowsWhatWaits(t *testing.T) {
	at := timestamppb.Now()
	asks := &prosav1.Run{
		Id: "r1", DeviceId: "dev-1", Agent: "claude-code", Folder: "/work/dungeon", State: "waiting", Title: "Save the game", UpdatedAt: at, CreatedAt: at,
		Question: &prosav1.RunQuestion{Id: "7-1", Kind: "choice", Choices: []*prosav1.RunChoice{{Question: "Which one?", Options: []*prosav1.RunOption{{Label: "This"}, {Label: "That"}}}}},
	}
	done := &prosav1.Run{Id: "r2", DeviceId: "dev-1", Agent: "codex", Folder: "/work/dungeon", State: "done", Review: "open", OwnCopy: true, Title: "Draw a map", FilesChanged: 3, LinesAdded: 48, UpdatedAt: at, CreatedAt: at}
	f := &fakeRuns{machines: []*prosav1.Machine{testMachine()}, runs: []*prosav1.Run{asks, done, {Id: "r3", State: "done", UpdatedAt: at, CreatedAt: at, Title: "Not here"}}}
	p := newAgentsPanel(t, f)
	page := getPage(t, p, "/inbox")
	require.Contains(t, page, `<h2>Which one?</h2>`)
	require.Contains(t, page, `name="answer-0" value="That"`)
	require.Contains(t, page, `3 files changed`)
	require.Contains(t, page, `href="/agents/runs/r2#changes"`, "it is looked at before anything is merged")
	require.NotContains(t, page, "Merge")
	require.NotContains(t, page, "Not here")
	require.Contains(t, page, `<span class="tag is-on">2</span> <span>need you</span>`)
	require.Contains(t, getPage(t, p, "/inbox/count"), `href="/inbox"><span class="tag is-on">2</span>`)

	require.Equal(t, http.StatusNoContent, postForm(t, p, "/agents/runs/r1/answer", url.Values{"question": {"7-1"}, "answer-0": {"That"}, "other-0": {""}}, true).Code)
	require.True(t, f.answered.Allow)
	require.Equal(t, []string{"That"}, f.answered.Answers)
	postForm(t, p, "/agents/runs/r1/answer", url.Values{"question": {"7-1"}, "allow": {""}, "other-0": {""}}, true)
	require.False(t, f.answered.Allow, "the agent decides")

	f.runs = nil
	page = getPage(t, p, "/inbox")
	require.Contains(t, page, "Nothing needs you")
	require.NotContains(t, page, "top-note")
	require.Empty(t, strings.TrimSpace(getPage(t, p, "/inbox/count")))
}

func TestOldRunsThatNeedSomebodyStay(t *testing.T) {
	old := func(id, state string) *prosav1.Run {
		at := timestamppb.New(time.Now().Add(-1000 * time.Hour))
		return &prosav1.Run{Id: id, DeviceId: "dev-1", Agent: "codex", State: state, Title: "Old " + state, CreatedAt: at, UpdatedAt: at}
	}
	f := &fakeRuns{machines: []*prosav1.Machine{testMachine()}}
	for i := range 250 {
		f.runs = append(f.runs, &prosav1.Run{Id: fmt.Sprintf("n%d", i), DeviceId: "dev-1", Agent: "codex", State: "done", Title: "New", CreatedAt: timestamppb.Now(), UpdatedAt: timestamppb.Now()})
	}
	f.runs = append(f.runs, old("r-saved", "saved"), old("r-waiting", "waiting"))
	page := getPage(t, newAgentsPanel(t, f), "/agents/runs")
	require.Contains(t, page, "Old saved")
	require.Contains(t, page, "Old waiting")
	require.Contains(t, page, "Show more", "nobody knows how many there are")
}

func TestAnOpenPageGetsToTheEndOfALongConversation(t *testing.T) {
	run := &prosav1.Run{Id: "r1", DeviceId: "dev-1", Agent: "claude-code", State: "running", SessionId: "s-1", UpdatedAt: timestamppb.Now(), CreatedAt: timestamppb.Now()}
	p := newAgentsPanelWith(t, &fakeRuns{machines: []*prosav1.Machine{testMachine()}, runs: []*prosav1.Run{run}}, oneSession{turns: liveTurns + 200})
	page := getPage(t, p, "/agents/runs/r1?from=100")
	require.Contains(t, page, "turn number 5199.")
	require.Contains(t, page, `data-from="4700"`, "the page goes on from here")
	require.Contains(t, page, "Earlier turns are in Sessions")
	require.Contains(t, getPage(t, p, "/agents/runs/r1?from=4700"), `data-from="4700"`)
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
	require.Contains(t, body, ">Merge into main</button>")
	postForm(t, p, "/agents/runs/r1/keep", url.Values{"onto": {"main"}}, true)
	require.Equal(t, "main", f.control.Onto, "the branch that the person saw")
	require.Contains(t, body, "&lt;i&gt;b&lt;/i&gt;")
	require.NotContains(t, body, `value="full"`, "full freedom does not carry over")

	run.Activity = "Bringing the changes into the project"
	require.NotContains(t, getPage(t, p, "/agents/runs/r1"), "Merge into", "it is decided")
}

func TestAnswersOfReadsOneForEachQuestion(t *testing.T) {
	form := url.Values{"other-0": {""}, "answer-1": {"a", "b"}, "other-1": {"c"}, "other-2": {"mine"}}
	require.Equal(t, []string{"", "a, b, c", "mine"}, answersOf(form))
}

func TestPendingGroupsLeaveOutWhatTheTranscriptHas(t *testing.T) {
	at := timestamppb.New(time.Now())
	messages := []*prosav1.RunMessage{{Body: "Go  on", Outcome: "done"}, {Body: "Go on", StartedAt: at}, {Body: "Then stop"}}
	turns := []*prosav1.Turn{{Role: "user", Content: "Go on\n"}, {Role: "assistant", Content: "Go on"}}
	out := pendingGroups(messages, turns, 0, true)
	require.Len(t, out, 2)
	require.Contains(t, string(out[0].Turn.Body), "Go on")
	require.Contains(t, string(out[1].Turn.Body), "Then stop")
}

func TestPendingGroupsInALongConversation(t *testing.T) {
	at := timestamppb.Now()
	message := func(outcome string, before *int64) *prosav1.RunMessage {
		return &prosav1.RunMessage{Body: "Go on", Outcome: outcome, StartedAt: at, TurnsBefore: before}
	}
	turns := []*prosav1.Turn{{Role: "assistant", Content: "Late words"}, {Role: "user", Content: "Go on"}, {Role: "assistant", Content: "More"}} // 300 to 302
	for name, tc := range map[string]struct {
		messages []*prosav1.RunMessage
		want     int
	}{
		"both are there":            {[]*prosav1.RunMessage{message("done", new(int64(0))), message("", new(int64(301)))}, 0},
		"the last is not there yet": {[]*prosav1.RunMessage{message("done", new(int64(0))), message("", new(int64(303)))}, 1},
		"the agent has no last yet": {[]*prosav1.RunMessage{message("done", new(int64(0))), message("", new(int64(-1)))}, 1},
		"the last waits":            {[]*prosav1.RunMessage{message("done", new(int64(0))), {Body: "Go on"}}, 1},
		"the first waits":           {[]*prosav1.RunMessage{{Body: "Go on"}}, 1},
		"one never got there":       {[]*prosav1.RunMessage{message("done", new(int64(0))), message("failed", new(int64(-1))), message("", new(int64(301)))}, 0},
		"no machine says where":     {[]*prosav1.RunMessage{{Body: "Begin", Outcome: "done", StartedAt: at}, message("", nil)}, 0},
	} {
		require.Len(t, pendingGroups(tc.messages, turns, 300, true), tc.want, name)
	}
}

// The server says until when a run waits. When it was written says less.
func TestARunSaysUntilWhenItWaits(t *testing.T) {
	now := time.Date(2026, 3, 4, 9, 0, 0, 0, time.Local)
	was := nowFn
	t.Cleanup(func() { nowFn = was })
	nowFn = func() time.Time { return now }
	run := runLine{Machine: "Workshop", Away: true, Run: &prosav1.Run{State: "queued", WaitsUntil: timestamppb.New(now.Add(10 * time.Hour))}}
	messages := []*prosav1.RunMessage{{CreatedAt: timestamppb.New(now.Add(-5 * time.Hour))}, {CreatedAt: timestamppb.New(now.Add(-time.Hour))}}
	_, say := runNews(i18n.English, run, messages)
	require.Equal(t, "Workshop is away. This starts when it is back, until 7:00 PM. After that it is saved for later.", say.Text)
	run.StartedAt = timestamppb.New(now)
	_, say = runNews(i18n.English, run, messages)
	require.Equal(t, "Workshop is away. This is sent when it is back, until 7:00 PM.", say.Text)
	run.StartedAt, messages[0].Outcome = nil, "interrupted"
	_, say = runNews(i18n.English, run, messages)
	require.Equal(t, "Workshop is away. This is sent when it is back, until 7:00 PM.", say.Text, "it may have begun, so it does not go to Later")
	messages[0].OnItsWay = true
	_, say = runNews(i18n.English, run, messages)
	require.Contains(t, say.Text, "it may have started. If there is no news until 7:00 PM, it ends as cut off.")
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
	out := pendingGroups(messages, nil, 0, false)
	require.Len(t, out, 1)
	require.Contains(t, string(out[0].Turn.Body), "And the lamp")
	_, say := runNews(i18n.English, runLine{Run: run, Error: run.Error}, messages)
	require.Equal(t, "Overloaded. Your last message was not sent, because the run ended before it. Send it again if you still want it.", say.Text)
	require.Contains(t, askedLines(i18n.English, messages)[1].How, "not sent")

	// One that may have started is there too, without the advice to send it again.
	lost := "This was on its way when its machine was taken off the list."
	run.State, run.Error, messages[1].Outcome, messages[1].Error = "interrupted", lost, "interrupted", lost
	require.Len(t, pendingGroups(messages, nil, 0, false), 1)
	_, say = runNews(i18n.English, runLine{Run: run, Error: run.Error}, messages)
	require.Equal(t, lost, say.Text)
	require.Contains(t, askedLines(i18n.English, messages)[1].How, "cut off")
}

func TestParsePatchNumbersLines(t *testing.T) {
	lines := parsePatch(i18n.English, "@@ -4,3 +4,3 @@ func open()\n a\n-b\n+c\n\n\\ No newline at end of file\n")
	require.Equal(t, diffLine{Kind: "@", Text: "func open()"}, lines[0])
	require.Equal(t, diffLine{Kind: " ", Old: "4", New: "4", Text: "a"}, lines[1])
	require.Equal(t, diffLine{Kind: "-", Old: "5", Text: "b"}, lines[2])
	require.Equal(t, diffLine{Kind: "+", New: "5", Text: "c"}, lines[3])
	require.Equal(t, "6", lines[4].New)
}

func TestModeChangesAppearInReview(t *testing.T) {
	for _, tc := range []struct {
		old, new, word string
	}{
		{"100644", "100755", "is executable now"},
		{"100755", "100644", "is no longer executable"},
		{"100644", "120000", "is a link now"},
		{"120000", "100644", "is a file now"},
	} {
		patch := "old mode " + tc.old + "\nnew mode " + tc.new + "\n"
		views := newChangeViews(i18n.English, []*prosav1.RunChange{{Path: "script", Kind: "changed", Patch: patch}}, false)
		require.Len(t, views, 1)
		require.Equal(t, tc.word, views[0].Word)
		require.True(t, views[0].Open)
		require.Equal(t, []diffLine{{Kind: "@", Text: "Mode " + tc.old + " → " + tc.new}}, views[0].Lines)
	}
	withLines := "old mode 100644\nnew mode 100755\n@@ -1 +1 @@\n-one\n+two\n"
	lines := parsePatch(i18n.English, withLines)
	require.Len(t, lines, 3)
	require.Equal(t, "Mode 100644 → 100755", lines[0].Text)
	require.Equal(t, "one", lines[1].Text)
	require.Equal(t, "two", lines[2].Text)
}
