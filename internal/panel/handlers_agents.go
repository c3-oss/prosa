package panel

import (
	"context"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/render"
	"github.com/c3-oss/prosa/internal/runs"
)

const (
	finishedRuns    = 12
	allFinishedRuns = 1000
	// liveTurns bounds how much of a conversation an open page holds. Past it,
	// the page goes on with the last laterTurns.
	liveTurns  = 5000
	laterTurns = 500
)

func (p *Panel) agentRoutes() {
	get := func(path string, h http.HandlerFunc) { p.mux.HandleFunc("GET "+path, p.requireSession(h)) }
	post := func(path string, h http.HandlerFunc) {
		p.mux.HandleFunc("POST "+path, p.requireSession(p.csrfProtected(h)))
	}
	get("/agents", p.handleAgents)
	get("/agents/settings", p.handleRunSettings)
	get("/agents/count", p.handleNeedsYou)
	post("/agents/start", p.handleStartRun)
	post("/agents/machines/{id}/forget", p.handleForgetMachine)
	get("/agents/runs/{id}", p.handleRun)
	post("/agents/runs/{id}/{action}", p.handleRunAction)
}

// --- the Agents page -------------------------------------------------------------

func (p *Panel) handleAgents(w http.ResponseWriter, r *http.Request) {
	p.agentsPage(w, r, r.URL.Query(), "")
}

// agentsPage draws the page with the form as it was filled in. problem says
// why it did not go through.
func (p *Panel) agentsPage(w http.ResponseWriter, r *http.Request, form url.Values, problem string) {
	l := langOf(r)
	machines, err := p.machines(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	all := form.Get("all") != ""
	most := int32(200)
	if all {
		most = allFinishedRuns
	}
	list, more, err := p.allRuns(r.Context(), most)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	lines := p.newRunLines(r, machines, list)
	var needs, working, next, later, finished []runLine
	for _, run := range list {
		line := lines.of(run)
		switch {
		case line.NeedsYou() && line.CardURL != "": // its card says so
		case line.NeedsYou():
			needs = append(needs, line)
		case run.State == runs.Running:
			working = append(working, line)
		case run.State == runs.Queued:
			next = append(next, line)
		case run.State == runs.Saved:
			later = append(later, line)
		default:
			finished = append(finished, line)
		}
	}
	slices.SortStableFunc(next, func(a, b runLine) int { return a.CreatedAt.AsTime().Compare(b.CreatedAt.AsTime()) })
	cards, err := p.waitingCards(r, machines)
	if err != nil {
		slog.Warn("cards that wait did not load", "err", err)
	}
	data := map[string]any{
		"Title": l.T("Agents"), "Nav": "agents", "CSRF": p.csrfFromRequest(r), "Headline": agentsHeadline(l, len(needs)+len(cards), len(working), len(machines)),
		"Cards": cards, "Needs": needs, "Working": working, "Next": next, "Later": later, "LiveURL": withQuery("/agents", url.Values{}, "all", form.Get("all")),
		"Tabs": agentsTabs(l, "runs"),
	}
	if len(finished) > finishedRuns+3 && !all {
		data["AllURL"] = "/agents?all=yes"
		if !more { // or else the number would be wrong
			data["FinishedCount"] = len(finished)
		}
		finished = finished[:finishedRuns]
	}
	data["Finished"] = finished
	views := make([]machineView, 0, len(machines))
	for _, m := range machines {
		views = append(views, newMachineView(l, m))
	}
	data["Machines"] = views
	if len(machines) > 0 {
		c, err := p.compose(r, form, machines, list)
		if err != nil {
			p.unavailable(w, r, err)
			return
		}
		c.Error = problem
		data["Composer"] = c
	}
	if problem != "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnprocessableEntity)
	}
	p.render(w, r, "agents", data)
}

