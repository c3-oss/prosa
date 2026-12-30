package panel

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/runs"
)

type fakeBoards struct {
	prosav1connect.UnimplementedBoardsServiceHandler
	boards []*prosav1.Board
	cards  []*prosav1.Card
	notes  []*prosav1.CardNote
	files  []*prosav1.RunChange
	refuse error
	made   *prosav1.Card // by the same form before
	got    any           // the last request that changes something
	all    []any         // and every one before it
}

func (f *fakeBoards) ListBoards(context.Context, *connect.Request[prosav1.ListBoardsRequest]) (*connect.Response[prosav1.ListBoardsResponse], error) {
	return connect.NewResponse(&prosav1.ListBoardsResponse{Boards: f.boards}), nil
}

func (f *fakeBoards) GetBoard(_ context.Context, req *connect.Request[prosav1.GetBoardRequest]) (*connect.Response[prosav1.GetBoardResponse], error) {
	for _, b := range f.boards {
		if b.Id == req.Msg.Id {
			return connect.NewResponse(&prosav1.GetBoardResponse{Board: b, Cards: f.cards}), nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, errors.New("there is no board"))
}

func (f *fakeBoards) ListCards(_ context.Context, req *connect.Request[prosav1.ListCardsRequest]) (*connect.Response[prosav1.ListCardsResponse], error) {
	out := slices.DeleteFunc(slices.Clone(f.cards), func(c *prosav1.Card) bool { return req.Msg.NeedsYou && c.WaitsFor == "" })
	return connect.NewResponse(&prosav1.ListCardsResponse{Cards: out}), nil
}

func (f *fakeBoards) GetCard(_ context.Context, req *connect.Request[prosav1.GetCardRequest]) (*connect.Response[prosav1.GetCardResponse], error) {
	for _, c := range f.cards {
		if c.Number == req.Msg.Card.Number {
			return connect.NewResponse(&prosav1.GetCardResponse{Card: c, Board: f.boards[0], Notes: f.notes, Changes: f.files}), nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, errors.New("there is no card"))
}

func did[Q, A any](f *fakeBoards, req *connect.Request[Q], answer *A) (*connect.Response[A], error) {
	f.got, f.all = req.Msg, append(f.all, req.Msg)
	if f.refuse != nil {
		return nil, f.refuse
	}
	return connect.NewResponse(answer), nil
}

func (f *fakeBoards) SaveBoard(_ context.Context, req *connect.Request[prosav1.SaveBoardRequest]) (*connect.Response[prosav1.SaveBoardResponse], error) {
	return did(f, req, &prosav1.SaveBoardResponse{Board: &prosav1.Board{Id: "new-one"}})
}

func (f *fakeBoards) CreateCard(_ context.Context, req *connect.Request[prosav1.CreateCardRequest]) (*connect.Response[prosav1.CreateCardResponse], error) {
	card := &prosav1.Card{BoardId: req.Msg.BoardId, Number: 9, Title: req.Msg.Title, Body: strings.ReplaceAll(req.Msg.Body, "\r\n", "\n"), Column: cmp.Or(req.Msg.Column, boards.Backlog), Version: 1}
	if f.made != nil {
		card = f.made
	}
	return did(f, req, &prosav1.CreateCardResponse{Card: card})
}

// AssignCard changes the card, so that the next one who asks sees it.
func (f *fakeBoards) AssignCard(_ context.Context, req *connect.Request[prosav1.AssignCardRequest]) (*connect.Response[prosav1.AssignCardResponse], error) {
	out := &prosav1.AssignCardResponse{Card: &prosav1.Card{BoardId: req.Msg.Card.BoardId, Number: req.Msg.Card.Number}}
	for _, c := range f.cards {
		if c.Number != req.Msg.Card.Number || f.refuse != nil {
			continue
		}
		c.Agents = slices.DeleteFunc(slices.Clone(c.Agents), func(a *prosav1.CardAgent) bool { return a.AgentId == req.Msg.Agent })
		if req.Msg.On {
			c.Agents = append(c.Agents, &prosav1.CardAgent{AgentId: req.Msg.Agent, Name: map[string]string{"a1": "Rook", "a2": "Wren"}[req.Msg.Agent], Face: "owl/1", RunsOn: "codex", Starts: boards.StartsNow})
		}
		out.Card = c
	}
	return did(f, req, out)
}

func (f *fakeBoards) RemoveBoard(_ context.Context, req *connect.Request[prosav1.RemoveBoardRequest]) (*connect.Response[prosav1.RemoveBoardResponse], error) {
	return did(f, req, &prosav1.RemoveBoardResponse{})
}

func (f *fakeBoards) EditCard(_ context.Context, req *connect.Request[prosav1.EditCardRequest]) (*connect.Response[prosav1.EditCardResponse], error) {
	return did(f, req, &prosav1.EditCardResponse{})
}

func (f *fakeBoards) MoveCard(_ context.Context, req *connect.Request[prosav1.MoveCardRequest]) (*connect.Response[prosav1.MoveCardResponse], error) {
	return did(f, req, &prosav1.MoveCardResponse{})
}

func (f *fakeBoards) CommentCard(_ context.Context, req *connect.Request[prosav1.CommentCardRequest]) (*connect.Response[prosav1.CommentCardResponse], error) {
	return did(f, req, &prosav1.CommentCardResponse{})
}

func (f *fakeBoards) ControlCard(_ context.Context, req *connect.Request[prosav1.ControlCardRequest]) (*connect.Response[prosav1.ControlCardResponse], error) {
	return did(f, req, &prosav1.ControlCardResponse{})
}

type twoAgents struct {
	prosav1connect.UnimplementedAgentsServiceHandler
}

func (twoAgents) ListAgents(context.Context, *connect.Request[prosav1.ListAgentsRequest]) (*connect.Response[prosav1.ListAgentsResponse], error) {
	return connect.NewResponse(&prosav1.ListAgentsResponse{Agents: []*prosav1.Agent{
		{Id: "a1", Name: "Rook", Face: "owl/1", RunsOn: "claude-code", Freedom: "look"},
		{Id: "a2", Name: "Wren", Face: "fox/6", RunsOn: "codex", Freedom: "edit"},
	}}), nil
}

func newBoardsPanel(t *testing.T, f *fakeBoards, r *fakeRuns) *Panel {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(prosav1connect.NewRunsServiceHandler(r))
	mux.Handle(prosav1connect.NewSessionsServiceHandler(oneSession{}))
	mux.Handle(prosav1connect.NewBoardsServiceHandler(f))
	mux.Handle(prosav1connect.NewAgentsServiceHandler(twoAgents{}))
	upstream := httptest.NewServer(mux)
	t.Cleanup(upstream.Close)
	p, err := New(Config{
		ServerURL: upstream.URL, AdminToken: "secret", ListenAddr: ":0", PublicBaseURL: "http://panel.test",
		CookieKey: strings.Repeat("0123456789abcdef", 4), OwnerEmails: []string{"owner@example.com"},
	})
	require.NoError(t, err)
	return p
}

func pageStatus(t *testing.T, p *Panel, target string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.AddCookie(cookieFor(t, p, "owner@example.com"))
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	return rec.Code
}

func testBoard() *fakeBoards {
	return &fakeBoards{
		boards: []*prosav1.Board{{Id: "dungeon", Name: "Dungeon", DeviceId: "dev-1", Folder: "/work/dungeon", Counts: []int32{1, 0, 0, 1, 40}, NeedsYou: 1}},
		cards: []*prosav1.Card{
			{BoardId: "dungeon", Number: 1, Title: "Draw a map", Column: boards.Backlog, Limits: &prosav1.CardLimits{Freedom: "edit", MaxUsd: 2, MaxTurns: 8, MayAsk: true}, MadeBy: &prosav1.Author{Kind: "person", Name: "owner@example.com"}},
			{
				BoardId: "dungeon", Number: 2, Title: "Name the <hero>", Column: boards.Blocked, WaitsFor: boards.WaitsStuck, WaitsText: "Which name?", WaitsAgent: "Rook", WaitsAgentId: "a1",
				Limits: &prosav1.CardLimits{Freedom: "edit", MaxUsd: 2, MaxTurns: 8}, MadeBy: &prosav1.Author{Kind: "agent", Name: "Wren", AgentId: "a2", Face: "fox/6", RunsOn: "codex"},
				Agents: []*prosav1.CardAgent{{AgentId: "a1", Name: "Rook", Face: "owl/1", RunsOn: "claude-code", Starts: "now", RunId: "r1", State: runs.Done, Turns: 1}},
			},
			{BoardId: "dungeon", Number: 3, Title: "Old", Column: boards.Done, Limits: &prosav1.CardLimits{Freedom: "edit"}},
		},
	}
}

func boardsWith(t *testing.T, f *fakeBoards) *Panel {
	t.Helper()
	return newBoardsPanel(t, f, &fakeRuns{machines: []*prosav1.Machine{testMachine()}})
}

func getPart(t *testing.T, p *Panel, target string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("HX-Request", "true")
	req.AddCookie(cookieFor(t, p, "owner@example.com"))
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	return rec.Body.String()
}

func TestBoardHasItsFiveColumns(t *testing.T) {
	t.Parallel()
	p := boardsWith(t, testBoard())
	body := getPage(t, p, "/boards/dungeon")
	at := 0
	for _, name := range []string{"Backlog", "To do", "In progress", "Blocked", "Done"} {
		next := strings.Index(body[at:], `data-name="`+name+`"`)
		require.GreaterOrEqual(t, next, 0, name)
		at += next
	}
	require.Contains(t, body, "Name the &lt;hero&gt;")
	require.Contains(t, body, "39 more", "old cards are a click away")
	require.Contains(t, body, "<span>Help Rook</span>", "the card says what it needs")
	require.Contains(t, body, `data-agent="a2"`, "every agent can go on a card")
}

func TestBoardsOpensTheOneThatChangedLast(t *testing.T) {
	t.Parallel()
	f := testBoard()
	f.boards = append(f.boards, &prosav1.Board{Id: "garden", Name: "Garden", UpdatedAt: timestamppb.Now()})
	p := boardsWith(t, f)
	req := httptest.NewRequest(http.MethodGet, "/boards", nil)
	req.AddCookie(cookieFor(t, p, "owner@example.com"))
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, req)
	require.Equal(t, "/boards/garden", rec.Header().Get("Location"))
	f.boards = nil
	require.Contains(t, getPage(t, p, "/boards"), "No boards yet")
}

func TestACardOpensOverItsBoard(t *testing.T) {
	t.Parallel()
	f := testBoard()
	f.notes = []*prosav1.CardNote{
		{Id: 1, Kind: "comment", By: &prosav1.Author{Kind: "agent", Name: "Rook", AgentId: "a1", Face: "owl/1", RunId: "r1"}, Body: "I need a <b>name</b>.", CreatedAt: timestamppb.Now()},
		{Id: 2, Kind: "moved", By: &prosav1.Author{Kind: "agent", Name: "Rook"}, From: boards.Doing, To: boards.Blocked, CreatedAt: timestamppb.Now()},
		{Id: 3, Kind: "moved", By: &prosav1.Author{Kind: "prosa"}, From: boards.Todo, To: boards.Doing, CreatedAt: timestamppb.Now()},
		{Id: 4, Kind: "edited", By: &prosav1.Author{Kind: "person", Name: "owner@example.com"}, CreatedAt: timestamppb.Now()},
		{Id: 5, Kind: "edited", By: &prosav1.Author{Kind: "person", Name: "robin@example.com"}, CreatedAt: timestamppb.Now()},
	}
	p := boardsWith(t, f)
	page := getPage(t, p, "/boards/dungeon/2")
	require.Contains(t, page, `data-list="backlog"`, "the board stays")
	require.Contains(t, page, "Which name?")
	require.Contains(t, page, `href="/agents/runs/r1"`, "the conversation is one step away")
	require.NotContains(t, page, "<b>name</b>", "what an agent wrote is no markup of the panel")
	require.Contains(t, page, "moved this from In progress to Blocked")
	require.NotContains(t, page, "from To do to In progress", "the status says that already")
	require.Contains(t, page, "You changed the text")
	require.Contains(t, page, "<b>robin</b> changed the text")
	require.Equal(t, http.StatusNotFound, pageStatus(t, p, "/boards/dungeon/nothing"))
	require.Equal(t, http.StatusNotFound, pageStatus(t, p, "/boards/dungeon/99"))

	alone := getPage(t, p, "/boards/dungeon/2?only=card")
	require.Contains(t, alone, `data-part="card-talk"`)
	require.NotContains(t, alone, `data-list="backlog"`, "the open card asks for itself alone")
}

func TestAgentCardShowsItsAuthorBesideStart(t *testing.T) {
	t.Parallel()
	f := testBoard()
	f.cards[1].WaitsFor = ""
	f.cards[1].WaitsAgentId = ""
	f.cards[1].WaitsAgent = ""
	f.cards[1].WaitsText = ""
	f.cards[1].Agents[0].RunId = ""
	f.cards[1].Agents[0].State = ""
	p := boardsWith(t, f)
	board := getPage(t, p, "/boards/dungeon")
	require.Contains(t, board, "Made by Wren, an agent.")
	require.Contains(t, board, `action="/boards/dungeon/2/start"`)
	agent := getPage(t, p, "/boards/dungeon/2?only=card")
	note := strings.Index(agent, "Made by Wren, an agent. Review the description before starting.")
	start := strings.Index(agent, `<form class="card-go"`)
	require.GreaterOrEqual(t, note, 0)
	require.Greater(t, start, note, "the attribution stays next to Start")
	require.NotContains(t, getPage(t, p, "/boards/dungeon/1?only=card"), "Review the description before starting.")
}

func TestWhatWaitsOnACardIsInTheInbox(t *testing.T) {
	t.Parallel()
	r := &fakeRuns{machines: []*prosav1.Machine{testMachine()}, runs: []*prosav1.Run{
		{Id: "r1", Title: "On a card", State: runs.Waiting, Card: "dungeon/2", Agent: "claude-code", DeviceId: "dev-1", CreatedAt: timestamppb.Now()},
		{Id: "r2", Title: "Alone", State: runs.Waiting, Agent: "claude-code", DeviceId: "dev-1", CreatedAt: timestamppb.Now()},
	}}
	p := newBoardsPanel(t, testBoard(), r)
	require.Equal(t, 2, p.needsYou(t.Context()), "a card counts once, with everybody on it")
	page := getPage(t, p, "/inbox")
	require.Contains(t, page, `href="/boards/dungeon/2"`)
	require.Contains(t, page, "Name the &lt;hero&gt;")
	require.Contains(t, page, "Which name?")
	require.NotContains(t, page, "On a card")
}

func TestMergingIsOnlyWhereTheChangesAre(t *testing.T) {
	t.Parallel()
	f := testBoard()
	c := f.cards[1]
	c.WaitsFor, c.WaitsText, c.Review, c.FilesChanged, c.LinesAdded, c.Branch = boards.WaitsChanges, "", runs.ReviewOpen, 1, 3, "prosa/x"
	f.files = []*prosav1.RunChange{{Path: "a.txt", Kind: "changed", Added: 3, Patch: "@@ -1 +1,4 @@\n a\n+b\n+c\n+d"}}
	m := testMachine()
	for _, folder := range m.Folders {
		folder.Branch = "trunk"
	}
	f.boards[0].Folder = m.Folders[0].Path
	p := newBoardsPanel(t, f, &fakeRuns{machines: []*prosav1.Machine{m}})
	inbox := getPage(t, p, "/inbox")
	require.Contains(t, inbox, "Review the changes")
	require.NotContains(t, inbox, "/keep")

	page := getPage(t, p, "/boards/dungeon/2")
	require.Contains(t, page, "Merge into trunk")
	require.Contains(t, page, `name="onto" value="trunk"`)
	require.Contains(t, page, "<span>Review 1 file</span>")
	require.Equal(t, http.StatusNoContent, postForm(t, p, "/boards/dungeon/2/keep", url.Values{"onto": {"trunk"}}, true).Code)
	kept := f.got.(*prosav1.ControlCardRequest)
	require.Equal(t, []string{runs.OrderKeep, "trunk"}, []string{kept.Action, kept.Onto}, "the branch that was read")

	c.Problem = "The project is on another branch now"
	page = getPage(t, p, "/boards/dungeon/2")
	require.Contains(t, page, "The project is on another branch now")
	require.Contains(t, page, "Merge into trunk", "nothing is lost, and it can be tried again")
}

func TestMovingACardStartsNothing(t *testing.T) {
	t.Parallel()
	f := testBoard()
	p := newBoardsPanel(t, f, &fakeRuns{})
	rec := postForm(t, p, "/boards/dungeon/1/move", url.Values{"column": {"doing"}, "after": {"2"}}, true)
	require.Equal(t, http.StatusNoContent, rec.Code)
	moved := f.got.(*prosav1.MoveCardRequest)
	require.Equal(t, "doing", moved.Column)
	require.EqualValues(t, 2, moved.After)
	require.Equal(t, "owner@example.com", moved.AskedBy)

	f.got = nil
	require.Equal(t, http.StatusForbidden, postForm(t, p, "/boards/dungeon/1/move", url.Values{"csrf": {"stolen"}, "column": {"done"}}, true).Code)
	require.Nil(t, f.got)
}

func TestAssigningIsNotStarting(t *testing.T) {
	t.Parallel()
	f := testBoard()
	p := boardsWith(t, f)
	require.Contains(t, getPart(t, p, "/boards/dungeon/1/assign"), "Nobody is assigned")
	rec := postForm(t, p, "/boards/dungeon/1/assign", url.Values{"agent": {"a2"}, "on": {"yes"}}, true)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "<b>Wren</b><small>Up to $2.00</small>", "it says who would start, and for how much")
	require.Len(t, f.all, 1)
	put := f.got.(*prosav1.AssignCardRequest)
	require.True(t, put.On)
	require.Equal(t, "a2", put.Agent)

	rec = postForm(t, p, "/boards/dungeon/1/assign", url.Values{"agent": {"a2"}, "on": {""}}, true)
	require.False(t, f.got.(*prosav1.AssignCardRequest).On)
	require.Contains(t, rec.Body.String(), "disabled")

	require.Equal(t, http.StatusNoContent, postForm(t, p, "/boards/dungeon/1/start", url.Values{"request": {"q"}}, true).Code)
	start := f.got.(*prosav1.ControlCardRequest)
	require.Equal(t, []string{runs.OrderStart, "q"}, []string{start.Action, start.RequestId})
	require.Nil(t, start.Limits)

	f.refuse = connect.NewError(connect.CodeFailedPrecondition, errors.New("rook is at work on this card. Stop it first"))
	rec = postForm(t, p, "/boards/dungeon/2/assign", url.Values{"agent": {"a1"}, "on": {""}}, true)
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Contains(t, rec.Body.String(), "Stop it first.")
}

