package panel

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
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
	got    any // the last request that changes something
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
	f.got = req.Msg
	if f.refuse != nil {
		return nil, f.refuse
	}
	return connect.NewResponse(answer), nil
}

func (f *fakeBoards) SaveBoard(_ context.Context, req *connect.Request[prosav1.SaveBoardRequest]) (*connect.Response[prosav1.SaveBoardResponse], error) {
	return did(f, req, &prosav1.SaveBoardResponse{Board: &prosav1.Board{Id: "new-one"}})
}

func (f *fakeBoards) CreateCard(_ context.Context, req *connect.Request[prosav1.CreateCardRequest]) (*connect.Response[prosav1.CreateCardResponse], error) {
	return did(f, req, &prosav1.CreateCardResponse{})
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

func (f *fakeBoards) GiveCard(_ context.Context, req *connect.Request[prosav1.GiveCardRequest]) (*connect.Response[prosav1.GiveCardResponse], error) {
	return did(f, req, &prosav1.GiveCardResponse{})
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
				BoardId: "dungeon", Number: 2, Title: "Name the <hero>", Column: boards.Blocked, WaitsFor: boards.WaitsStuck, WaitsText: "Which name?", WaitsAgent: "Rook",
				Limits: &prosav1.CardLimits{Freedom: "edit", MaxUsd: 2, MaxTurns: 8}, MadeBy: &prosav1.Author{Kind: "agent", Name: "Wren", AgentId: "a2", Face: "fox/6", RunsOn: "codex"},
				Agents: []*prosav1.CardAgent{{AgentId: "a1", Name: "Rook", Face: "owl/1", RunsOn: "claude-code", Starts: "now", RunId: "r1", State: runs.Done, Turns: 1}},
			},
			{BoardId: "dungeon", Number: 3, Title: "Old", Column: boards.Done, Limits: &prosav1.CardLimits{Freedom: "edit"}},
		},
	}
}

func TestBoardHasItsFiveColumns(t *testing.T) {
	t.Parallel()
	p := newBoardsPanel(t, testBoard(), &fakeRuns{machines: []*prosav1.Machine{testMachine()}})
	body := getPage(t, p, "/boards/dungeon")
	at := 0
	for _, name := range []string{"Backlog", "To do", "In progress", "Blocked", "Done"} {
		next := strings.Index(body[at:], `data-name="`+name+`"`)
		require.GreaterOrEqual(t, next, 0, name)
		at += next
	}
	require.Contains(t, body, "Name the &lt;hero&gt;")
	require.Contains(t, body, "39 more", "old cards are a click away")
	require.Contains(t, getPage(t, p, "/boards"), "1 card needs you")
}

func TestACardOpensBesideItsBoard(t *testing.T) {
	t.Parallel()
	f := testBoard()
	f.notes = []*prosav1.CardNote{
		{Id: 1, Kind: "comment", By: &prosav1.Author{Kind: "agent", Name: "Rook", AgentId: "a1", Face: "owl/1", RunId: "r1"}, Body: "I need a <b>name</b>.", CreatedAt: timestamppb.Now()},
		{Id: 2, Kind: "moved", By: &prosav1.Author{Kind: "agent", Name: "Rook"}, From: boards.Doing, To: boards.Blocked, CreatedAt: timestamppb.Now()},
	}
	p := newBoardsPanel(t, f, &fakeRuns{machines: []*prosav1.Machine{testMachine()}})
	page := getPage(t, p, "/boards/dungeon/2")
	require.Contains(t, page, `data-list="backlog"`, "the board stays")
	require.Contains(t, page, "Which name?")
	require.Contains(t, page, `href="/agents/runs/r1"`, "the conversation is one step away")
	require.NotContains(t, page, "<b>name</b>", "what an agent wrote is no markup of the panel")
	require.Contains(t, page, "moved this from In progress to Blocked")
	require.Equal(t, http.StatusNotFound, pageStatus(t, p, "/boards/dungeon/nothing"))
	require.Equal(t, http.StatusNotFound, pageStatus(t, p, "/boards/dungeon/99"))
}