// allRuns are the runs that something can still happen with, however old, and
// the last ones that ended. more says that there are older ones.
func (p *Panel) allRuns(ctx context.Context, most int32) (list []*prosav1.Run, more bool, err error) {
	seen := map[string]bool{}
	for _, ask := range []*prosav1.ListRunsRequest{
		{NeedsYou: true, Limit: 1000},
		{States: []string{runs.Running, runs.Queued, runs.Saved}, Limit: 1000},
		{States: []string{runs.Done, runs.Failed, runs.Stopped, runs.Interrupted}, Limit: most},
	} {
		resp, err := p.clients.Runs.ListRuns(ctx, connect.NewRequest(ask))
		if err != nil {
			return nil, false, err
		}
		more = ask.Limit == most && len(resp.Msg.Runs) == int(most)
		for _, run := range resp.Msg.Runs {
			if !seen[run.Id] {
				seen[run.Id] = true
				list = append(list, run)
			}
		}
	}
	slices.SortStableFunc(list, func(a, b *prosav1.Run) int { return b.UpdatedAt.AsTime().Compare(a.UpdatedAt.AsTime()) })
	return list, more, nil
}

func agentsHeadline(l *i18n.Locale, needs, working, machines int) string {
	switch {
	case machines == 0:
		return l.T("Start agents from here")
	case needs > 0:
		return l.N(needs, "{n} thing needs you|{n} things need you")
	case working > 0:
		return l.N(working, "{n} agent is working|{n} agents are working")
	}
	return l.T("No agent is working")
}