func TestAssigningWithoutScripts(t *testing.T) {
	t.Parallel()
	f := testBoard()
	p := boardsWith(t, f)
	require.Contains(t, getPage(t, p, "/boards/dungeon/2/assign"), "Name the &lt;hero&gt;")
	rec := postForm(t, p, "/boards/dungeon/2/assign", url.Values{"agent": {"a2"}}, false)
	require.Equal(t, "/boards/dungeon/2", rec.Header().Get("Location"))
	require.Len(t, f.all, 2)
	require.False(t, f.all[0].(*prosav1.AssignCardRequest).On, "Rook was not chosen any more")
	require.True(t, f.all[1].(*prosav1.AssignCardRequest).On)
}

func TestANewCard(t *testing.T) {
	t.Parallel()
	f := testBoard()
	p := boardsWith(t, f)
	require.Contains(t, getPage(t, p, "/boards/dungeon/new?column=backlog"), `name="column" value="backlog"`)

	form := url.Values{"title": {"Rats"}, "column": {"todo"}, "agent": {"a2", "a1"}, "request": {"q1"}}
	require.Equal(t, http.StatusSeeOther, postForm(t, p, "/boards/dungeon/new", form, false).Code)
	require.Len(t, f.all, 3, "made and assigned, and nobody started")
	require.Equal(t, "a2", f.all[1].(*prosav1.AssignCardRequest).Agent, "in the order in which they were chosen")

	f.all = nil
	form.Set("then", "start")
	require.Equal(t, http.StatusSeeOther, postForm(t, p, "/boards/dungeon/new", form, false).Code)
	require.Equal(t, runs.OrderStart, f.got.(*prosav1.ControlCardRequest).Action)

	// Sent again after a start that was refused, with other words.
	f.all, f.made = nil, &prosav1.Card{BoardId: "dungeon", Number: 9, Title: "Rat", Body: "Brown", Column: boards.Backlog, Version: 1}
	form.Set("body", "Brown\r\nand quick")
	require.Equal(t, http.StatusSeeOther, postForm(t, p, "/boards/dungeon/new", form, false).Code)
	edit := f.all[1].(*prosav1.EditCardRequest)
	require.Equal(t, []string{"Rats", "Brown\nand quick"}, []string{*edit.Title, *edit.Body})
	require.EqualValues(t, 1, edit.Version)
	require.Equal(t, boards.Todo, f.all[2].(*prosav1.MoveCardRequest).Column)
	require.Equal(t, runs.OrderStart, f.got.(*prosav1.ControlCardRequest).Action, "the start comes last")

	f.all, f.made = nil, nil
	form.Del("agent")
	rec := postForm(t, p, "/boards/dungeon/new", form, false)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	require.Contains(t, rec.Body.String(), `value="Rats"`, "what was typed is still there")
	require.Empty(t, f.all)
}

