package panel

import (
	"context"
	"crypto/rand"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/i18n"
)

func (p *Panel) crewRoutes() {
	get := func(path string, h http.HandlerFunc) { p.mux.HandleFunc("GET "+path, p.requireSession(h)) }
	post := func(path string, h http.HandlerFunc) {
		p.mux.HandleFunc("POST "+path, p.requireSession(p.csrfProtected(h)))
	}
	get("/agents", p.handleCrew)
	get("/agents/new", p.handleNewAgent)
	post("/agents/new", p.handleMakeAgent)
	get("/agents/new/how", p.handleCrewHow)
	get("/agents/{id}", p.agentTab("overview"))
	// The words below /agents/{id} are not in the patterns: /agents/runs/{id} is one too.
	get("/agents/{id}/{page}", func(w http.ResponseWriter, r *http.Request) {
		switch page := r.PathValue("page"); page {
		case "instructions", "skills", "settings":
			p.agentTab(page)(w, r)
		case "assign":
			p.handleAssignCard(w, r)
		default:
			p.missing(w, r)
		}
	})
	post("/agents/{id}/{page}", func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("page") {
		case "instructions":
			p.handleInstructions(w, r)
		case "skills":
			p.handleSkillSwitch(w, r)
		case "settings":
			p.handleAgentSettings(w, r)
		case "assign":
			p.handleGiveCard(w, r)
		case "remove":
			p.handleRemoveAgent(w, r)
		default:
			p.missing(w, r)
		}
	})
	p.skillRoutes()
}