func (p *Panel) machines(ctx context.Context) ([]*prosav1.Machine, error) {
	resp, err := p.clients.Runs.ListMachines(ctx, connect.NewRequest(&prosav1.ListMachinesRequest{}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.Machines, nil
}

// compose fills the form for a run: ?session= goes on with a session, ?again=
// starts from what another run was asked, and ?change= is a saved run itself.
func (p *Panel) compose(r *http.Request, form url.Values, machines []*prosav1.Machine, recent []*prosav1.Run) (*composer, error) {
	var (
		source *runSource
		last   *prosav1.Run
		behind []behindLine
	)
	if len(recent) > 0 {
		last = recent[0]
	}
	if id := form.Get("again"); id != "" && form.Get("prompt") == "" {
		resp, err := p.clients.Runs.GetRun(r.Context(), connect.NewRequest(&prosav1.GetRunRequest{Id: id}))
		if err != nil {
			return nil, err
		}
		last, form = resp.Msg.Run, againForm(resp.Msg)
	}
	change, seen := form.Get("change"), ""
	if change != "" {
		resp, err := p.clients.Runs.GetRun(r.Context(), connect.NewRequest(&prosav1.GetRunRequest{Id: change}))
		switch {
		case connect.CodeOf(err) == connect.CodeNotFound && form.Has("project"): // what was written is still good for a new run
			change = ""
		case err != nil:
			return nil, err
		default:
			if resp.Msg.Run.State != runs.Saved {
				change = ""
			} else {
				for _, m := range resp.Msg.Messages[min(1, len(resp.Msg.Messages)):] {
					behind = append(behind, behindLine{runs.Title(m.Body), mayDo(langOf(r), m.Freedom)})
				}
			}
			seen = firstNonEmpty(form.Get("seen"), resp.Msg.Run.UpdatedAt.AsTime().Format(time.RFC3339Nano))
			if !form.Has("project") { // the page was just opened
				last, form = resp.Msg.Run, againForm(resp.Msg)
				if change != "" {
					form.Set("freedom", last.Freedom)
				}
			}
		}
	}
	if id := form.Get("session"); id != "" {
		resp, err := p.clients.Sessions.Get(r.Context(), connect.NewRequest(&prosav1.GetRequest{Id: id, TurnLimit: 1}))
		if err != nil {
			return nil, err
		}
		source = newRunSource(langOf(r), resp.Msg.Session)
		theirs, err := p.clients.Runs.ListRuns(r.Context(), connect.NewRequest(&prosav1.ListRunsRequest{SessionId: id, Limit: 1}))
		if err != nil {
			return nil, err
		}
		if of := theirs.Msg.Runs; len(of) > 0 && of[0].Id != change {
			source.RunURL = "/agents/runs/" + of[0].Id
		}
	}
	c := newComposer(langOf(r), form, machines, source, last)
	c.Change, c.Seen, c.Behind = change, seen, behind
	return c, nil
}

// againForm asks for what a run was asked first. Full freedom is for one time,
// and a session that the run went on with is its own by now.
func againForm(old *prosav1.GetRunResponse) url.Values {
	run, form := old.Run, url.Values{}
	if len(old.Messages) > 0 {
		form.Set("prompt", old.Messages[0].Body)
	}
	if run.Freedom != runs.Full {
		form.Set("freedom", run.Freedom)
	}
	if run.InPlace {
		form.Set("in_place", "yes")
	}
	if run.LimitUsd > 0 {
		form.Set("limit", strconv.FormatFloat(run.LimitUsd, 'f', -1, 64))
	}
	if from := firstNonEmpty(run.ResumeSessionId, run.ContextSessionId); from != "" {
		form.Set("session", from)
	}
	for name, value := range map[string]string{
		"project": run.DeviceId + "|" + run.Folder, "agent": run.Agent, "model": run.Model, "model_of": run.Agent, "effort": run.Effort, "profile": run.Profile,
	} {
		form.Set(name, value)
	}
	return form
}

// handleRunSettings draws the settings again after a choice.
func (p *Panel) handleRunSettings(w http.ResponseWriter, r *http.Request) {
	machines, err := p.machines(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	c, err := p.compose(r, r.URL.Query(), machines, nil)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	p.render(w, r, "run_settings", c)
}

func (p *Panel) handleStartRun(w http.ResponseWriter, r *http.Request) {
	machines, err := p.machines(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	c, err := p.compose(r, r.PostForm, machines, nil)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	req, err := c.request(r.PostForm, p.whoAsks(r))
	if err != nil {
		p.agentsPage(w, r, r.PostForm, err.Error())
		return
	}
	run, err := p.askFor(r.Context(), req, r.PostForm)
	if connect.CodeOf(err) == connect.CodeAborted {
		r.PostForm.Del("seen") // sending it again is meant
	}
	if connect.CodeOf(err) == connect.CodeNotFound {
		p.agentsPage(w, r, r.PostForm, langOf(r).T("This is not here anymore."))
		return
	}
	if said, ok := refusal(err); ok {
		p.agentsPage(w, r, r.PostForm, refusalIn(langOf(r), said))
		return
	}
	if err != nil {
		slog.Error("runs.create failed", "err", err)
		p.unavailable(w, r, err)
		return
	}
	to := "/agents/runs/" + run.Id
	if req.SaveOnly {
		to = "/agents#later"
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// askFor makes a run, or changes the saved one that the form is about.
func (p *Panel) askFor(ctx context.Context, req *prosav1.CreateRunRequest, form url.Values) (*prosav1.Run, error) {
	if change := form.Get("change"); change != "" {
		msg := &prosav1.ChangeRunRequest{Id: change, Run: req}
		if seen, err := time.Parse(time.RFC3339Nano, form.Get("seen")); err == nil {
			msg.Seen = timestamppb.New(seen)
		}
		resp, err := p.clients.Runs.ChangeRun(ctx, connect.NewRequest(msg))
		if err != nil {
			return nil, err
		}
		return resp.Msg.Run, nil
	}
	resp, err := p.clients.Runs.CreateRun(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	return resp.Msg.Run, nil
}

func (p *Panel) whoAsks(r *http.Request) string {
	s, _ := p.cookie.FromRequest(r)
	return s.Email
}

func (p *Panel) handleForgetMachine(w http.ResponseWriter, r *http.Request) {
	_, err := p.clients.Runs.ForgetMachine(r.Context(), connect.NewRequest(&prosav1.ForgetMachineRequest{DeviceId: r.PathValue("id")}))
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	p.settled(w, r, "/agents")
}

// settled answers a form: a script stays on the page and reads it again.
func (p *Panel) settled(w http.ResponseWriter, r *http.Request, to string) {
	if r.Header.Get("HX-Request") != "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// handleNeedsYou is the number beside Agents in the bar.
func (p *Panel) handleNeedsYou(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = fmt.Fprint(w, p.needsYou(r.Context()))
}

func (p *Panel) needsYou(ctx context.Context) int {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	n := 0
	if resp, err := p.clients.Runs.ListRuns(ctx, connect.NewRequest(&prosav1.ListRunsRequest{NeedsYou: true, Limit: 99})); err == nil {
		for _, run := range resp.Msg.Runs {
			if run.Card == "" {
				n++
			}
		}
	}
	if resp, err := p.clients.Boards.ListCards(ctx, connect.NewRequest(&prosav1.ListCardsRequest{NeedsYou: true, Limit: 99})); err == nil {
		n += len(resp.Msg.Cards)
	}
	return n
}

// goOn is where an open session can go on: at the run it belongs to, else as a
// new one.
func (p *Panel) goOn(ctx context.Context, l *i18n.Locale, s *prosav1.Session) (to, label string) {
	if s.GetParentSessionId() != "" {
		return "", ""
	}
	resp, err := p.clients.Runs.ListRuns(ctx, connect.NewRequest(&prosav1.ListRunsRequest{SessionId: s.Id, Limit: 1}))
	if err != nil {
		return "", ""
	}
	if len(resp.Msg.Runs) > 0 {
		return "/agents/runs/" + resp.Msg.Runs[0].Id + "#reply", l.T("Continue // a session")
	}
	if machines, err := p.machines(ctx); err != nil || len(machines) == 0 {
		return "", ""
	}
	return withQuery("/agents", url.Values{"session": {s.Id}}) + "#new", l.T("Continue // a session")
}

// --- one run -----------------------------------------------------------------------

// runPage is a run with its conversation.
type runPage struct {
	CSRF         string
	Run          runLine
	PlaceURL     string
	TurnGroups   []render.TurnGroup
	From         int64
	EarlierURL   string
	Live         template.HTML
	Doing        string
	Say          *runSay
	Changes      []changeView
	Settled      string
	Reply        []option
	NotThere     template.HTML // a freedom that its machine does not allow
	Folder       string
	Model, Limit string
	Effort       string
	Tokens       string
	SessionURL   string
	Terminal     string
	Asked        []askedLine
}

type runSay struct {
	Text string
	Bad  bool
}

type askedLine struct{ When, Full, By, How string }

// FolderShort is the folder and the one it is in.
func (p runPage) FolderShort() string {
	parts := strings.Split(p.Folder, "/")
	if len(parts) <= 3 {
		return p.Folder
	}
	return "…/" + strings.Join(parts[len(parts)-2:], "/")
}

// CanStop reports whether there is something to stop.
func (p runPage) CanStop() bool {
	return p.Run.State == runs.Running || p.Run.State == runs.Waiting || p.Run.State == runs.Queued
}

// CanSettle reports whether the changes wait for a decision that can be made now.
func (p runPage) CanSettle() bool {
	return p.Run.NeedsYou() && p.Run.State != runs.Waiting && !p.Run.Settling()
}

func (p *Panel) handleRun(w http.ResponseWriter, r *http.Request) { p.drawRun(w, r, r.PathValue("id")) }

func (p *Panel) drawRun(w http.ResponseWriter, r *http.Request, id string) {
	from := int64(-1)
	if s := r.URL.Query().Get("from"); s != "" {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && n >= 0 {
			from = n
		}
	}
	page, err := p.loadRun(r, id, from)
	if err != nil {
		if connect.CodeOf(err) != connect.CodeNotFound {
			slog.Warn("run load failed", "id", id, "err", err)
		}
		p.unavailable(w, r, err)
		return
	}
	p.render(w, r, "run", map[string]any{
		"Title": page.Run.Title, "Nav": "agents", "CSRF": page.CSRF, "Page": page,
	})
}

// loadRun reads a run and its turns: the last ones, or those since from for a
// page that is open already.
func (p *Panel) loadRun(r *http.Request, id string, from int64) (runPage, error) {
	ctx, l := r.Context(), langOf(r)
	resp, err := p.clients.Runs.GetRun(ctx, connect.NewRequest(&prosav1.GetRunRequest{Id: id, WithChanges: true, MarkSeen: true}))
	if err != nil {
		return runPage{}, err
	}
	run := resp.Msg.Run
	machines, err := p.machines(ctx)
	if err != nil {
		return runPage{}, err
	}
	page := runPage{
		CSRF: p.csrfFromRequest(r), Run: p.newRunLines(r, machines, []*prosav1.Run{run}).of(run), PlaceURL: placeURL(runPlace(run).Slug),
		Changes: newChangeViews(l, resp.Msg.Changes, !runs.Ended(run.State)), Folder: shortenHomePath(run.Folder), Asked: askedLines(l, resp.Msg.Messages),
	}
	if run.Model != "" {
		page.Model = displayModel(l, run.Model)
	}
	page.Effort = effortName(l, run.Effort)
	if run.LimitUsd > 0 {
		page.Limit = l.USD(run.LimitUsd)
	}
	turns := p.readTurns(r, run, from, &page)
	waits := run.State != runs.Saved && !runs.Ended(run.State)
	page.TurnGroups = append(page.TurnGroups, pendingGroups(resp.Msg.Messages, turns, page.From, waits || page.SessionURL == "")...)
	if waits && run.LiveText != "" {
		page.Live = render.Markdown(run.LiveText)
	}
	page.Doing, page.Say = runNews(l, page.Run, resp.Msg.Messages)
	switch run.Review {
	case runs.ReviewOpen:
		switch {
		case !runs.Ended(run.State):
			page.Settled = l.T("The changes so far. You decide about them when the agent is done.")
		case page.Run.Settling() && page.Run.Away:
			page.Settled = l.T("{activity}. This waits for {machine}, which is away.", "activity", page.Run.Activity, "machine", page.Run.Machine)
		default:
			page.Settled = page.Run.Activity + "."
		}
	case runs.ReviewKept:
		page.Settled = l.T("Kept. These changes are in your project.")
	case runs.ReviewBranched:
		page.Settled = l.T("On the branch {branch}, which waits in your project.", "branch", run.Branch)
	case runs.ReviewDiscarded:
		page.Settled = l.T("Thrown away. Nothing of this is in your project.")
	default:
		if page.Settled = l.T("The agent worked right in the project, so these changes are there."); run.Card != "" {
			page.Settled = ""
		}
	}
	if i := slices.IndexFunc(machines, func(m *prosav1.Machine) bool { return m.DeviceId == run.DeviceId }); i >= 0 && run.State != runs.Saved {
		chosen := run.Freedom
		if chosen == runs.Full {
			chosen = runs.Edit
		}
		where := inProject
		if run.OwnCopy {
			where = inCopy
		}
		m := machines[i]
		page.NotThere = notThere(l, m)
		if board, number, ok := boards.ParseRef(run.Card); ok {
			ref := &prosav1.CardRef{BoardId: board, Number: number}
			if card, err := p.clients.Boards.GetCard(ctx, connect.NewRequest(&prosav1.GetCardRequest{Card: ref})); err == nil {
				allows := card.Msg.Card.Limits.GetFreedom()
				if runs.Within(allows, m.MaxFreedom) {
					page.NotThere = "" // it is the card that allows no more
				}
				m = proto.CloneOf(m) // nobody does more on a card than it allows
				m.MaxFreedom = boards.Least(m.MaxFreedom, allows)
				chosen = boards.Least(chosen, m.MaxFreedom)
			}
		}
		page.Reply = freedoms(l, run.Agent, where, m, chosen)
	}
	return page, nil
}

func (p *Panel) readTurns(r *http.Request, run *prosav1.Run, from int64, page *runPage) []*prosav1.Turn {
	ctx, l := r.Context(), langOf(r)
	page.From = max(from, 0)
	if run.SessionId == "" {
		return nil
	}
	req := &prosav1.GetRequest{Id: run.SessionId, TurnLimit: turnPageSize, TurnTail: true}
	if from >= 0 {
		req = &prosav1.GetRequest{Id: run.SessionId, TurnLimit: liveTurns, TurnOffset: from}
	}
	resp, err := p.clients.Sessions.Get(ctx, connect.NewRequest(req))
	if err != nil {
		if connect.CodeOf(err) != connect.CodeNotFound {
			slog.Warn("run conversation failed", "run", run.Id, "err", err)
		}
		return nil
	}
	sess := resp.Msg.Session
	page.SessionURL = sessionURL(sess.Id)
	if from >= 0 && resp.Msg.TotalTurns > from+int64(len(resp.Msg.Turns)) { // the page would never get to the end
		tail, err := p.clients.Sessions.Get(ctx, connect.NewRequest(&prosav1.GetRequest{Id: run.SessionId, TurnLimit: laterTurns, TurnTail: true}))
		if err != nil {
			slog.Warn("run conversation failed", "run", run.Id, "err", err)
			return nil
		}
		resp, sess, from = tail, tail.Msg.Session, -1
	}
	if from < 0 {
		page.From = max(0, resp.Msg.TotalTurns-int64(len(resp.Msg.Turns)))
	}
	if page.From > 0 {
		page.EarlierURL = page.SessionURL
	}
	turns := buildDisplayTurns(l, resp.Msg.Turns, sess.GetProjectPath())
	if hasAgents(turns) {
		p.linkAgents(turns, turnCut{before: page.From > 0}, p.relativesOf(ctx, sess), l, sessionURL)
	}
	page.TurnGroups = groupTurns(l, turns)
	if sess.GetModel() != "" {
		page.Model = displayModel(l, sess.GetModel())
	}
	if n := tokenUsageFromProto(sess.GetUsage()).TotalTokens; n > 0 {
		page.Tokens = l.Compact(n)
	}
	switch run.Agent {
	case "claude-code":
		page.Terminal = "claude --resume " + sess.Id
	case "codex":
		page.Terminal = "codex resume " + sess.Id
	}
	return resp.Msg.Turns
}

// runNews is what the end of the page says about how the run stands.
func runNews(l *i18n.Locale, run runLine, messages []*prosav1.RunMessage) (doing string, say *runSay) {
	switch run.State {
	case runs.Saved:
		return "", &runSay{Text: l.T("Saved for later. It starts when you say so.")}
	case runs.Queued:
		if run.Away && run.WaitsUntil != nil {
			until := deadline(l, run.WaitsUntil.AsTime())
			if slices.ContainsFunc(messages, func(m *prosav1.RunMessage) bool { return m.OnItsWay }) {
				return "", &runSay{Text: l.T("{machine} went away while this was on its way there, so it may have started. If there is no news until {time}, it ends as cut off.", "machine", run.Machine, "time", until)}
			}
			begun := func(m *prosav1.RunMessage) bool { return m.StartedAt != nil || m.Outcome == runs.Interrupted } // it may have, and then the run does not go to Later
			if run.StartedAt != nil || slices.ContainsFunc(messages, begun) {
				return "", &runSay{Text: l.T("{machine} is away. This is sent when it is back, until {time}.", "machine", run.Machine, "time", until)}
			}
			return "", &runSay{Text: l.T("{machine} is away. This starts when it is back, until {time}. After that it goes to Later.", "machine", run.Machine, "time", until)}
		}
		return l.T("Waiting for its turn on {machine}", "machine", run.Machine), nil
	case runs.Running:
		if run.Away {
			return "", &runSay{Text: l.T("{machine} is away. The agent may still be working there, and this page catches up when it is back.", "machine", run.Machine), Bad: true}
		}
		return firstNonEmpty(run.Activity, l.T("Working // a run")), nil
	case runs.Waiting:
		return "", nil
	}
	if n := len(messages); n > 0 && messages[n-1].Outcome == runs.Stopped && neverSent(messages[n-1:]) && messages[n-1].Error != "" {
		why := problems.or(l, messages[n-1].Error)
		text := why + " " + l.T("Send it again if you still want it.")
		if run.Error != "" && run.Error != why {
			text = run.Error + " " + text
		}
		return "", &runSay{Text: text, Bad: run.State == runs.Failed}
	}
	if run.Error != "" && run.Review != runs.ReviewOpen {
		return "", &runSay{Text: run.Error, Bad: run.State == runs.Failed}
	}
	switch run.State {
	case runs.Failed, runs.Interrupted:
		return "", &runSay{Text: firstNonEmpty(run.Error, l.T("The agent did not get to the end. Reply to go on.")), Bad: run.State == runs.Failed}
	case runs.Stopped:
		return "", &runSay{Text: firstNonEmpty(run.Error, l.T("Stopped. Reply to go on from here."))}
	}
	return "", nil
}

func mayDo(l *i18n.Locale, freedom string) string {
	switch freedom {
	case runs.Edit:
		return l.T("may edit // an agent")
	case runs.Full:
		return l.T("may do anything // an agent")
	}
	return l.T("may look // an agent")
}

func askedLines(l *i18n.Locale, messages []*prosav1.RunMessage) []askedLine {
	out := make([]askedLine, 0, len(messages))
	for _, m := range messages {
		from, end := l.T("from the panel"), ""
		if m.AskedVia == "cli" {
			from = l.T("from the command line")
		}
		if m.AskedVia == "run" {
			from = l.T("an agent, on the card")
		}
		switch {
		case m.Outcome == runs.Done:
			end = l.T("done // what was asked")
		case m.Outcome == runs.Failed:
			end = l.T("failed // what was asked")
		case m.Outcome == runs.Interrupted:
			end = l.T("cut off // what was asked")
		case m.Outcome == runs.Stopped && m.StartedAt == nil:
			end = l.T("not sent // what was asked")
		case m.Outcome == runs.Stopped:
			end = l.T("stopped // what was asked")
		}
		at := m.CreatedAt.AsTime()
		out = append(out, askedLine{When: dayTime(l, at), Full: stampSeconds(l, at), By: m.AskedBy, How: commas(from, mayDo(l, m.Freedom), end, runCost(l, m.CostUsd))})
	}
	return out
}

func (p *Panel) handleRunAction(w http.ResponseWriter, r *http.Request) {
	id, action, by := r.PathValue("id"), r.PathValue("action"), p.whoAsks(r)
	to := "/agents/runs/" + url.PathEscape(id)
	var err error
	switch action {
	case "reply":
		_, err = p.clients.Runs.ReplyToRun(r.Context(), connect.NewRequest(&prosav1.ReplyToRunRequest{
			Id: id, Body: r.PostForm.Get("body"), Freedom: r.PostForm.Get("freedom"), RequestId: r.PostForm.Get("request"), AskedBy: by,
		}))
	case "answer":
		_, err = p.clients.Runs.AnswerRun(r.Context(), connect.NewRequest(&prosav1.AnswerRunRequest{
			Id: id, QuestionId: r.PostForm.Get("question"), Allow: r.PostForm.Get("allow") != "", Always: r.PostForm.Get("allow") == "always",
			Note: r.PostForm.Get("note"), Answers: answersOf(r.PostForm), AskedBy: by,
		}))
	case "start", "stop", "keep", "branch", "discard", "delete":
		_, err = p.clients.Runs.ControlRun(r.Context(), connect.NewRequest(&prosav1.ControlRunRequest{Id: id, Action: action, AskedBy: by}))
		if action == "delete" {
			to = "/agents"
		}
	default:
		p.missing(w, r)
		return
	}
	l := langOf(r)
	said, refused := refusal(err)
	switch {
	case refused && r.Header.Get("HX-Request") != "":
		http.Error(w, refusalIn(l, said), http.StatusConflict)
	case refused:
		t := trouble{Title: l.T("That did not work"), Text: l.T("The server refused this."), Reason: said, URL: to, Action: l.T("Back to the run")}
		if words, ok := knownRefusal(l, said); ok {
			t.Text, t.Reason = words, ""
		}
		p.answer(w, r, http.StatusConflict, t)
	case err != nil:
		slog.Error("run action failed", "id", id, "action", action, "err", err)
		p.unavailable(w, r, err)
	case action == "delete" && r.Header.Get("HX-Request") != "":
		w.Header().Set("HX-Redirect", to)
		w.WriteHeader(http.StatusNoContent)
	default:
		p.settled(w, r, to)
	}
}

// answersOf reads one answer for each question: what was picked, or what was
// written instead.
func answersOf(form url.Values) []string {
	var out []string
	for i := range 20 {
		n := strconv.Itoa(i)
		picked, asked := form["answer-"+n]
		own := strings.TrimSpace(form.Get("other-" + n))
		if _, ok := form["other-"+n]; !asked && !ok {
			break
		}
		if own != "" {
			picked = append(picked, own)
		}
		out = append(out, strings.Join(picked, ", "))
	}
	return out
}