func TestTheLimitsOfACard(t *testing.T) {
	t.Parallel()
	f := testBoard()
	p := boardsWith(t, f)
	form := url.Values{"freedom": {"edit"}, "usd": {"1,50"}, "turns": {"4"}, "may_ask": {"yes"}, "request": {"q1"}}
	save := func() int {
		f.got = nil
		return postForm(t, p, "/boards/dungeon/2/limits", form, false).Code
	}
	require.Equal(t, http.StatusSeeOther, save())
	limits := f.got.(*prosav1.EditCardRequest).Limits
	require.InDelta(t, 1.5, limits.MaxUsd, 0.001)
	require.EqualValues(t, 4, limits.MaxTurns)
	require.True(t, limits.MayAsk)

	form.Set("then", "start")
	require.Equal(t, http.StatusSeeOther, save())
	require.InDelta(t, 1.5, f.got.(*prosav1.ControlCardRequest).Limits.MaxUsd, 0.001)

	for field, values := range map[string][]string{"usd": {"", "0", "-1", "NaN", "a lot"}, "turns": {"", "0", "101", "x"}} {
		had := form.Get(field)
		for _, v := range values {
			form.Set(field, v)
			require.Equal(t, http.StatusUnprocessableEntity, save(), "%s=%q", field, v)
			require.Nil(t, f.got)
		}
		form.Set(field, had)
	}
}