func (p *Panel) crew(ctx context.Context) ([]*prosav1.Agent, error) {
	resp, err := p.clients.Agents.ListAgents(ctx, connect.NewRequest(&prosav1.ListAgentsRequest{}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.Agents, nil
}

func (p *Panel) skills(ctx context.Context) ([]*prosav1.Skill, error) {
	resp, err := p.clients.Agents.ListSkills(ctx, connect.NewRequest(&prosav1.ListSkillsRequest{}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.Skills, nil
}

func (p *Panel) allCards(ctx context.Context) ([]*prosav1.Card, error) {
	resp, err := p.clients.Boards.ListCards(ctx, connect.NewRequest(&prosav1.ListCardsRequest{Limit: -1}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.Cards, nil
}

// drawCrew renders a page below Agents.
func (p *Panel) drawCrew(w http.ResponseWriter, r *http.Request, view, tab, title string, refused bool, more map[string]any) {
	data := map[string]any{"Title": title, "Nav": "agents", "CSRF": p.csrfFromRequest(r), "Tabs": agentsTabs(langOf(r), tab)}
	for k, v := range more {
		data[k] = v
	}
	if refused {
		p.status(w, r, http.StatusUnprocessableEntity)
	}
	p.render(w, r, view, data)
}

// --- all of them -----------------------------------------------------------------------

func (p *Panel) handleCrew(w http.ResponseWriter, r *http.Request) {
	l, csrf := langOf(r), p.csrfFromRequest(r)
	crew, err := p.crew(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	cards, err := p.allCards(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	works := agentWorks(l, cards)
	lines := make([]crewLine, 0, len(crew))
	for _, a := range crew {
		lines = append(lines, newCrewLine(l, csrf, a, works[a.Id]))
	}
	slices.SortStableFunc(lines, func(a, b crewLine) int { return a.rank - b.rank })
	p.drawCrew(w, r, "crew", "agents", l.T("Agents"), false, map[string]any{"Crew": lines, "Blank": blank{
		Title: l.T("No agents yet"), Text: l.T("An agent has a name, instructions and skills. You assign it cards on your boards."), Action: l.T("New agent"), URL: "/agents/new",
	}})
}

// --- a new one ----------------------------------------------------------------------------

func (p *Panel) handleNewAgent(w http.ResponseWriter, r *http.Request) {
	l, q := langOf(r), r.URL.Query()
	crew, err := p.crew(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	a, from := &prosav1.Agent{Face: freeFace(crew)}, q.Get("from")
	if from != "" {
		if a = starterAgent(l, from); a == nil {
			p.missing(w, r)
			return
		}
		a.Name = freeName(a.Name, crew)
	}
	if id := q.Get("copy"); id != "" {
		resp, err := p.clients.Agents.GetAgent(r.Context(), connect.NewRequest(&prosav1.GetAgentRequest{Id: id}))
		if err != nil {
			p.unavailable(w, r, err)
			return
		}
		a, from = resp.Msg.Agent, "copy"
		a.Id, a.Version, a.Name = "", 0, freeName(a.Name, crew)
	}
	p.newAgentPage(w, r, a, a.RunsOn, from, trouble{})
}

// newAgentPage draws the form for a new agent. drawnFor is what the choices in it were
// made for, and from is where it began.
func (p *Panel) newAgentPage(w http.ResponseWriter, r *http.Request, a *prosav1.Agent, drawnFor, from string, refused trouble) {
	l := langOf(r)
	f, err := p.formFor(r, a, drawnFor)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	f.Refused, f.RequestID = refused, firstNonEmpty(r.PostFormValue("request"), rand.Text())
	p.drawCrew(w, r, "crew_new", "agents", l.T("New agent"), refused.Text != "", map[string]any{"Form": f, "Starters": starterViews(l, from), "From": from})
}

func (p *Panel) formFor(r *http.Request, a *prosav1.Agent, drawnFor string) (*agentForm, error) {
	machines, err := p.machines(r.Context())
	if err != nil {
		return nil, err
	}
	skills, err := p.skills(r.Context())
	if err != nil {
		return nil, err
	}
	if a.RunsOn == "" { // the first one that a machine has ready
		for _, name := range engines {
			ready := slices.ContainsFunc(machines, func(m *prosav1.Machine) bool {
				return slices.ContainsFunc(m.Agents, func(on *prosav1.MachineAgent) bool { return on.Name == name && on.Problem == "" })
			})
			if ready {
				a.RunsOn = name
				break
			}
		}
	}
	l := langOf(r)
	f := newAgentForm(l, a, newCrewHow(l, machines, a, drawnFor), skills)
	f.CSRF = p.csrfFromRequest(r)
	return f, nil
}

// handleCrewHow draws the choices again after "runs on" changed.
func (p *Panel) handleCrewHow(w http.ResponseWriter, r *http.Request) {
	machines, err := p.machines(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	q := r.URL.Query()
	p.render(w, r, "crew_how", newCrewHow(langOf(r), machines, agentOf(q), q.Get("drawn_for")))
}

func (p *Panel) handleMakeAgent(w http.ResponseWriter, r *http.Request) {
	l, form := langOf(r), r.PostForm
	a := agentOf(form)
	again := func(words string) {
		p.newAgentPage(w, r, a, form.Get("drawn_for"), form.Get("from"), trouble{Text: words})
	}
	// Without scripts, or with a quick finger, the choices are still for another one.
	if form.Get("drawn_for") != a.RunsOn {
		again(l.T("The settings changed with what you chose. Look at them, then save again."))
		return
	}
	a.Id, a.Version = "", 0
	resp, err := p.clients.Agents.SaveAgent(r.Context(), connect.NewRequest(&prosav1.SaveAgentRequest{Agent: a, AskedBy: p.whoAsks(r), RequestId: form.Get("request")}))
	if words, refused := whyNot(l, err); refused {
		again(words)
		return
	}
	if err != nil {
		slog.Error("agents.save failed", "err", err)
		p.unavailable(w, r, err)
		return
	}
	http.Redirect(w, r, agentURL(resp.Msg.Agent.Id), http.StatusSeeOther)
}

// --- one ------------------------------------------------------------------------------------

// agentPage is one agent. Tab says which of the rest is there.
type agentPage struct {
	*prosav1.Agent
	URL, CSRF, Tab string
	Looks          template.HTML
	Tabs           []choice
	Menu           rowMenu
	Work           *agentWork
	On             template.HTML
	Model, Access  string
	SkillLinks     []namedLink
	Spent, Used    string
	Form           *agentForm
	Skills         []skillSwitch
	SkillsOn       string
	Versions       []versionLine
	Shown          *versionLine // the earlier version whose instructions are in the form
	Prompt         string
	Theirs         *theirs
	Refused        trouble
}

type skillSwitch struct {
	Name, About, URL string
	On               bool
}

func (p *Panel) agentTab(tab string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { p.agentPage(w, r, tab, nil) }
}

// agentPage draws a tab of an agent. change puts in what somebody typed, after it was
// refused.
func (p *Panel) agentPage(w http.ResponseWriter, r *http.Request, tab string, change func(*agentPage)) {
	l, csrf := langOf(r), p.csrfFromRequest(r)
	resp, err := p.clients.Agents.GetAgent(r.Context(), connect.NewRequest(&prosav1.GetAgentRequest{Id: r.PathValue("id")}))
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	a := resp.Msg.Agent
	page := &agentPage{Agent: a, URL: agentURL(a.Id), CSRF: csrf, Tab: tab, Looks: faceOf(a.Face, a.RunsOn), Menu: agentMenu(l, csrf, a), Prompt: a.Prompt}
	page.Menu.Items = page.Menu.Items[1:] // the page has a button for the first
	for _, one := range []struct{ id, label string }{
		{"overview", l.T("Overview")}, {"instructions", l.T("Instructions // of a skill or an agent")}, {"skills", l.T("Skills")}, {"settings", l.T("Settings")},
	} {
		at := page.URL
		if one.id != "overview" {
			at += "/" + one.id
		}
		page.Tabs = append(page.Tabs, choice{Label: one.label, URL: at, Current: one.id == tab})
	}
	switch tab {
	case "overview":
		var cards []*prosav1.Card
		if cards, err = p.allCards(r.Context()); err == nil {
			page.overview(l, a, agentWorks(l, cards)[a.Id])
		}
	case "instructions":
		err = page.instructions(l, r.URL.Query().Get("version"), resp.Msg.Versions)
	case "skills":
		var skills []*prosav1.Skill
		if skills, err = p.skills(r.Context()); err == nil {
			page.switches(l, a, skills)
		}
	case "settings":
		page.Form, err = p.formFor(r, a, a.RunsOn)
	}
	if errors.Is(err, errNoVersion) {
		p.missing(w, r)
		return
	}
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	if change != nil {
		change(page)
	}
	p.drawCrew(w, r, "crew_member", "agents", a.Name, change != nil, map[string]any{"Page": page})
}

var errNoVersion = errors.New("no such version")

const shownLately = 10

func (page *agentPage) overview(l *i18n.Locale, a *prosav1.Agent, w *agentWork) {
	if page.Work = w; w == nil {
		page.Work = &agentWork{}
	}
	page.Work.Lately = page.Work.Lately[:min(shownLately, len(page.Work.Lately))]
	page.On, page.Model, page.Access = agentMark(a.RunsOn), engineWords(l, a), freedomName(l, a.Freedom)
	for _, s := range a.Skills {
		page.SkillLinks = append(page.SkillLinks, namedLink{s, skillURL(s)})
	}
	if a.Runs > 0 {
		page.Spent, page.Used = firstNonEmpty(runCost(l, a.CostUsd), l.USD(0)), l.N(a.Runs, "in {n} run|in {n} runs")
	}
}

// instructions shows the newest text, or that of an earlier version.
func (page *agentPage) instructions(l *i18n.Locale, version string, all []*prosav1.Agent) error {
	shown := page.Agent.Version
	if version != "" {
		n, err := strconv.ParseInt(version, 10, 32)
		if i := slices.IndexFunc(all, func(v *prosav1.Agent) bool { return int64(v.Version) == n }); err == nil && i >= 0 {
			page.Prompt, shown = all[i].Prompt, all[i].Version
		} else {
			return errNoVersion
		}
	}
	page.Versions = versionLines(l, all, shown)
	for i := range page.Versions {
		if page.Versions[i].Shown && !page.Versions[i].Now {
			page.Shown = &page.Versions[i]
		}
	}
	return nil
}

func (page *agentPage) switches(l *i18n.Locale, a *prosav1.Agent, skills []*prosav1.Skill) {
	on := 0
	for _, s := range skills {
		one := skillSwitch{Name: s.Name, About: s.Description, URL: skillURL(s.Name), On: slices.Contains(a.Skills, s.Name)}
		if one.On {
			on++
		}
		page.Skills = append(page.Skills, one)
	}
	page.SkillsOn = l.T("{n} of {all} on // skills", "n", on, "all", len(skills))
}

// changeAgent changes one part of an agent and leaves what somebody else changed
// meanwhile. same compares that part of two versions: when the part itself is not as it
// was in version base, nothing is saved, and now and the versions come back.
func (p *Panel) changeAgent(r *http.Request, base int32, same func(a, b *prosav1.Agent) bool, set func(*prosav1.Agent)) (all []*prosav1.Agent, saved bool, err error) {
	for range 4 {
		resp, err := p.clients.Agents.GetAgent(r.Context(), connect.NewRequest(&prosav1.GetAgentRequest{Id: r.PathValue("id")}))
		if err != nil {
			return nil, false, err
		}
		all = resp.Msg.Versions
		now := all[0]
		if i := slices.IndexFunc(all, func(v *prosav1.Agent) bool { return v.Version == base }); i > 0 && !same(all[i], now) {
			return all, false, nil
		}
		next := proto.CloneOf(now)
		set(next)
		if same(now, next) {
			return all, true, nil
		}
		_, err = p.clients.Agents.SaveAgent(r.Context(), connect.NewRequest(&prosav1.SaveAgentRequest{Agent: next, AskedBy: p.whoAsks(r)}))
		if connect.CodeOf(err) != connect.CodeAborted || err == nil {
			return all, err == nil, err
		}
	}
	return nil, false, connect.NewError(connect.CodeUnavailable, errors.New("too many changes at once"))
}

func formVersion(r *http.Request) int32 {
	version, _ := strconv.ParseInt(r.PostForm.Get("version"), 10, 32)
	return int32(version)
}

func (p *Panel) handleInstructions(w http.ResponseWriter, r *http.Request) {
	l, prompt := langOf(r), strings.ReplaceAll(r.PostForm.Get("prompt"), "\r\n", "\n")
	all, done, err := p.changeAgent(r, formVersion(r), func(a, b *prosav1.Agent) bool { return a.Prompt == b.Prompt }, func(a *prosav1.Agent) { a.Prompt = prompt })
	words, refused := whyNot(l, err)
	switch {
	case refused || err == nil && !done:
		p.agentPage(w, r, "instructions", func(page *agentPage) {
			page.Prompt, page.Refused.Text = prompt, words
			if !refused {
				now := all[0]
				page.Theirs = newTheirs(l, now.Version, now.MadeBy, now.MadeVia, "", now.Prompt)
			}
		})
	case err != nil:
		p.unavailable(w, r, err)
	default:
		http.Redirect(w, r, agentURL(r.PathValue("id"))+"/instructions", http.StatusSeeOther)
	}
}

// handleSkillSwitch turns one skill on or off, whatever else changed meanwhile.
func (p *Panel) handleSkillSwitch(w http.ResponseWriter, r *http.Request) {
	skill, on := r.PostForm.Get("skill"), r.PostForm.Get("on") != ""
	_, _, err := p.changeAgent(r, 0, func(a, b *prosav1.Agent) bool { return slices.Equal(a.Skills, b.Skills) }, func(a *prosav1.Agent) {
		a.Skills = slices.DeleteFunc(a.Skills, func(s string) bool { return s == skill })
		if on {
			a.Skills = append(a.Skills, skill)
			slices.Sort(a.Skills)
		}
	})
	p.didOnBoard(w, r, err, agentURL(r.PathValue("id"))+"/skills")
}

func sameSettings(a, b *prosav1.Agent) bool {
	return a.Name == b.Name && a.Face == b.Face && a.About == b.About && a.RunsOn == b.RunsOn && a.Profile == b.Profile && a.Model == b.Model && a.Effort == b.Effort && a.Freedom == b.Freedom
}

func (p *Panel) handleAgentSettings(w http.ResponseWriter, r *http.Request) {
	l, typed, drawnFor := langOf(r), agentOf(r.PostForm), r.PostForm.Get("drawn_for")
	set := func(a *prosav1.Agent) {
		a.Name, a.Face, a.About, a.RunsOn, a.Profile, a.Model, a.Effort, a.Freedom = typed.Name, typed.Face, typed.About, typed.RunsOn, typed.Profile, typed.Model, typed.Effort, typed.Freedom
	}
	again := func(words string, theirs *theirs) {
		id := r.PathValue("id")
		typed.Id = id
		f, err := p.formFor(r, typed, drawnFor)
		if err != nil {
			p.unavailable(w, r, err)
			return
		}
		p.agentPage(w, r, "settings", func(page *agentPage) {
			f.Version = page.Version
			page.Form, page.Refused.Text, page.Theirs = f, words, theirs
		})
	}
	if drawnFor != typed.RunsOn {
		again(l.T("The settings changed with what you chose. Look at them, then save again."), nil)
		return
	}
	all, done, err := p.changeAgent(r, formVersion(r), sameSettings, set)
	words, refused := whyNot(l, err)
	switch {
	case refused:
		again(words, nil)
	case err != nil:
		p.unavailable(w, r, err)
	case !done:
		now, changed := all[0], ""
		if i := slices.IndexFunc(all, func(v *prosav1.Agent) bool { return v.Version == formVersion(r) }); i >= 0 {
			changed = l.List(changedParts(l, all[i], now))
		}
		again("", newTheirs(l, now.Version, now.MadeBy, now.MadeVia, changed, ""))
	default:
		http.Redirect(w, r, agentURL(r.PathValue("id")), http.StatusSeeOther)
	}
}

func (p *Panel) handleRemoveAgent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, err := p.clients.Agents.RemoveAgent(r.Context(), connect.NewRequest(&prosav1.RemoveAgentRequest{Id: id}))
	p.wentAway(w, r, err, "/agents", agentURL(id))
}

// wentAway answers after something was removed, or says why it was not.
func (p *Panel) wentAway(w http.ResponseWriter, r *http.Request, err error, list, back string) {
	l := langOf(r)
	words, refused := whyNot(l, err)
	switch script := r.Header.Get("HX-Request") != ""; {
	case refused && script:
		http.Error(w, words, http.StatusConflict)
	case refused:
		p.answer(w, r, http.StatusConflict, trouble{Title: l.T("That did not work"), Text: words, URL: back, Action: l.T("Back")})
	case err != nil:
		p.unavailable(w, r, err)
	case script:
		w.Header().Set("HX-Redirect", list)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Redirect(w, r, list, http.StatusSeeOther)
	}
}

// --- a card for it --------------------------------------------------------------------------

type giveForm struct {
	URL, Back, CSRF, Name string
	Cards                 []optionGroup
	Blank                 string
	Refused               trouble
}

func (p *Panel) handleAssignCard(w http.ResponseWriter, r *http.Request) { p.giveCardPage(w, r, "") }

// giveCardPage has the open cards of all boards that the agent is not on yet.
func (p *Panel) giveCardPage(w http.ResponseWriter, r *http.Request, problem string) {
	l := langOf(r)
	resp, err := p.clients.Agents.GetAgent(r.Context(), connect.NewRequest(&prosav1.GetAgentRequest{Id: r.PathValue("id")}))
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	cards, err := p.allCards(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	a := resp.Msg.Agent
	f := giveForm{URL: agentURL(a.Id) + "/assign", Back: agentURL(a.Id), CSRF: p.csrfFromRequest(r), Name: a.Name, Refused: trouble{Text: problem}}
	byBoard := map[string]*optionGroup{}
	var order []*optionGroup
	for _, col := range []string{boards.Todo, boards.Backlog, boards.Doing, boards.Blocked} {
		for _, c := range cards {
			if c.Column != col || slices.ContainsFunc(c.Agents, func(on *prosav1.CardAgent) bool { return on.AgentId == a.Id }) {
				continue
			}
			g := byBoard[c.BoardId]
			if g == nil {
				g = &optionGroup{Label: c.BoardName}
				byBoard[c.BoardId], order = g, append(order, g)
			}
			g.Options = append(g.Options, option{Value: boards.Ref(c.BoardId, c.Number), Label: c.Title, Note: columnName(l, c.Column)})
		}
	}
	for _, g := range order {
		f.Cards = append(f.Cards, *g)
	}
	p.drawCrew(w, r, "crew_give", "agents", l.T("Assign a card"), problem != "", map[string]any{"Give": f})
}

func (p *Panel) handleGiveCard(w http.ResponseWriter, r *http.Request) {
	l := langOf(r)
	board, number, ok := boards.ParseRef(r.PostForm.Get("card"))
	if !ok {
		p.giveCardPage(w, r, l.T("Choose a card first."))
		return
	}
	_, err := p.clients.Boards.AssignCard(r.Context(), connect.NewRequest(&prosav1.AssignCardRequest{
		Card: &prosav1.CardRef{BoardId: board, Number: number}, Agent: r.PathValue("id"), On: true, AskedBy: p.whoAsks(r),
	}))
	if words, refused := whyNot(l, err); refused {
		p.giveCardPage(w, r, words)
		return
	}
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	http.Redirect(w, r, cardURL(board, number), http.StatusSeeOther)
}
