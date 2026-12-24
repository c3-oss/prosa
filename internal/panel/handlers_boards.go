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
	"strings"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
)

// prefLastBoard is the board that Boards in the bar opens.
const prefLastBoard = "boards.last"

func (p *Panel) boardRoutes() {
	get := func(path string, h http.HandlerFunc) { p.mux.HandleFunc("GET "+path, p.requireSession(h)) }
	post := func(path string, h http.HandlerFunc) {
		p.mux.HandleFunc("POST "+path, p.requireSession(p.csrfProtected(h)))
	}
	get("/boards", p.handleBoards)
	get("/boards/new", p.handleBoardForm)
	post("/boards/new", p.handleSaveBoard)
	get("/boards/{board}", func(w http.ResponseWriter, r *http.Request) { p.drawBoard(w, r, 0) })
	get("/boards/{board}/settings", p.handleBoardForm)
	post("/boards/{board}/settings", p.handleSaveBoard)
	post("/boards/{board}/delete", p.handleDeleteBoard)

	get("/boards/{board}/new", p.handleNewCard)
	post("/boards/{board}/new", p.handleMakeCard)
	get("/boards/{board}/{card}", p.withCard(p.handleCard))
	get("/boards/{board}/{card}/assign", p.withCard(p.handleAssignees))
	post("/boards/{board}/{card}/assign", p.withCard(p.handleAssign))
	get("/boards/{board}/{card}/edit", p.withCard(p.handleCardText))
	post("/boards/{board}/{card}/edit", p.withCard(p.handleEditCard))
	get("/boards/{board}/{card}/limits", p.withCard(p.handleLimits))
	post("/boards/{board}/{card}/limits", p.withCard(p.handleSetLimits))
	post("/boards/{board}/{card}/{action}", p.withCard(p.handleCardAction))
}