func TestMoreForACardThatIsAtItsLimit(t *testing.T) {
	t.Parallel()
	f := testBoard()
	c := f.cards[1]
	c.WaitsFor, c.WaitsText, c.SpentUsd, c.Turns = boards.WaitsLimit, "", 1.97, 3
	p := boardsWith(t, f)
	require.Contains(t, getPage(t, p, "/boards/dungeon/2"), `name="limits" value="4.00 8">Allow $2.00 more`)
	require.Equal(t, http.StatusNoContent, postForm(t, p, "/boards/dungeon/2/start", url.Values{"limits": {"4.00 8"}}, true).Code)
	got := f.got.(*prosav1.ControlCardRequest).Limits
	require.InDelta(t, 4, got.MaxUsd, 0.001)
	require.Equal(t, "edit", got.Freedom, "the rest stays")
	require.Equal(t, http.StatusConflict, postForm(t, p, "/boards/dungeon/2/start", url.Values{"limits": {"lots"}}, true).Code)
}

func TestARefusalAboutACardIsSaidInTheLanguageOfTheReader(t *testing.T) {
	t.Parallel()
	f := testBoard()
	f.refuse = connect.NewError(connect.CodeAborted, errors.New("somebody changed this card in the meantime. Look at it again before you save"))
	p := newBoardsPanel(t, f, &fakeRuns{})
	rec := postForm(t, p, "/boards/dungeon/1/edit", url.Values{"title": {"My map"}, "version": {"3"}}, false)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	require.Contains(t, rec.Body.String(), "Somebody changed this card while you were writing.")
	require.Contains(t, rec.Body.String(), `value="My map"`)
	require.Contains(t, rec.Body.String(), "Draw a map", "theirs can be read")
	require.EqualValues(t, 3, f.got.(*prosav1.EditCardRequest).Version)
	_, known := knownRefusal(i18n.Find("pt-BR"), "Somebody changed this card in the meantime. Look at it again before you save.")
	require.True(t, known)
}

