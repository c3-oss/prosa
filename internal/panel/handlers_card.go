package panel

import (
	"crypto/rand"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/runs"
)

// withCard reads which card an address is about.
func (p *Panel) withCard(h func(http.ResponseWriter, *http.Request, *prosav1.CardRef)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		number, err := strconv.ParseInt(r.PathValue("card"), 10, 32)
		if err != nil || number < 1 {
			p.missing(w, r)
			return
		}
		h(w, r, &prosav1.CardRef{BoardId: r.PathValue("board"), Number: int32(number)})
	}
}

func (p *Panel) handleCard(w http.ResponseWriter, r *http.Request, ref *prosav1.CardRef) {
	// The card alone, for the page that is open already.
	if r.Header.Get("HX-Request") == "" && r.URL.Query().Get("only") != "card" {
		p.drawBoard(w, r, ref.Number)
		return
	}
	card, err := p.loadCard(r, ref.BoardId, ref.Number)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	p.render(w, r, "card", card)
}

func (p *Panel) readCard(r *http.Request, ref *prosav1.CardRef) (*prosav1.GetCardResponse, error) {
	resp, err := p.clients.Boards.GetCard(r.Context(), connect.NewRequest(&prosav1.GetCardRequest{Card: ref}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// --- who works on it ---------------------------------------------------------------------

func (p *Panel) handleAssignees(w http.ResponseWriter, r *http.Request, ref *prosav1.CardRef) {
	p.drawAssignees(w, r, ref, nil)
}

// drawAssignees draws the list of agents to choose from. card is what it holds, if that
// is known already.
func (p *Panel) drawAssignees(w http.ResponseWriter, r *http.Request, ref *prosav1.CardRef, card *prosav1.Card) {
	l := langOf(r)
	has, err := p.readCard(r, ref)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	if card != nil {
		has.Card = card
	}
	crew, err := p.crew(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	list := assignees(l, p.csrfFromRequest(r), has.Card, has.Board, crew)
	if r.Header.Get("HX-Request") != "" {
		p.render(w, r, "assignees", list)
		return
	}
	p.render(w, r, "board_form", map[string]any{
		"Title": l.T("Assign agents"), "Nav": "boards", "CSRF": p.csrfFromRequest(r), "Assignees": list, "About": has.Card.Title, "Back": cardURL(ref.BoardId, ref.Number),
	})
}

// handleAssign puts one agent on a card or takes it off. A form without scripts sends all
// of them.
func (p *Panel) handleAssign(w http.ResponseWriter, r *http.Request, ref *prosav1.CardRef) {
	form, by, ctx, to := r.PostForm, p.whoAsks(r), r.Context(), cardURL(ref.BoardId, ref.Number)
	if form.Has("on") {
		resp, err := p.clients.Boards.AssignCard(ctx, connect.NewRequest(&prosav1.AssignCardRequest{
			Card: ref, Agent: form.Get("agent"), On: form.Get("on") != "", Starts: form.Get("starts"), AskedBy: by,
		}))
		if err != nil || r.Header.Get("HX-Request") == "" || form.Has("starts") {
			p.didOnBoard(w, r, err, to)
			return
		}
		p.drawAssignees(w, r, ref, resp.Msg.Card)
		return
	}
	has, err := p.readCard(r, ref)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	err = p.assignOnly(r, ref, has.Card, form["agent"])
	p.didOnBoard(w, r, err, to)
}

// assignOnly leaves exactly these agents on a card.
func (p *Panel) assignOnly(r *http.Request, ref *prosav1.CardRef, card *prosav1.Card, agents []string) error {
	set := func(id string, on bool) error {
		_, err := p.clients.Boards.AssignCard(r.Context(), connect.NewRequest(&prosav1.AssignCardRequest{Card: ref, Agent: id, On: on, AskedBy: p.whoAsks(r)}))
		return err
	}
	for _, a := range card.GetAgents() {
		if !slices.Contains(agents, a.AgentId) {
			if err := set(a.AgentId, false); err != nil {
				return err
			}
		}
	}
	for _, id := range agents {
		if err := set(id, true); err != nil {
			return err
		}
	}
	return nil
}

// --- a new card, and its text --------------------------------------------------------------

type cardForm struct {
	URL, Back, CSRF, RequestID string
	Title, Body                formField
	Columns                    []choice
	Agents                     *chooser
	Faces                      []faceLine // those who are chosen, in their order
	Cost                       string
	Version                    int32
	Theirs                     *theirs
	Refused                    trouble
}

func newCardForm(l *i18n.Locale, title, body string) cardForm {
	return cardForm{
		Title: formField{Name: "title", Label: l.T("Title"), Value: title, First: true, Attrs: `maxlength="200"`},
		Body:  formField{Name: "body", Label: l.T("Description"), Value: body, Kind: "long", Optional: true, Placeholder: l.T("What it is about, and when it is done")},
	}
}

func (p *Panel) handleNewCard(w http.ResponseWriter, r *http.Request) { p.newCardPage(w, r, trouble{}) }

func (p *Panel) newCardPage(w http.ResponseWriter, r *http.Request, refused trouble) {
	l, form, id := langOf(r), r.Form, r.PathValue("board")
	if form == nil {
		form = r.URL.Query()
	}
	resp, err := p.clients.Boards.GetBoard(r.Context(), connect.NewRequest(&prosav1.GetBoardRequest{Id: id}))
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	crew, err := p.crew(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	f := newCardForm(l, form.Get("title"), form.Get("body"))
	f.URL, f.Back, f.CSRF, f.RequestID, f.Refused = boardURL(id)+"/new", boardURL(id), p.csrfFromRequest(r), firstNonEmpty(form.Get("request"), rand.Text()), refused
	col := firstNonEmpty(form.Get("column"), boards.Todo)
	for _, one := range []string{boards.Backlog, boards.Todo} {
		f.Columns = append(f.Columns, choice{Value: one, Label: columnName(l, one), Current: one == col})
	}
	turn := map[string]int{}
	for _, id := range form["agent"] {
		if at := slices.IndexFunc(crew, func(a *prosav1.Agent) bool { return a.Id == id }); at >= 0 && turn[id] == 0 {
			turn[id] = len(turn) + 1
			f.Faces = append(f.Faces, faceLine{id, crew[at].Name, faceOf(crew[at].Face, crew[at].RunsOn)})
		}
	}
	if options := agentOptions(l, crew, turn); len(options) > 0 {
		f.Agents = &chooser{Name: "agent", Label: l.T("Assign agents"), Many: true, Groups: []chooserGroup{{Options: options}}}
	}
	if resp.Msg.Board.Folder != "" {
		f.Cost = l.T("Up to {amount} // that agents may spend", "amount", l.USD(boards.DefaultUSD))
	}
	if refused.Text != "" {
		p.status(w, r, http.StatusUnprocessableEntity)
	}
	p.render(w, r, "board_form", map[string]any{"Title": l.T("New card"), "Nav": "boards", "CSRF": f.CSRF, "Card": f})
}

func (p *Panel) handleMakeCard(w http.ResponseWriter, r *http.Request) {
	l, form, board, by := langOf(r), r.PostForm, r.PathValue("board"), p.whoAsks(r)
	agents, start := form["agent"], form.Get("then") == "start"
	quick := r.Header.Get("HX-Request") != "" // the field in a column
	refuse := func(err error) {
		words, refused := whyNot(l, err)
		if !refused || quick {
			p.didOnBoard(w, r, err, boardURL(board))
			return
		}
		p.newCardPage(w, r, trouble{Text: words})
	}
	if start && len(agents) == 0 {
		refuse(badForm(l.T("Assign an agent first, so that somebody can start.")))
		return
	}
	resp, err := p.clients.Boards.CreateCard(r.Context(), connect.NewRequest(&prosav1.CreateCardRequest{
		BoardId: board, Title: form.Get("title"), Body: form.Get("body"), Column: form.Get("column"), AskedBy: by, RequestId: form.Get("request"),
	}))
	if err != nil {
		refuse(err)
		return
	}
	card := resp.Msg.Card
	ref, to := &prosav1.CardRef{BoardId: card.BoardId, Number: card.Number}, boardURL(board)
	// The card is there from here on, and sending the form again finds it, maybe
	// with other words.
	if err := p.writeAgain(r, ref, card); err != nil {
		refuse(err)
		return
	}
	if len(agents) > 0 {
		if err := p.assignOnly(r, ref, card, agents); err != nil {
			refuse(err)
			return
		}
	}
	if start {
		if _, err := p.clients.Boards.ControlCard(r.Context(), connect.NewRequest(&prosav1.ControlCardRequest{Card: ref, Action: runs.OrderStart, AskedBy: by, RequestId: "start " + form.Get("request")})); err != nil {
			refuse(err)
			return
		}
	}
	p.settled(w, r, to)
}

// writeAgain brings a card that an earlier try made to what the form says now.
func (p *Panel) writeAgain(r *http.Request, ref *prosav1.CardRef, card *prosav1.Card) error {
	form, by := r.PostForm, p.whoAsks(r)
	plain := func(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }
	if title, body := plain(form.Get("title")), plain(form.Get("body")); title != card.Title || body != plain(card.Body) {
		if _, err := p.clients.Boards.EditCard(r.Context(), connect.NewRequest(&prosav1.EditCardRequest{Card: ref, Version: card.Version, Title: &title, Body: &body, AskedBy: by})); err != nil {
			return err
		}
	}
	if to := form.Get("column"); to != "" && to != card.Column {
		_, err := p.clients.Boards.MoveCard(r.Context(), connect.NewRequest(&prosav1.MoveCardRequest{Card: ref, Column: to, AskedBy: by}))
		return err
	}
	return nil
}

func (p *Panel) handleCardText(w http.ResponseWriter, r *http.Request, ref *prosav1.CardRef) {
	p.cardTextPage(w, r, ref, nil)
}

// cardTextPage is the form with the text of a card. change puts in what somebody typed.
func (p *Panel) cardTextPage(w http.ResponseWriter, r *http.Request, ref *prosav1.CardRef, change func(*prosav1.Card, *cardForm)) {
	l := langOf(r)
	has, err := p.readCard(r, ref)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	f := newCardForm(l, has.Card.Title, has.Card.Body)
	f.Back, f.CSRF, f.Version = cardURL(ref.BoardId, ref.Number), p.csrfFromRequest(r), has.Card.Version
	f.URL = f.Back + "/edit"
	if change != nil {
		change(has.Card, &f)
		p.status(w, r, http.StatusUnprocessableEntity)
	}
	p.render(w, r, "board_form", map[string]any{"Title": l.T("Edit card"), "Nav": "boards", "CSRF": f.CSRF, "Card": f})
}

func (p *Panel) handleEditCard(w http.ResponseWriter, r *http.Request, ref *prosav1.CardRef) {
	l, form := langOf(r), r.PostForm
	version, _ := strconv.ParseInt(form.Get("version"), 10, 32)
	title, body := form.Get("title"), form.Get("body")
	_, err := p.clients.Boards.EditCard(r.Context(), connect.NewRequest(&prosav1.EditCardRequest{Card: ref, Version: int32(version), Title: &title, Body: &body, AskedBy: p.whoAsks(r)}))
	words, refused := whyNot(l, err)
	if !refused {
		p.didOnBoard(w, r, err, cardURL(ref.BoardId, ref.Number))
		return
	}
	p.cardTextPage(w, r, ref, func(now *prosav1.Card, f *cardForm) {
		f.Title.Value, f.Body.Value = title, body
		if connect.CodeOf(err) == connect.CodeAborted {
			f.Theirs = &theirs{Said: l.T("Somebody changed this card while you were writing. What you wrote is still here, and saving it now replaces theirs."), Text: strings.TrimSpace(now.Title + "\n\n" + now.Body)}
			return
		}
		f.Refused.Text = words
	})
}

// --- its limits ------------------------------------------------------------------------------

func (p *Panel) handleLimits(w http.ResponseWriter, r *http.Request, ref *prosav1.CardRef) {
	p.limitsPage(w, r, ref, nil)
}

func (p *Panel) limitsPage(w http.ResponseWriter, r *http.Request, ref *prosav1.CardRef, change func(*limitsForm)) {
	l := langOf(r)
	has, err := p.readCard(r, ref)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	m, err := p.machineOf(r.Context(), has.Board)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	f := newLimitsForm(l, p.csrfFromRequest(r), has.Card, has.Board, m)
	if change != nil {
		change(&f)
		p.status(w, r, http.StatusUnprocessableEntity)
	}
	p.render(w, r, "board_form", map[string]any{"Title": l.T("Limits"), "Nav": "boards", "CSRF": f.CSRF, "Limits": f})
}

func (p *Panel) handleSetLimits(w http.ResponseWriter, r *http.Request, ref *prosav1.CardRef) {
	l, form, by := langOf(r), r.PostForm, p.whoAsks(r)
	limits, err := limitsOf(l, form)
	switch {
	case err != nil:
	case form.Get("then") == "start":
		_, err = p.clients.Boards.ControlCard(r.Context(), connect.NewRequest(&prosav1.ControlCardRequest{Card: ref, Action: runs.OrderStart, AskedBy: by, Limits: limits, RequestId: form.Get("request")}))
	default:
		_, err = p.clients.Boards.EditCard(r.Context(), connect.NewRequest(&prosav1.EditCardRequest{Card: ref, Limits: limits, AskedBy: by}))
	}
	words, refused := whyNot(l, err)
	if !refused {
		p.didOnBoard(w, r, err, cardURL(ref.BoardId, ref.Number))
		return
	}
	p.limitsPage(w, r, ref, func(f *limitsForm) {
		f.USD.Value, f.Turns.Value, f.MayAsk, f.Refused.Text = form.Get("usd"), form.Get("turns"), form.Get("may_ask") != "", words
		for i := range f.Freedoms {
			f.Freedoms[i].Selected = f.Freedoms[i].Value == form.Get("freedom")
		}
	})
}

// moreLimits are the limits that "Allow $2.00 more" asks for: dollars and turns.
func (p *Panel) moreLimits(r *http.Request, ref *prosav1.CardRef, more string) (*prosav1.CardLimits, error) {
	usd, turns, _ := strings.Cut(more, " ")
	money, err1 := strconv.ParseFloat(usd, 64)
	n, err2 := strconv.ParseInt(turns, 10, 32)
	if err := errors.Join(err1, err2); err != nil {
		return nil, badForm(langOf(r).T("That did not work"))
	}
	has, err := p.readCard(r, ref)
	if err != nil {
		return nil, err
	}
	limits := has.Card.Limits
	limits.MaxUsd, limits.MaxTurns = max(limits.MaxUsd, money), max(limits.MaxTurns, int32(n))
	return limits, nil
}

// --- everything else that one press does ----------------------------------------------------

func (p *Panel) handleCardAction(w http.ResponseWriter, r *http.Request, ref *prosav1.CardRef) {
	action, form, by, ctx, to := r.PathValue("action"), r.PostForm, p.whoAsks(r), r.Context(), cardURL(ref.BoardId, ref.Number)
	var err error
	switch action {
	case "move":
		req := &prosav1.MoveCardRequest{Card: ref, Column: form.Get("column"), AskedBy: by}
		after, _ := strconv.ParseInt(form.Get("after"), 10, 32)
		req.After = int32(after)
		_, err = p.clients.Boards.MoveCard(ctx, connect.NewRequest(req))
	case "comment":
		_, err = p.clients.Boards.CommentCard(ctx, connect.NewRequest(&prosav1.CommentCardRequest{
			Card: ref, Body: form.Get("body"), Ask: form.Get("ask"), AskedBy: by, RequestId: form.Get("request"),
		}))
	case runs.OrderStart, "stop", runs.OrderKeep, runs.OrderBranch, runs.OrderDiscard, "remove":
		req := &prosav1.ControlCardRequest{Card: ref, Action: action, AskedBy: by, RequestId: form.Get("request"), Onto: form.Get("onto")}
		if more := form.Get("limits"); more != "" && action == runs.OrderStart {
			if req.Limits, err = p.moreLimits(r, ref, more); err != nil {
				break
			}
		}
		_, err = p.clients.Boards.ControlCard(ctx, connect.NewRequest(req))
		if action == "remove" && err == nil {
			if to = boardURL(ref.BoardId); r.Header.Get("HX-Request") != "" {
				w.Header().Set("HX-Redirect", to)
			}
		}
	default:
		p.missing(w, r)
		return
	}
	p.didOnBoard(w, r, err, to)
}