func TestWhatWaitsOnACardIsAmongTheAgents(t *testing.T) {
	t.Parallel()
	r := &fakeRuns{machines: []*prosav1.Machine{testMachine()}, runs: []*prosav1.Run{
		{Id: "r1", Title: "On a card", State: runs.Waiting, Card: "dungeon/2", Agent: "claude-code", DeviceId: "dev-1", CreatedAt: timestamppb.Now()},
		{Id: "r2", Title: "Alone", State: runs.Waiting, Agent: "claude-code", DeviceId: "dev-1", CreatedAt: timestamppb.Now()},
	}}
	p := newBoardsPanel(t, testBoard(), r)
	require.Equal(t, 2, p.needsYou(t.Context()), "a card counts once, with everybody on it")
	page := getPage(t, p, "/agents")
	require.Contains(t, page, "2 things need you")
	require.Contains(t, page, `href="/boards/dungeon/2"`)
	require.Contains(t, getPage(t, p, "/agents/runs/r1"), `href="/boards/dungeon/2">Back to the card`)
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

func TestGivingACardSaysWhoWhenAndHowMuch(t *testing.T) {
	t.Parallel()
	f := testBoard()
	p := newBoardsPanel(t, f, &fakeRuns{})
	form := url.Values{"seat-a1": {"2"}, "seat-a2": {"1"}, "freedom": {"edit"}, "usd": {"1,50"}, "turns": {"4"}, "may_ask": {"yes"}, "request": {"q1"}, "then": {"save"}}
	give := func() *prosav1.GiveCardRequest {
		f.got = nil
		rec := postForm(t, p, "/boards/dungeon/1/give", form, true)
		if rec.Code != http.StatusNoContent {
			require.Nil(t, f.got, rec.Body.String())
			return nil
		}
		return f.got.(*prosav1.GiveCardRequest)
	}
	req := give()
	require.False(t, req.Start, "saving starts nobody")
	require.Equal(t, []string{"a2", "a1"}, []string{req.Agents[0].Agent, req.Agents[1].Agent})
	require.Equal(t, []string{boards.StartsNow, boards.StartsAfter}, []string{req.Agents[0].Starts, req.Agents[1].Starts})
	require.InDelta(t, 1.5, req.Limits.MaxUsd, 0.001)
	require.True(t, req.Limits.MayAsk)
	require.False(t, req.Limits.MayStart)

	form.Set("seat-a1", "asked")
	form.Set("then", "start")
	req = give()
	require.True(t, req.Start)
	require.Equal(t, boards.StartsAsked, req.Agents[1].Starts)

	for field, values := range map[string][]string{"usd": {"", "0", "-1", "NaN", "a lot"}, "turns": {"", "0", "101", "x"}} {
		had := form.Get(field)
		for _, v := range values {
			form.Set(field, v)
			require.Nil(t, give(), "%s=%q", field, v)
		}
		form.Set(field, had)
	}
}

func TestARefusalAboutACardIsSaidInTheLanguageOfTheReader(t *testing.T) {
	t.Parallel()
	f := testBoard()
	f.refuse = connect.NewError(connect.CodeAborted, errors.New("somebody changed this card in the meantime. Look at it again before you save"))
	p := newBoardsPanel(t, f, &fakeRuns{})
	rec := postForm(t, p, "/boards/dungeon/1/edit", url.Values{"title": {"A map"}, "version": {"3"}}, true)
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Contains(t, rec.Body.String(), "Somebody changed this card in the meantime.")
	require.EqualValues(t, 3, f.got.(*prosav1.EditCardRequest).Version)
	_, known := knownRefusal(i18n.Find("pt-BR"), "Somebody changed this card in the meantime. Look at it again before you save.")
	require.True(t, known)
}

func TestABoardWithoutAFolder(t *testing.T) {
	t.Parallel()
	f := testBoard()
	f.boards[0].Folder, f.boards[0].DeviceId = "", ""
	p := newBoardsPanel(t, f, &fakeRuns{machines: []*prosav1.Machine{testMachine()}})
	require.Contains(t, getPage(t, p, "/boards/dungeon/1"), "this board has no folder to work in")

	rec := postForm(t, p, "/boards", url.Values{"name": {"  "}}, false)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	require.Nil(t, f.got)
	rec = postForm(t, p, "/boards", url.Values{"project": {"dev-1|/work/dungeon"}}, false)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Equal(t, "dungeon", f.got.(*prosav1.SaveBoardRequest).Name, "the folder names it")
}

func TestABoardWithoutCardsSaysHowToBegin(t *testing.T) {
	t.Parallel()
	f := testBoard()
	f.cards = nil
	p := newBoardsPanel(t, f, &fakeRuns{})
	require.Contains(t, getPage(t, p, "/boards/dungeon"), "Nothing is done yet.")
	f.boards = nil
	require.Contains(t, getPage(t, p, "/boards"), "Writing and moving cards costs nothing.")
}

func TestTheCardSaysWhereItsAgentsChangeFiles(t *testing.T) {
	t.Parallel()
	for folder, want := range map[string]string{
		"/work/dungeon": "Changes files in a copy that all agents of this card share.",
		"/work/notes":   "Changes files right in the project.",
		"/work/notes/a": "Changes files in a copy, or in the folder itself when it has no git.",
	} {
		f, m := testBoard(), testMachine()
		f.boards[0].Folder = folder
		m.Folders = []*prosav1.MachineFolder{{Path: "/work/dungeon", Name: "dungeon", Git: true}, {Path: "/work/notes", Name: "notes"}}
		require.Contains(t, getPage(t, newBoardsPanel(t, f, &fakeRuns{machines: []*prosav1.Machine{m}}), "/boards/dungeon/1"), want, folder)
	}
}

func TestOneChoiceOfWhoToAskIsMade(t *testing.T) {
	t.Parallel()
	f := testBoard()
	f.cards[0].Agents = f.cards[1].Agents
	p := newBoardsPanel(t, f, &fakeRuns{machines: []*prosav1.Machine{testMachine()}})
	for card, want := range map[string]string{"1": `name="ask" value="" checked`, "2": `name="ask" value="a1" checked`} {
		body := getPage(t, p, "/boards/dungeon/"+card)
		require.Contains(t, body, want)
		require.Len(t, regexp.MustCompile(`name="ask" value="[^"]*" checked`).FindAllString(body, -1), 1, "or the page takes the form for a draft")
	}
}

func TestACardInFullShowsIt(t *testing.T) {
	t.Parallel()
	f, m := testBoard(), testMachine()
	f.cards[1].Limits.Freedom, m.MaxFreedom = runs.Full, runs.Full
	p := newBoardsPanel(t, f, &fakeRuns{machines: []*prosav1.Machine{m}})
	require.Contains(t, getPage(t, p, "/boards/dungeon/2"), `name="freedom" value="full" checked`)
}

func TestAgentsThatShareAStepKeepTheirOrder(t *testing.T) {
	t.Parallel()
	form := url.Values{"order": {"a b c d f e "}, "seat-a": {"1"}, "seat-b": {"2"}, "seat-c": {"3"}, "seat-d": {"4"}, "seat-e": {"5"}, "seat-f": {"5"}, "seat-new": {"5"}}
	var got []string
	for _, s := range seatsOf(form) {
		got = append(got, s.Agent)
	}
	require.Equal(t, []string{"a", "b", "c", "d", "f", "e", "new"}, got)
}

func TestOneThatStartsAfterNobodyIsFirst(t *testing.T) {
	t.Parallel()
	f := testBoard()
	f.cards[0].Agents = []*prosav1.CardAgent{{AgentId: "a1", Name: "Rook", Face: "owl/1", RunsOn: "claude-code", Starts: boards.StartsAfter}}
	give := newGiveForm(i18n.Find("en-US"), f.cards[0], f.boards[0], nil, []*prosav1.Agent{{Id: "a1", Name: "Rook"}})
	require.Len(t, give.Rows, 1)
	require.Equal(t, []string{"1"}, selected(give.Rows[0].Choices))
}

func selected(list []option) (out []string) {
	for _, o := range list {
		if o.Selected {
			out = append(out, o.Value)
		}
	}
	return out
}

func TestWhatToDoAboutACardThatFailed(t *testing.T) {
	t.Parallel()
	f := testBoard()
	c := f.cards[1]
	c.WaitsFor, c.WaitsText, c.WaitsAgent = boards.WaitsFailed, "Its machine was away for more than 12 hours, so it did not start.", ""
	p := newBoardsPanel(t, f, &fakeRuns{machines: []*prosav1.Machine{testMachine()}})
	require.Contains(t, getPage(t, p, "/boards/dungeon/2"), "Choose an agent under Ask in a comment below, or start the card again.")
}