func TestABoardWithoutAFolder(t *testing.T) {
	t.Parallel()
	f := testBoard()
	f.boards[0].Folder, f.boards[0].DeviceId = "", ""
	p := boardsWith(t, f)
	part := getPart(t, p, "/boards/dungeon/2/assign")
	require.Contains(t, part, `href="/boards/dungeon/settings" data-dialog`, "the way out is there")
	require.NotContains(t, part, "Up to $")

	rec := postForm(t, p, "/boards/new", url.Values{"name": {"  "}}, false)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	rec = postForm(t, p, "/boards/new", url.Values{"project": {"dev-1|/work/dungeon"}}, false)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Equal(t, "/work/dungeon", f.got.(*prosav1.SaveBoardRequest).Folder)
	f.refuse = connect.NewError(connect.CodeInvalidArgument, errors.New("a board needs a name"))
	require.Equal(t, http.StatusUnprocessableEntity, postForm(t, p, "/boards/new", url.Values{"name": {""}}, false).Code)
}

func TestDeletingABoard(t *testing.T) {
	t.Parallel()
	f := testBoard()
	p := boardsWith(t, f)
	require.Equal(t, "/boards", postForm(t, p, "/boards/dungeon/delete", url.Values{}, true).Header().Get("HX-Redirect"))
	require.Equal(t, "owner@example.com", f.got.(*prosav1.RemoveBoardRequest).AskedBy)
	f.refuse = connect.NewError(connect.CodeFailedPrecondition, errors.New("agents are at work on this board. Stop them first"))
	require.Equal(t, http.StatusConflict, postForm(t, p, "/boards/dungeon/delete", url.Values{}, true).Code)
}

