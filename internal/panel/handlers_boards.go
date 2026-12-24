package panel

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/runs"
)

func (p *Panel) boardRoutes() {
	get := func(path string, h http.HandlerFunc) { p.mux.HandleFunc("GET "+path, p.requireSession(h)) }
	post := func(path string, h http.HandlerFunc) {
		p.mux.HandleFunc("POST "+path, p.requireSession(p.csrfProtected(h)))
	}
	get("/boards", p.handleBoards)
	post("/boards", p.handleSaveBoard)
	get("/boards/{board}", p.handleBoard)
	get("/boards/{board}/{card}", p.handleCard)
	post("/boards/{board}/cards", p.handleNewCard)
	post("/boards/{board}/{card}/{action}", p.handleCardAction)
}

// --- all boards --------------------------------------------------------------------

func (p *Panel) handleBoards(w http.ResponseWriter, r *http.Request) {
	p.boardsPage(w, r, r.URL.Query(), "")
}

func (p *Panel) boards(ctx context.Context) ([]*prosav1.Board, error) {
	resp, err := p.clients.Boards.ListBoards(ctx, connect.NewRequest(&prosav1.ListBoardsRequest{}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.Boards, nil
}

// boardsPage lists the boards, with the form that makes one. ?edit= changes a
// board, and ?place= is the project that a new one is for.
func (p *Panel) boardsPage(w http.ResponseWriter, r *http.Request, form url.Values, problem string) {
	l := langOf(r)
	list, err := p.boards(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	machines, err := p.machines(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	lines := p.newBoardLines(r, machines, list)
	out := make([]boardLine, 0, len(list))
	needs := int32(0)
	f := boardForm{Error: problem, RequestID: firstNonEmpty(form.Get("request"), rand.Text()), Name: form.Get("name")}
	chosen := form.Get("project")
	for _, b := range list {
		out = append(out, lines.of(b))
		needs += b.NeedsYou
		if b.Id != form.Get("edit") {
			continue
		}
		f.ID, f.Old = b.Id, b.Name
		if !form.Has("name") {
			f.Name = b.Name
		}
		if !form.Has("project") && b.Folder != "" {
			chosen = b.DeviceId + "|" + b.Folder
		}
	}
	if slug := form.Get("place"); slug != "" && chosen == "" {
		chosen = folderOf(machines, slug)
	}
	f.Projects = boardProjects(l, machines, chosen)
	headline := l.T("Boards")
	if needs > 0 {
		headline = l.N(needs, "{n} card needs you|{n} cards need you")
	}
	if problem != "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnprocessableEntity)
	}
	p.render(w, r, "boards", map[string]any{
		"Title": l.T("Boards"), "Nav": "projects", "CSRF": p.csrfFromRequest(r), "Headline": headline, "Boards": out, "Form": f,
	})
}

type boardForm struct {
	ID, Old, Name, Error, RequestID string
	Projects                        []optionGroup
}

// folderOf finds the project of a page on the machines that take runs.
func folderOf(machines []*prosav1.Machine, slug string) string {
	for _, m := range machines {
		for _, f := range m.Folders {
			if placeOf(firstNonEmpty(f.Remote, f.Path)).Slug == slug {
				return m.DeviceId + "|" + f.Path
			}
		}
	}
	return ""
}

func boardProjects(l *i18n.Locale, machines []*prosav1.Machine, chosen string) []optionGroup {
	form := url.Values{"project": {chosen}}
	c := newComposer(l, form, machines, nil, nil)
	out := []optionGroup{{Options: []option{{Label: l.T("No folder yet"), Selected: chosen == ""}}}}
	for _, g := range c.Projects {
		if g.Label != "" {
			out = append(out, g)
		}
	}
	return out
}

func (p *Panel) handleSaveBoard(w http.ResponseWriter, r *http.Request) {
	form, l := r.PostForm, langOf(r)
	device, folder, _ := strings.Cut(form.Get("project"), "|")
	name := strings.TrimSpace(form.Get("name"))
	if name == "" && folder != "" {
		name = path.Base(folder)
	}
	if name == "" {
		p.boardsPage(w, r, form, l.T("Give it a name, or choose the folder of a project."))
		return
	}
	resp, err := p.clients.Boards.SaveBoard(r.Context(), connect.NewRequest(&prosav1.SaveBoardRequest{
		Id: form.Get("edit"), Name: name, DeviceId: device, Folder: folder, AskedBy: p.whoAsks(r), RequestId: form.Get("request"),
	}))
	if said, ok := refusal(err); ok {
		p.boardsPage(w, r, form, refusalIn(l, said))
		return
	}
	if err != nil {
		slog.Error("boards.save failed", "err", err)
		p.unavailable(w, r, err)
		return
	}
	http.Redirect(w, r, boardURL(resp.Msg.Board.Id), http.StatusSeeOther)
}

// --- one board -----------------------------------------------------------------------

const (
	shownDone    = 30
	allShownDone = math.MaxInt32
)

func (p *Panel) handleBoard(w http.ResponseWriter, r *http.Request) { p.drawBoard(w, r, 0) }

// drawBoard draws a board, with a card beside it when open is its number.
func (p *Panel) drawBoard(w http.ResponseWriter, r *http.Request, open int32) {
	l, id := langOf(r), r.PathValue("board")
	all := r.URL.Query().Get("all") != ""
	most := int32(shownDone)
	if all {
		most = allShownDone
	}
	resp, err := p.clients.Boards.GetBoard(r.Context(), connect.NewRequest(&prosav1.GetBoardRequest{Id: id, DoneLimit: most}))
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	machines, err := p.machines(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	csrf := p.csrfFromRequest(r)
	head := p.newBoardLines(r, machines, []*prosav1.Board{resp.Msg.Board}).of(resp.Msg.Board)
	cols := boardColumns(l, csrf, resp.Msg, open)
	data := map[string]any{
		"Title": head.Name, "Nav": "projects", "Beside": "board", "CSRF": csrf, "Board": head, "Columns": cols, "First": firstColumn(cols),
		"LiveURL": withQuery(head.URL, url.Values{}, "all", r.URL.Query().Get("all")), "IsNew": len(resp.Msg.Cards) == 0,
	}
	if cols[len(cols)-1].Rest > 0 {
		data["AllURL"] = head.URL + "?all=yes"
	}
	if open > 0 {
		card, err := p.loadCard(r, id, open)
		if err != nil {
			p.unavailable(w, r, err)
			return
		}
		data["Card"], data["Title"], data["First"] = card, card.Title, card.Column
	}
	p.render(w, r, "board", data)
}

func (p *Panel) loadCard(r *http.Request, board string, number int32) (*cardPage, error) {
	l, ctx := langOf(r), r.Context()
	resp, err := p.clients.Boards.GetCard(ctx, connect.NewRequest(&prosav1.GetCardRequest{Card: &prosav1.CardRef{BoardId: board, Number: number}, WithChanges: true}))
	if err != nil {
		return nil, err
	}
	crew, err := p.clients.Agents.ListAgents(ctx, connect.NewRequest(&prosav1.ListAgentsRequest{}))
	if err != nil {
		return nil, err
	}
	machines, err := p.machines(ctx)
	if err != nil {
		return nil, err
	}
	var m *prosav1.Machine
	if i := slices.IndexFunc(machines, func(m *prosav1.Machine) bool { return m.DeviceId == resp.Msg.Board.DeviceId }); i >= 0 {
		m = machines[i]
	}
	page := newCardPage(l, p.csrfFromRequest(r), resp.Msg, crew.Msg.Agents, m)
	page.Board = p.newBoardLines(r, machines, []*prosav1.Board{resp.Msg.Board}).of(resp.Msg.Board)
	page.Land = page.Board.Land
	return page, nil
}

func (p *Panel) handleCard(w http.ResponseWriter, r *http.Request) {
	number, err := strconv.ParseInt(r.PathValue("card"), 10, 32)
	if err != nil || number < 1 {
		p.missing(w, r)
		return
	}
	// The card alone, for the page that is open already.
	if r.Header.Get("HX-Request") == "" && r.URL.Query().Get("only") == "" {
		p.drawBoard(w, r, int32(number))
		return
	}
	card, err := p.loadCard(r, r.PathValue("board"), int32(number))
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	p.render(w, r, "card", card)
}

func (p *Panel) handleNewCard(w http.ResponseWriter, r *http.Request) {
	board, form := r.PathValue("board"), r.PostForm
	_, err := p.clients.Boards.CreateCard(r.Context(), connect.NewRequest(&prosav1.CreateCardRequest{
		BoardId: board, Title: form.Get("title"), Column: form.Get("column"), AskedBy: p.whoAsks(r), RequestId: form.Get("request"),
	}))
	p.didOnBoard(w, r, err, boardURL(board))
}

func (p *Panel) handleCardAction(w http.ResponseWriter, r *http.Request) {
	board, action, form, by := r.PathValue("board"), r.PathValue("action"), r.PostForm, p.whoAsks(r)
	number, err := strconv.ParseInt(r.PathValue("card"), 10, 32)
	if err != nil {
		p.missing(w, r)
		return
	}
	ctx, card, to := r.Context(), &prosav1.CardRef{BoardId: board, Number: int32(number)}, cardURL(board, int32(number))
	switch action {
	case "move":
		after, _ := strconv.ParseInt(form.Get("after"), 10, 32)
		_, err = p.clients.Boards.MoveCard(ctx, connect.NewRequest(&prosav1.MoveCardRequest{Card: card, Column: form.Get("column"), After: int32(after), AskedBy: by}))
	case "edit":
		version, _ := strconv.ParseInt(form.Get("version"), 10, 32)
		title, body := form.Get("title"), form.Get("body")
		_, err = p.clients.Boards.EditCard(ctx, connect.NewRequest(&prosav1.EditCardRequest{Card: card, Version: int32(version), Title: &title, Body: &body, AskedBy: by}))
	case "comment":
		_, err = p.clients.Boards.CommentCard(ctx, connect.NewRequest(&prosav1.CommentCardRequest{
			Card: card, Body: form.Get("body"), Ask: form.Get("ask"), AskedBy: by, RequestId: form.Get("request"),
		}))
	case "give":
		var req *prosav1.GiveCardRequest
		if req, err = giveRequest(langOf(r), form); err != nil {
			break
		}
		req.Card, req.AskedBy = card, by
		_, err = p.clients.Boards.GiveCard(ctx, connect.NewRequest(req))
	case "stop", runs.OrderKeep, runs.OrderBranch, runs.OrderDiscard, "remove":
		_, err = p.clients.Boards.ControlCard(ctx, connect.NewRequest(&prosav1.ControlCardRequest{Card: card, Action: action, AskedBy: by}))
		if action == "remove" {
			to = boardURL(board)
		}
	default:
		p.missing(w, r)
		return
	}
	if err == nil && action == "remove" && r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", to)
	}
	p.didOnBoard(w, r, err, to)
}

func giveRequest(l *i18n.Locale, form url.Values) (*prosav1.GiveCardRequest, error) {
	req := &prosav1.GiveCardRequest{Agents: seatsOf(form), Start: form.Get("then") == "start", RequestId: form.Get("request")}
	if form.Get("freedom") == "" { // the limits are those of another card
		return req, nil
	}
	usd, err := strconv.ParseFloat(strings.TrimPrefix(strings.TrimSpace(strings.ReplaceAll(form.Get("usd"), ",", ".")), "$"), 64)
	if err != nil || !(usd > 0) {
		return nil, badForm(l.T("The limit is an amount of dollars, such as {example}.", "example", l.Decimal(2.5, 2)))
	}
	turns, err := strconv.ParseInt(strings.TrimSpace(form.Get("turns")), 10, 32)
	if err != nil || turns < 1 || turns > boards.MaxTurns {
		return nil, badForm(l.T("The number of turns goes from 1 to {most}.", "most", boards.MaxTurns))
	}
	req.Limits = &prosav1.CardLimits{
		Freedom: form.Get("freedom"), MaxUsd: usd, MaxTurns: int32(turns), MayAsk: form.Get("may_ask") != "", MayStart: form.Get("may_start") != "",
	}
	return req, nil
}

// badForm is what the panel itself says about a form, in the reader's language.
type badForm string

func (b badForm) Error() string { return string(b) }

// didOnBoard answers a form of a board or a card.
func (p *Panel) didOnBoard(w http.ResponseWriter, r *http.Request, err error, to string) {
	l := langOf(r)
	var bad badForm
	said, refused := refusal(err)
	words := refusalIn(l, said)
	if errors.As(err, &bad) {
		refused, words = true, string(bad)
	}
	switch {
	case refused && r.Header.Get("HX-Request") != "":
		http.Error(w, words, http.StatusConflict)
	case refused:
		p.answer(w, r, http.StatusConflict, trouble{Title: l.T("That did not work"), Text: words, URL: to, Action: l.T("Back to the board")})
	case err != nil:
		slog.Error("board action failed", "path", r.URL.Path, "err", err)
		p.unavailable(w, r, err)
	default:
		p.settled(w, r, to)
	}
}

// boardStrip are a few boards on the page of the projects.
type boardStrip struct{ Boards []boardLine }

const someBoards = 4

func (p *Panel) someBoards(r *http.Request) *boardStrip {
	list, err := p.boards(r.Context())
	if err != nil {
		slog.Warn("boards did not load", "err", err)
		return nil
	}
	lines, out := p.newBoardLines(r, nil, list), &boardStrip{}
	for _, b := range list[:min(len(list), someBoards)] {
		out.Boards = append(out.Boards, lines.of(b))
	}
	return out
}

// boardOf is the address of the board of a project, or of the form that makes
// one, with what the link says.
func (p *Panel) boardOf(r *http.Request, slug string) *choice {
	list, err := p.boards(r.Context())
	if err != nil {
		slog.Warn("boards did not load", "err", err)
		return nil
	}
	l := langOf(r)
	for _, b := range list {
		if (b.Remote != "" || b.Folder != "") && boardPlace(b).Slug == slug {
			return &choice{Label: l.T("Open its board"), URL: boardURL(b.Id)}
		}
	}
	return &choice{Label: l.T("Make a board"), URL: withQuery("/boards", url.Values{"place": {slug}}) + "#new"}
}

// --- cards on other pages ---------------------------------------------------------------

// waitingCards are the cards that need the owner, on every board.
func (p *Panel) waitingCards(r *http.Request, machines []*prosav1.Machine) ([]cardLine, error) {
	resp, err := p.clients.Boards.ListCards(r.Context(), connect.NewRequest(&prosav1.ListCardsRequest{NeedsYou: true, Limit: 200}))
	if err != nil || len(resp.Msg.Cards) == 0 {
		return nil, err
	}
	all, err := p.boards(r.Context())
	if err != nil {
		return nil, err
	}
	lines, lands := p.newBoardLines(r, machines, all), map[string]string{}
	for _, b := range all {
		lands[b.Id] = lines.of(b).Land
	}
	out := make([]cardLine, 0, len(resp.Msg.Cards))
	for _, c := range resp.Msg.Cards {
		line := newCardLine(langOf(r), p.csrfFromRequest(r), c)
		line.Land = lands[c.BoardId]
		out = append(out, line)
	}
	return out, nil
}