func (p *Panel) boards(ctx context.Context) ([]*prosav1.Board, error) {
	resp, err := p.clients.Boards.ListBoards(ctx, connect.NewRequest(&prosav1.ListBoardsRequest{}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.Boards, nil
}

// handleBoards goes to the board that was open last.
func (p *Panel) handleBoards(w http.ResponseWriter, r *http.Request) {
	list, err := p.boards(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	if len(list) == 0 {
		l := langOf(r)
		p.render(w, r, "boards", map[string]any{"Title": l.T("Boards"), "Nav": "boards", "CSRF": p.csrfFromRequest(r), "Blank": blank{
			Title: l.T("No boards yet"), Text: l.T("A board has the tasks of a project as cards. You do them yourself, or assign them to your agents."),
			Action: l.T("New board"), URL: "/boards/new", Dialog: true,
		}})
		return
	}
	newest := slices.MaxFunc(list, func(a, b *prosav1.Board) int { return a.UpdatedAt.AsTime().Compare(b.UpdatedAt.AsTime()) })
	to := newest.Id
	if prefs, err := p.preferencesFor(r.Context(), p.whoIs(r).Email); err == nil {
		if last := prefs[prefLastBoard]; slices.ContainsFunc(list, func(b *prosav1.Board) bool { return b.Id == last }) {
			to = last
		}
	}
	http.Redirect(w, r, boardURL(to), http.StatusSeeOther)
}

// --- one board -----------------------------------------------------------------------

const (
	shownDone    = 30
	allShownDone = math.MaxInt32
)

// drawBoard draws a board, with a card over it when open is its number.
func (p *Panel) drawBoard(w http.ResponseWriter, r *http.Request, open int32) {
	l, id, ctx, csrf := langOf(r), r.PathValue("board"), r.Context(), p.csrfFromRequest(r)
	most := int32(shownDone)
	if r.URL.Query().Get("all") != "" {
		most = allShownDone
	}
	resp, err := p.clients.Boards.GetBoard(ctx, connect.NewRequest(&prosav1.GetBoardRequest{Id: id, DoneLimit: most}))
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	id = resp.Msg.Board.Id
	list, err := p.boards(ctx)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	crew, err := p.crew(ctx)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	m, err := p.machineOf(ctx, resp.Msg.Board)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	head := newBoardHead(l, csrf, p.boardLines(r, list, id), resp.Msg, crew, m)
	cols := boardColumns(l, csrf, resp.Msg, m)
	data := map[string]any{
		"Title": head.Name, "Nav": "boards", "Beside": "board", "CSRF": csrf, "Head": head, "Columns": cols, "First": firstColumn(cols),
		"LiveURL": withQuery(head.URL, url.Values{}, "all", r.URL.Query().Get("all")),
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
	p.rememberBoard(r, id)
	p.render(w, r, "board", data)
}

func (p *Panel) rememberBoard(r *http.Request, id string) {
	email := p.whoIs(r).Email
	if prefs, err := p.preferencesFor(r.Context(), email); err == nil && email != "" && prefs[prefLastBoard] != id {
		p.setPreference(r.Context(), email, prefLastBoard, id)
	}
}

func (p *Panel) loadCard(r *http.Request, board string, number int32) (*cardPage, error) {
	l, ctx := langOf(r), r.Context()
	resp, err := p.clients.Boards.GetCard(ctx, connect.NewRequest(&prosav1.GetCardRequest{Card: &prosav1.CardRef{BoardId: board, Number: number}, WithChanges: true}))
	if err != nil {
		return nil, err
	}
	crew, err := p.crew(ctx)
	if err != nil {
		return nil, err
	}
	m, err := p.machineOf(ctx, resp.Msg.Board)
	if err != nil {
		return nil, err
	}
	page := newCardPage(l, p.csrfFromRequest(r), resp.Msg, crew, m, p.whoAsks(r))
	page.Board = p.boardLines(r, []*prosav1.Board{resp.Msg.Board}, "")[0]
	return page, nil
}

// machineOf is where the agents of a board work, or nil.
func (p *Panel) machineOf(ctx context.Context, b *prosav1.Board) (*prosav1.Machine, error) {
	machines, err := p.machines(ctx)
	if err != nil {
		return nil, err
	}
	if i := slices.IndexFunc(machines, func(m *prosav1.Machine) bool { return m.DeviceId == b.GetDeviceId() }); i >= 0 {
		return machines[i], nil
	}
	return nil, nil
}

// --- the form of a board ----------------------------------------------------------------

type boardForm struct {
	URL, Back, CSRF, RequestID string
	Is                         string // the name of the board that it changes
	Name                       formField
	Places                     []optionGroup
	Machines                   bool
	Refused                    trouble
}

func (p *Panel) handleBoardForm(w http.ResponseWriter, r *http.Request) {
	p.boardForm(w, r, r.URL.Query(), trouble{})
}

// boardForm draws the form with what is in it. ?place= is the project that a new board
// is for.
func (p *Panel) boardForm(w http.ResponseWriter, r *http.Request, form url.Values, refused trouble) {
	l, ctx, id := langOf(r), r.Context(), r.PathValue("board")
	machines, err := p.machines(ctx)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	f := boardForm{
		URL: "/boards/new", Back: "/boards", CSRF: p.csrfFromRequest(r), RequestID: firstNonEmpty(form.Get("request"), rand.Text()), Machines: len(machines) > 0, Refused: refused,
		Name: formField{Name: "name", Label: l.T("Name"), Value: form.Get("name"), First: true},
	}
	title, chosen := l.T("New board"), form.Get("project")
	if id != "" {
		resp, err := p.clients.Boards.GetBoard(ctx, connect.NewRequest(&prosav1.GetBoardRequest{Id: id}))
		if err != nil {
			p.unavailable(w, r, err)
			return
		}
		b := resp.Msg.Board
		title, f.URL, f.Back, f.Is = l.T("Board settings"), boardURL(id)+"/settings", boardURL(id), b.Name
		if !form.Has("name") {
			f.Name.Value = b.Name
		}
		if !form.Has("project") && b.Folder != "" {
			chosen = b.DeviceId + "|" + b.Folder
		}
	} else if slug := form.Get("place"); slug != "" && chosen == "" {
		chosen = folderOf(machines, slug)
		f.Name.Value = firstNonEmpty(f.Name.Value, path.Base(slug))
	}
	f.Places = workPlaces(l, machines, chosen)
	if refused.Text != "" {
		p.status(w, r, http.StatusUnprocessableEntity)
	}
	p.render(w, r, "board_form", map[string]any{"Title": title, "Nav": "boards", "CSRF": f.CSRF, "Board": f})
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

func workPlaces(l *i18n.Locale, machines []*prosav1.Machine, chosen string) []optionGroup {
	c := newComposer(l, url.Values{"project": {chosen}}, machines, nil, nil)
	out := []optionGroup{{Options: []option{{Label: l.T("Not yet // the folder of a board"), Selected: chosen == ""}}}}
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
	resp, err := p.clients.Boards.SaveBoard(r.Context(), connect.NewRequest(&prosav1.SaveBoardRequest{
		Id: r.PathValue("board"), Name: strings.TrimSpace(form.Get("name")), DeviceId: device, Folder: folder, AskedBy: p.whoAsks(r), RequestId: form.Get("request"),
	}))
	if said, ok := refusal(err); ok {
		p.boardForm(w, r, form, trouble{Text: refusalIn(l, said)})
		return
	}
	if err != nil {
		slog.Error("boards.save failed", "err", err)
		p.unavailable(w, r, err)
		return
	}
	http.Redirect(w, r, boardURL(resp.Msg.Board.Id), http.StatusSeeOther)
}

func (p *Panel) handleDeleteBoard(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("board")
	_, err := p.clients.Boards.RemoveBoard(r.Context(), connect.NewRequest(&prosav1.RemoveBoardRequest{Id: id, AskedBy: p.whoAsks(r)}))
	p.wentAway(w, r, err, "/boards", boardURL(id))
}

// boardOf is the address of the board of a project, or of the form that makes one, with
// what the link says.
func (p *Panel) boardOf(r *http.Request, slug string) *menuItem {
	list, err := p.boards(r.Context())
	if err != nil {
		slog.Warn("boards did not load", "err", err)
		return nil
	}
	l := langOf(r)
	for _, b := range list {
		if (b.Remote != "" || b.Folder != "") && boardPlace(b).Slug == slug {
			return &menuItem{Label: l.T("Open its board"), URL: boardURL(b.Id)}
		}
	}
	return &menuItem{Label: l.T("New board"), URL: withQuery("/boards/new", url.Values{"place": {slug}}), Dialog: true}
}

// --- cards on other pages ---------------------------------------------------------------

// waitingCards are the cards that need the person, on every board.
func (p *Panel) waitingCards(ctx context.Context, most int32) ([]*prosav1.Card, error) {
	resp, err := p.clients.Boards.ListCards(ctx, connect.NewRequest(&prosav1.ListCardsRequest{NeedsYou: true, Limit: most}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.Cards, nil
}

// badForm is what the panel itself says about a form, in the reader's language.
type badForm string

func (b badForm) Error() string { return string(b) }

// whyNot gives the words for a person when err refuses something.
func whyNot(l *i18n.Locale, err error) (words string, refused bool) {
	var bad badForm
	if errors.As(err, &bad) {
		return string(bad), true
	}
	text, ok := refusal(err)
	if !ok {
		return "", false
	}
	return refusalIn(l, text), true
}

// didOnBoard answers a form of a board or a card.
func (p *Panel) didOnBoard(w http.ResponseWriter, r *http.Request, err error, to string) {
	l := langOf(r)
	words, refused := whyNot(l, err)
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