func TestTheLimitsSayWhereAgentsChangeFiles(t *testing.T) {
	t.Parallel()
	for folder, want := range map[string]string{
		"/work/dungeon": "Changes files in a copy that all agents of this card share.",
		"/work/notes":   "Changes files right in the project.",
		"/work/notes/a": "Changes files in a copy, or in the folder itself when it has no git.",
	} {
		f, m := testBoard(), testMachine()
		f.boards[0].Folder = folder
		m.Folders = []*prosav1.MachineFolder{{Path: "/work/dungeon", Name: "dungeon", Git: true}, {Path: "/work/notes", Name: "notes"}}
		require.Contains(t, getPage(t, newBoardsPanel(t, f, &fakeRuns{machines: []*prosav1.Machine{m}}), "/boards/dungeon/1/limits"), want, folder)
	}
}

func TestWhoCanBeAsked(t *testing.T) {
	t.Parallel()
	f := testBoard()
	p := boardsWith(t, f)
	body := getPage(t, p, "/boards/dungeon/2")
	require.Contains(t, body, `name="ask" value="a1" title="Sends the comment and starts Rook, up to $2.00">Answer Rook`, "the one that got stuck is the first")
	require.Contains(t, body, `name="ask" value="a2"`)
	require.Regexp(t, `<button class="btn" type="submit">Comment</button>`, body, "Enter and the first button start nobody")

	f.boards[0].Folder = ""
	require.NotContains(t, getPage(t, p, "/boards/dungeon/2"), `name="ask"`)
}

