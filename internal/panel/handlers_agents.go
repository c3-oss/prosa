package panel

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"connectrpc.com/connect"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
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
		l := lines.of(run)
		switch {
		case l.NeedsYou():
			needs = append(needs, l)
		case run.State == runs.Running:
			working = append(working, l)
		case run.State == runs.Queued:
			next = append(next, l)
		case run.State == runs.Saved:
			later = append(later, l)
		default:
			finished = append(finished, l)
		}
	}
	slices.SortStableFunc(next, func(a, b runLine) int { return a.CreatedAt.AsTime().Compare(b.CreatedAt.AsTime()) })
	data := map[string]any{
		"Title": "Agents", "Nav": "agents", "CSRF": p.csrfFromRequest(r), "Headline": agentsHeadline(len(needs), len(working), len(machines)),
		"Needs": needs, "Working": working, "Next": next, "Later": later, "LiveURL": withQuery("/agents", url.Values{}, "all", form.Get("all")),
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
		views = append(views, newMachineView(m))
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

func agentsHeadline(needs, working, machines int) string {
	switch {
	case machines == 0:
		return "Start agents from here"
	case needs == 1:
		return "1 run needs you"
	case needs > 1:
		return fmt.Sprintf("%d runs need you", needs)
	case working == 1:
		return "1 agent is working"
	case working > 1:
		return fmt.Sprintf("%d agents are working", working)
	}
	return "No agent is working"
}

func (p *Panel) machines(ctx context.Context) ([]*prosav1.Machine, error) {
	resp, err := p.clients.Runs.ListMachines(ctx, connect.NewRequest(&prosav1.ListMachinesRequest{}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.Machines, nil
}

// compose fills the form for a new run: ?session= goes on with a session and
// ?again= starts from what another run was asked.
func (p *Panel) compose(r *http.Request, form url.Values, machines []*prosav1.Machine, recent []*prosav1.Run) (*composer, error) {
	var (
		source *runSource
		last   *prosav1.Run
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
	if id := form.Get("session"); id != "" {
		resp, err := p.clients.Sessions.Get(r.Context(), connect.NewRequest(&prosav1.GetRequest{Id: id, TurnLimit: 1}))
		if err != nil {
			return nil, err
		}
		source = newRunSource(resp.Msg.Session)
	}
	return newComposer(form, machines, source, last), nil
}

// againForm asks for what a run was asked first. Full freedom is for one time.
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
	if run.ContextSessionId != "" {
		form.Set("session", run.ContextSessionId)
	}
	for name, value := range map[string]string{
		"project": run.DeviceId + "|" + run.Folder, "agent": run.Agent, "model": run.Model, "effort": run.Effort, "profile": run.Profile,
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
		p.agentsPage(w, r, r.PostForm, inWords(err.Error()))
		return
	}
	resp, err := p.clients.Runs.CreateRun(r.Context(), connect.NewRequest(req))
	if words, ok := runProblem(err); ok {
		p.agentsPage(w, r, r.PostForm, words)
		return
	}
	if err != nil {
		slog.Error("runs.create failed", "err", err)
		p.unavailable(w, r, err)
		return
	}
	to := "/agents/runs/" + resp.Msg.Run.Id
	if req.SaveOnly {
		to = "/agents#later"
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func (p *Panel) whoAsks(r *http.Request) string {
	s, _ := p.cookie.FromRequest(r)
	return s.Email
}

// runProblem is what the server says when a request makes no sense, which is
// for the person who asked and not for the log.
func runProblem(err error) (string, bool) {
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return "", false
	}
	switch ce.Code() {
	case connect.CodeInvalidArgument, connect.CodeFailedPrecondition, connect.CodePermissionDenied, connect.CodeAlreadyExists:
		return inWords(ce.Message()), true
	}
	return "", false
}

func inWords(s string) string {
	s = strings.TrimSpace(s)
	first, size := utf8.DecodeRuneInString(s)
	if size == 0 {
		return "That did not work."
	}
	s = string(unicode.ToUpper(first)) + s[size:]
	if last := s[len(s)-1]; last != '.' && last != '?' && !strings.Contains(s[strings.LastIndexByte(s, '.')+1:], ": prosa ") {
		s += "."
	}
	return s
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
	resp, err := p.clients.Runs.ListRuns(ctx, connect.NewRequest(&prosav1.ListRunsRequest{NeedsYou: true, Limit: 99}))
	if err != nil {
		return 0
	}
	return len(resp.Msg.Runs)
}

// goOn is where an open session can go on: at the run it belongs to, else as a
// new one.
func (p *Panel) goOn(ctx context.Context, s *prosav1.Session) (to, label string) {
	if s.GetParentSessionId() != "" {
		return "", ""
	}
	resp, err := p.clients.Runs.ListRuns(ctx, connect.NewRequest(&prosav1.ListRunsRequest{SessionId: s.Id, Limit: 1}))
	if err != nil {
		return "", ""
	}
	if len(resp.Msg.Runs) > 0 {
		return "/agents/runs/" + resp.Msg.Runs[0].Id + "#reply", "Continue"
	}
	if machines, err := p.machines(ctx); err != nil || len(machines) == 0 {
		return "", ""
	}
	return withQuery("/agents", url.Values{"session": {s.Id}}) + "#new", "Continue"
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
	Folder       string
	Model, Limit string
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
	ctx := r.Context()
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
		Changes: newChangeViews(resp.Msg.Changes, !runs.Ended(run.State)), Folder: shortenHomePath(run.Folder), Asked: askedLines(resp.Msg.Messages),
	}
	if run.Model != "" {
		page.Model = displayModel(run.Model)
	}
	if run.LimitUsd > 0 {
		page.Limit = formatUSD(run.LimitUsd)
	}
	turns := p.readTurns(ctx, run, from, &page)
	waits := run.State != runs.Saved && !runs.Ended(run.State)
	page.TurnGroups = append(page.TurnGroups, pendingGroups(resp.Msg.Messages, turns, page.From, waits || page.SessionURL == "")...)
	if waits && run.LiveText != "" {
		page.Live = render.Markdown(run.LiveText)
	}
	page.Doing, page.Say = runNews(page.Run, resp.Msg.Messages)
	switch run.Review {
	case runs.ReviewOpen:
		switch {
		case !runs.Ended(run.State):
			page.Settled = "The changes so far. You decide about them when the agent is done."
		case page.Run.Settling() && page.Run.Away:
			page.Settled = page.Run.Activity + ". This waits for " + page.Run.Machine + ", which is away."
		default:
			page.Settled = page.Run.Activity + "."
		}
	case runs.ReviewKept:
		page.Settled = "Kept. These changes are in your project."
	case runs.ReviewBranched:
		page.Settled = "On the branch " + run.Branch + ", which waits in your project."
	case runs.ReviewDiscarded:
		page.Settled = "Thrown away. Nothing of this is in your project."
	default:
		page.Settled = "The agent worked right in the project, so these changes are there."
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
		page.Reply = freedoms(run.Agent, where, machines[i], chosen)
	}
	return page, nil
}

func (p *Panel) readTurns(ctx context.Context, run *prosav1.Run, from int64, page *runPage) []*prosav1.Turn {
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
	turns := buildDisplayTurns(resp.Msg.Turns, sess.GetProjectPath())
	if hasAgents(turns) {
		p.linkAgents(turns, turnCut{before: page.From > 0}, p.relativesOf(ctx, sess), sessionURL)
	}
	page.TurnGroups = groupTurns(turns)
	if sess.GetModel() != "" {
		page.Model = displayModel(sess.GetModel())
	}
	if n := tokenUsageFromProto(sess.GetUsage()).TotalTokens; n > 0 {
		page.Tokens = formatTokensCompact(n)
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
func runNews(run runLine, messages []*prosav1.RunMessage) (doing string, say *runSay) {
	switch run.State {
	case runs.Saved:
		return "", &runSay{Text: "Saved for later. It starts when you say so."}
	case runs.Queued:
		switch {
		case run.Away && len(messages) > 1:
			return "", &runSay{Text: fmt.Sprintf("%s is away. This is sent when it is back, until %s.", run.Machine, startsUntil(messages))}
		case run.Away && len(messages) > 0:
			return "", &runSay{Text: fmt.Sprintf("%s is away. This starts when it is back, until %s. After that it goes to Later.", run.Machine, startsUntil(messages))}
		}
		return "Waiting for its turn on " + run.Machine, nil
	case runs.Running:
		if run.Away {
			return "", &runSay{Text: run.Machine + " is away. The agent may still be working there, and this page catches up when it is back.", Bad: true}
		}
		return firstNonEmpty(run.Activity, "Working"), nil
	case runs.Waiting:
		return "", nil
	}
	if n := len(messages); n > 0 && neverSent(messages[n-1:]) && messages[n-1].Error != "" {
		text := messages[n-1].Error + " Send it again if you still want it."
		if run.Error != "" && run.Error != messages[n-1].Error {
			text = run.Error + " " + text
		}
		return "", &runSay{Text: text, Bad: run.State == runs.Failed}
	}
	if run.Error != "" && run.Review != runs.ReviewOpen {
		return "", &runSay{Text: run.Error, Bad: run.State == runs.Failed}
	}
	switch run.State {
	case runs.Failed, runs.Interrupted:
		return "", &runSay{Text: firstNonEmpty(run.Error, "The agent did not get to the end. Reply to go on."), Bad: run.State == runs.Failed}
	case runs.Stopped:
		return "", &runSay{Text: firstNonEmpty(run.Error, "Stopped. Reply to go on from here.")}
	}
	return "", nil
}

func askedLines(messages []*prosav1.RunMessage) []askedLine {
	out := make([]askedLine, 0, len(messages))
	for _, m := range messages {
		from := "from the panel"
		if m.AskedVia == "cli" {
			from = "from the command line"
		}
		how := []string{from, "may " + strings.ToLower(freedomName(m.Freedom))}
		switch m.Outcome {
		case "":
		case runs.Interrupted:
			how = append(how, "cut off")
		case runs.Stopped:
			if m.StartedAt == nil {
				how = append(how, "not sent")
				break
			}
			how = append(how, m.Outcome)
		default:
			how = append(how, m.Outcome)
		}
		if c := runCost(m.CostUsd); c != "" {
			how = append(how, c)
		}
		at := m.CreatedAt.AsTime()
		out = append(out, askedLine{When: dayTime(at), Full: stampSeconds(at), By: m.AskedBy, How: strings.Join(how, ", ")})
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
	words, known := runProblem(err)
	switch {
	case known && r.Header.Get("HX-Request") != "":
		http.Error(w, words, http.StatusConflict)
	case known:
		p.answer(w, r, http.StatusConflict, trouble{Title: "That did not work", Text: words, URL: to, Action: "Back to the run"})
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