func TestWhatToDoAboutACardThatFailed(t *testing.T) {
	t.Parallel()
	f := testBoard()
	c := f.cards[1]
	c.WaitsFor, c.WaitsText = boards.WaitsFailed, "Its machine was away for more than 12 hours, so it did not start."
	p := boardsWith(t, f)
	body := getPage(t, p, "/boards/dungeon/2")
	require.Contains(t, body, "Its machine was away for more than 12 hours, so it did not start.")
	require.Contains(t, body, "Try again")
	require.Contains(t, body, "<span>See what failed</span>")

	who := &prosav1.Author{Kind: "agent", Name: "Rook", AgentId: "a1"}
	f.notes = []*prosav1.CardNote{
		{Id: 1, Kind: "ended", By: who, To: "failed", Body: "The tests did not pass."},
		{Id: 2, Kind: "halted", By: &prosav1.Author{Kind: "prosa"}, To: boards.WaitsFailed, Body: "The tests did not pass."},
		{Id: 3, Kind: "halted", By: &prosav1.Author{Kind: "prosa"}, To: boards.WaitsFailed, Body: "Attic has changes too."},
	}
	card := getPart(t, p, "/boards/dungeon/2?only=card")
	require.Equal(t, 1, strings.Count(card, "btn-primary"), "one thing to do first")
	require.Equal(t, 1, strings.Count(card, "The tests did not pass."))
	require.Contains(t, card, "The work stopped here: Attic has changes too.")
}

func TestAnAnswerIsALineOnTheCard(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("Should the torch burn down as you walk? ", 8) + "The end."
	choice := func(questions ...string) *prosav1.RunQuestion {
		q := &prosav1.RunQuestion{Kind: runs.Choice}
		for _, one := range questions {
			q.Choices = append(q.Choices, &prosav1.RunChoice{Question: one})
		}
		return q
	}
	me, other := &prosav1.Author{Kind: "person", Name: "a@example.com"}, &prosav1.Author{Kind: "person", Name: "marlow@example.com"}
	command := &prosav1.RunQuestion{Kind: runs.Permission, Tool: "Bash", Title: "Run a command", Detail: "rm -r saves"}
	for name, tc := range map[string]struct {
		note *prosav1.CardNote
		says []string // in English, Portuguese and Spanish
	}{
		"an option":     {&prosav1.CardNote{By: me, Question: choice("How *fast*?"), Answers: []string{"<b>Half</b> speed"}}, []string{"You answered Mason: <b>&lt;b&gt;Half&lt;/b&gt; speed</b>", "Você respondeu a Mason: <b>", "Respondiste a Mason: <b>"}},
		"of another":    {&prosav1.CardNote{By: other, Question: choice("How fast?"), Answers: []string{"Half speed"}}, []string{"<b>marlow</b> answered Mason: <b>Half speed</b>", "<b>marlow</b> respondeu a Mason", "<b>marlow</b> respondió a Mason"}},
		"two questions": {&prosav1.CardNote{By: me, Question: choice("How fast?", "Which color?"), Answers: []string{"Slow", "Red"}}, []string{"You answered Mason</span>", "Você respondeu a Mason</span>", "Respondiste a Mason</span>"}},
		"left to it":    {&prosav1.CardNote{By: me, Question: choice("How fast?")}, []string{"You let Mason decide", "Você deixou Mason decidir", "Dejaste que Mason decida"}},
		"refused":       {&prosav1.CardNote{By: me, Question: command, Body: "Not the saves."}, []string{"You did not allow Mason this: Not the saves.", "Você não permitiu isto a Mason: Not the saves.", "No le permitiste esto a Mason: Not the saves."}},
		"stuck":         {&prosav1.CardNote{By: &prosav1.Author{Kind: "agent", Name: "Mason", Face: "bear/1"}, Kind: "halted", To: boards.WaitsStuck, Body: "Which?"}, []string{"<b>Mason</b> does not get any further: Which?", "não consegue avançar: Which?", "no logra avanzar: Which?"}},
	} {
		n := tc.note
		n.Id, n.CreatedAt = 1, timestamppb.Now()
		if n.Kind == "" {
			n.Kind, n.Names = "asked", []string{"Mason"}
		}
		for i, l := range i18n.All {
			lines := newNoteLines(l, []*prosav1.CardNote{n}, "a@example.com")
			require.Len(t, lines, 1, name)
			line := string(lines[0].Line)
			if lines[0].Why != "" {
				line += ": " + lines[0].Why
			}
			require.Contains(t, line+"</span>", tc.says[i], name)
		}
	}

	f := testBoard()
	f.notes = []*prosav1.CardNote{
		{Id: 1, Kind: "asked", By: me, Names: []string{"Rook"}, Question: choice("How fast?", "Which color?"), Answers: []string{"Slow", "Red"}, CreatedAt: timestamppb.Now()},
		{Id: 2, Kind: "asked", By: me, Names: []string{"Rook"}, Question: choice(long), Answers: []string{"Yes"}, CreatedAt: timestamppb.Now()},
		{Id: 3, Kind: "asked", By: me, Names: []string{"Rook"}, Question: command, Body: "Not the saves.", CreatedAt: timestamppb.Now()},
	}
	page := getPage(t, boardsWith(t, f), "/boards/dungeon/2")
	for _, says := range []string{"<p>How fast?</p>", "<b>Slow</b>", "<p>Which color?</p>", "<b>Red</b>", "Show the whole question", "The end.</p>", "<p>Run a command</p>", "<code>rm -r saves</code>"} {
		require.Contains(t, page, says)
	}
	require.Equal(t, 1, strings.Count(page, "Show the whole question"), "only what is long is cut")
}

func TestACardSaysThatItsMachineIsAway(t *testing.T) {
	t.Parallel()
	seat := func(state string) []*prosav1.CardAgent {
		return []*prosav1.CardAgent{{AgentId: "a1", Name: "Rook", Face: "owl/1", RunsOn: "claude-code", Starts: "now", RunId: "r1", State: state}}
	}
	for state, says := range map[string]struct{ there, board, card string }{
		runs.Queued:  {"Rook starts soon", "Rook waits for studio, which is away", "studio is away. The agents of this card start when it is back."},
		runs.Running: {"Rook is working", "studio is away", "The agent may still be working there"},
	} {
		f, m := testBoard(), testMachine()
		m.Name = "studio"
		f.cards[0].Agents = seat(state)
		p := newBoardsPanel(t, f, &fakeRuns{machines: []*prosav1.Machine{m}})
		require.Contains(t, getPage(t, p, "/boards/dungeon"), says.there)
		m.Online = false
		page := getPage(t, p, "/boards/dungeon")
		require.Contains(t, page, says.board)
		require.NotContains(t, page, says.there)
		require.NotContains(t, page, "run-pulse", "nobody sees whether it works")
		require.Contains(t, getPage(t, p, "/boards/dungeon/1?only=card"), says.card)
	}

	f, m := testBoard(), testMachine()
	f.cards[0].Agents, m.Name, m.Online = seat(""), "studio", false
	f.cards[0].Agents[0].RunId = ""
	require.Contains(t, getPage(t, newBoardsPanel(t, f, &fakeRuns{machines: []*prosav1.Machine{m}}), "/boards/dungeon/1?only=card"), "start when it is back", "it says so before Start")
}
