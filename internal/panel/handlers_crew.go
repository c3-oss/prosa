package panel

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"path"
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
	get("/agents/crew", p.handleCrew)
	get("/agents/crew/new", p.handleNewAgent)
	get("/agents/crew/how", p.handleCrewHow)
	get("/agents/crew/{id}", p.handleAgent)
	post("/agents/crew/new", p.handleSaveAgent)
	post("/agents/crew/{id}", p.handleSaveAgent)
	post("/agents/crew/{id}/remove", p.handleRemoveAgent)

	get("/agents/skills", p.handleSkills)
	get("/agents/skills/new", p.handleNewSkill)
	get("/agents/skills/{name}", p.handleSkill)
	post("/agents/skills/new", p.handleWriteSkill)
	post("/agents/skills/{name}", p.handleWriteSkill)
	post("/agents/skills/{name}/back", p.handleSkillBack)
	post("/agents/skills/{name}/remove", p.handleRemoveSkill)
	for _, path := range []string{"/agents/skills/new/files", "/agents/skills/{name}/files"} {
		p.mux.HandleFunc("POST "+path, p.requireSession(p.withFiles(p.csrfProtected(p.handleBringSkill))))
	}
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

// draw renders a page below Agents. problem marks the answer as refused.
func (p *Panel) drawCrew(w http.ResponseWriter, r *http.Request, view, tab, title string, refused bool, more map[string]any) {
	data := map[string]any{"Title": title, "Headline": title, "Nav": "agents", "CSRF": p.csrfFromRequest(r), "Tabs": agentsTabs(langOf(r), tab)}
	for k, v := range more {
		data[k] = v
	}
	if refused {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnprocessableEntity)
	}
	p.render(w, r, view, data)
}

// --- agents ------------------------------------------------------------------------

func (p *Panel) handleCrew(w http.ResponseWriter, r *http.Request) {
	l := langOf(r)
	crew, err := p.crew(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	lines := make([]crewLine, 0, len(crew))
	for _, a := range crew {
		lines = append(lines, newCrewLine(l, a))
	}
	p.drawCrew(w, r, "crew", "crew", l.T("Your agents"), false, map[string]any{"Crew": lines, "Starters": starterViews(l)})
}

func (p *Panel) handleNewAgent(w http.ResponseWriter, r *http.Request) {
	l, q := langOf(r), r.URL.Query()
	crew, err := p.crew(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	a := &prosav1.Agent{Face: freeFace(crew)}
	if from := q.Get("from"); from != "" {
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
		a = resp.Msg.Agent
		a.Id, a.Version, a.Name = "", 0, freeName(a.Name, crew)
	}
	p.agentPage(w, r, a, nil, agentPageMore{drawnFor: a.RunsOn, crew: crew, plain: q.Get("from") == "" && q.Get("copy") == ""})
}

// agentPageMore is what a form says beyond the agent in it.
type agentPageMore struct {
	drawnFor string // what the choices in the form were made for
	problem  string
	theirs   *theirs
	crew     []*prosav1.Agent
	plain    bool // nothing is filled in, so other ways to begin are offered
}

// agentPage draws the form with a in it. all are its versions, for one that is
// there already.
func (p *Panel) agentPage(w http.ResponseWriter, r *http.Request, a *prosav1.Agent, all []*prosav1.Agent, more agentPageMore) {
	l := langOf(r)
	machines, err := p.machines(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	skills, err := p.skills(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return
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
	f := newAgentForm(l, a, newCrewHow(l, machines, a, more.drawnFor), skills)
	f.Error, f.Theirs = more.problem, more.theirs
	title, data := l.T("New agent"), map[string]any{"Form": f}
	if len(all) > 0 {
		now := all[0]
		title, f.Next = now.Name, now.Version+1
		f.Versions = versionLines(l, all, a.Version)
		f.Used = workWords(l, now)
		if now.Working > 0 {
			f.WorkNote = l.N(now.Working, "At work on {n} card|At work on {n} cards")
		}
		if a.Version != now.Version && more.problem == "" && more.theirs == nil {
			for i := range f.Versions {
				if f.Versions[i].Shown {
					f.Shown = &f.Versions[i]
				}
			}
		}
		// Saving an earlier version puts it back on top of the newest.
		f.Agent = proto.CloneOf(a)
		f.Version, f.Removed = now.Version, now.Removed
		if r.URL.Query().Get("saved") == strconv.Itoa(int(now.Version)) && f.Shown == nil {
			data["Done"] = l.T("Saved. This is version {n} now.", "n", now.Version)
		}
	} else if more.plain {
		data["Starters"] = starterViews(l)
	}
	p.drawCrew(w, r, "crew", "crew", title, more.problem != "" || more.theirs != nil, data)
}

func (p *Panel) handleAgent(w http.ResponseWriter, r *http.Request) {
	version := int64(0)
	if s := r.URL.Query().Get("version"); s != "" {
		var err error
		if version, err = strconv.ParseInt(s, 10, 32); err != nil || version < 1 {
			p.missing(w, r)
			return
		}
	}
	resp, err := p.clients.Agents.GetAgent(r.Context(), connect.NewRequest(&prosav1.GetAgentRequest{Id: r.PathValue("id"), Version: int32(version)}))
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	a := resp.Msg.Agent
	p.agentPage(w, r, a, resp.Msg.Versions, agentPageMore{drawnFor: a.RunsOn})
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

func (p *Panel) handleSaveAgent(w http.ResponseWriter, r *http.Request) {
	l, a := langOf(r), agentOf(r.PostForm)
	more := agentPageMore{drawnFor: r.PostForm.Get("drawn_for")}
	var all []*prosav1.Agent
	if a.Id = r.PathValue("id"); a.Id != "" {
		resp, err := p.clients.Agents.GetAgent(r.Context(), connect.NewRequest(&prosav1.GetAgentRequest{Id: a.Id}))
		if err != nil {
			p.unavailable(w, r, err)
			return
		}
		all = resp.Msg.Versions
	}
	// Without scripts, or with a quick finger, the choices are still for another one.
	if more.drawnFor != a.RunsOn {
		more.problem = l.T("The settings changed with what you chose. Look at them, then save again.")
		p.agentPage(w, r, a, all, more)
		return
	}
	if len(all) > 0 && !all[0].Removed && a.Version == all[0].Version && len(changedParts(l, all[0], a)) == 0 {
		http.Redirect(w, r, crewURL(a.Id), http.StatusSeeOther)
		return
	}
	typed := proto.CloneOf(a)
	resp, err := p.clients.Agents.SaveAgent(r.Context(), connect.NewRequest(&prosav1.SaveAgentRequest{Agent: a, AskedBy: p.whoAsks(r)}))
	switch said, refused := refusal(err); {
	case connect.CodeOf(err) == connect.CodeAborted && err != nil && len(all) > 0:
		now := all[0]
		// It may have been saved between the two questions to the server.
		if again, err := p.clients.Agents.GetAgent(r.Context(), connect.NewRequest(&prosav1.GetAgentRequest{Id: a.Id})); err == nil {
			all = again.Msg.Versions
			now = all[0]
		}
		changed := ""
		if i := slices.IndexFunc(all, func(v *prosav1.Agent) bool { return v.Version == typed.Version }); i >= 0 {
			changed = l.List(changedParts(l, all[i], now))
		}
		more.theirs = newTheirs(l, now.Version, now.MadeBy, now.MadeVia, changed, now.Prompt)
		p.agentPage(w, r, typed, all, more)
	case connect.CodeOf(err) == connect.CodeNotFound && err != nil:
		typed.Id, typed.Version = "", 0
		more.problem = l.T("This agent was removed in the meantime. Saving makes a new one with what you wrote.")
		p.agentPage(w, r, typed, nil, more)
	case refused:
		more.problem = refusalIn(l, said)
		p.agentPage(w, r, typed, all, more)
	case err != nil:
		slog.Error("agents.save failed", "err", err)
		p.unavailable(w, r, err)
	case len(all) == 0:
		http.Redirect(w, r, "/agents/crew", http.StatusSeeOther)
	default:
		http.Redirect(w, r, crewURL(a.Id)+"?saved="+strconv.Itoa(int(resp.Msg.Agent.Version)), http.StatusSeeOther)
	}
}

func (p *Panel) handleRemoveAgent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, err := p.clients.Agents.RemoveAgent(r.Context(), connect.NewRequest(&prosav1.RemoveAgentRequest{Id: id}))
	p.wentAway(w, r, err, "/agents/crew", crewURL(id))
}

// wentAway answers after something was removed, or says why it was not.
func (p *Panel) wentAway(w http.ResponseWriter, r *http.Request, err error, list, back string) {
	l := langOf(r)
	said, refused := refusal(err)
	switch script := r.Header.Get("HX-Request") != ""; {
	case refused && script:
		http.Error(w, refusalIn(l, said), http.StatusConflict)
	case refused:
		p.answer(w, r, http.StatusConflict, trouble{Title: l.T("That did not work"), Text: refusalIn(l, said), URL: back, Action: l.T("Back")})
	case err != nil:
		p.unavailable(w, r, err)
	case script:
		w.Header().Set("HX-Redirect", list)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Redirect(w, r, list, http.StatusSeeOther)
	}
}

// --- skills ------------------------------------------------------------------------

func (p *Panel) handleSkills(w http.ResponseWriter, r *http.Request) {
	l := langOf(r)
	list, err := p.skills(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	crew, err := p.crew(r.Context())
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	lines := make([]skillLine, 0, len(list))
	for _, s := range list {
		lines = append(lines, skillLine{Skill: s, URL: skillURL(s.Name), SizeText: l.Size(s.Size), Users: skillUsers(s.Agents, crew)})
	}
	p.drawCrew(w, r, "skills", "skills", l.T("Skills"), false, map[string]any{"Skills": lines})
}

func (p *Panel) handleNewSkill(w http.ResponseWriter, r *http.Request) {
	p.newSkillPage(w, r, &skillForm{})
}

func (p *Panel) newSkillPage(w http.ResponseWriter, r *http.Request, f *skillForm) {
	p.drawCrew(w, r, "skills", "skills", langOf(r).T("New skill"), f.Error != "" || f.BringError != "", map[string]any{"Form": f})
}

func (p *Panel) skill(ctx context.Context, name string, version int32) (*prosav1.Skill, error) {
	resp, err := p.clients.Agents.GetSkill(ctx, connect.NewRequest(&prosav1.GetSkillRequest{Name: name, Version: version}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.Skill, nil
}

func (p *Panel) handleSkill(w http.ResponseWriter, r *http.Request) {
	version := int64(0)
	if s := r.URL.Query().Get("version"); s != "" {
		var err error
		if version, err = strconv.ParseInt(s, 10, 32); err != nil || version < 1 {
			p.missing(w, r)
			return
		}
	}
	p.skillPage(w, r, strings.ToLower(r.PathValue("name")), int32(version), nil)
}

// skillPage draws a skill, now or as it was. change puts what somebody typed
// over it.
func (p *Panel) skillPage(w http.ResponseWriter, r *http.Request, name string, version int32, change func(now *prosav1.Skill, f *skillForm)) {
	l, ctx := langOf(r), r.Context()
	now, err := p.skill(ctx, name, 0)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	shown := now
	if version > 0 && version != now.Version {
		if shown, err = p.skill(ctx, name, version); err != nil {
			p.unavailable(w, r, err)
			return
		}
	}
	list, err := p.skills(ctx)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	crew, err := p.crew(ctx)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	f := newSkillForm(l, now, shown, crew)
	f.Removed = !slices.ContainsFunc(list, func(s *prosav1.Skill) bool { return s.Name == name })
	if change != nil {
		change(now, f)
	}
	data := map[string]any{"Form": f}
	if r.URL.Query().Get("saved") == strconv.Itoa(int(now.Version)) && !f.Old {
		data["Done"] = l.T("Saved. This is version {n} now.", "n", now.Version)
	}
	p.drawCrew(w, r, "skills", "skills", name, f.Error != "" || f.BringError != "" || f.Theirs != nil, data)
}

func newSkillForm(l *i18n.Locale, now, shown *prosav1.Skill, crew []*prosav1.Agent) *skillForm {
	at := shown.CreatedAt.AsTime()
	f := &skillForm{
		Name: now.Name, About: shown.Description, Body: skillBody(shown.Files), URL: skillURL(now.Name), Version: shown.Version, Newest: now.Version,
		Scripts: shown.Scripts, Old: shown.Version != now.Version, Files: skillFileViews(l, shown.Files), Users: skillUsers(now.Agents, crew), UserNames: l.List(now.Agents),
		SizeText: l.Size(shown.Size), Command: "prosa runner skills allow " + now.Name,
		Saved: versionLine{N: shown.Version, When: relativeTime(l, at), WhenFull: stampSeconds(l, at), By: personName(shown.MadeBy), Via: viaWords(l, shown.MadeVia)},
	}
	for n := now.Version; n > max(0, now.Version-12); n-- {
		v := versionLine{N: n, URL: f.URL, Now: n == now.Version, Shown: n == shown.Version}
		if !v.Now {
			v.URL += "?version=" + strconv.Itoa(int(n))
		}
		f.Versions = append(f.Versions, v)
	}
	return f
}

// saveSkill sends the files of a skill. version is the one that they change.
func (p *Panel) saveSkill(r *http.Request, files []*prosav1.SkillFile, version int32) (*prosav1.Skill, error) {
	resp, err := p.clients.Agents.SaveSkill(r.Context(), connect.NewRequest(&prosav1.SaveSkillRequest{Files: files, Version: version, AskedBy: p.whoAsks(r)}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.Skill, nil
}

func savedSkillURL(s *prosav1.Skill, before int32) string {
	if s.Version <= before { // the same content again
		return skillURL(s.Name)
	}
	return skillURL(s.Name) + "?saved=" + strconv.Itoa(int(s.Version))
}

func (p *Panel) handleWriteSkill(w http.ResponseWriter, r *http.Request) {
	l, form := langOf(r), r.PostForm
	about, body := form.Get("about"), strings.ReplaceAll(form.Get("body"), "\r\n", "\n")
	name := strings.ToLower(r.PathValue("name"))
	if name == "" {
		name = strings.TrimSpace(form.Get("name"))
		if !boards.ValidSkillName(name) {
			name = boards.Slug(name, 64)
		}
		s, err := p.saveSkill(r, []*prosav1.SkillFile{boards.WriteSkill(name, about, body)}, 0)
		if said, refused := refusal(err); refused {
			p.newSkillPage(w, r, &skillForm{Name: form.Get("name"), About: about, Body: body, Error: refusalIn(l, said)})
			return
		}
		if err != nil {
			p.unavailable(w, r, err)
			return
		}
		http.Redirect(w, r, savedSkillURL(s, 0), http.StatusSeeOther)
		return
	}
	version, _ := strconv.ParseInt(form.Get("version"), 10, 32)
	old, err := p.skill(r.Context(), name, int32(version))
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	s, err := p.saveSkill(r, rewriteSkill(old, about, body), int32(version))
	if said, refused := refusal(err); refused {
		p.skillPage(w, r, name, 0, func(now *prosav1.Skill, f *skillForm) {
			f.About, f.Body = about, body
			if connect.CodeOf(err) == connect.CodeAborted {
				f.Theirs = newTheirs(l, now.Version, now.MadeBy, now.MadeVia, "", skillBody(now.Files))
				return
			}
			f.Error = refusalIn(l, said)
		})
		return
	}
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	http.Redirect(w, r, savedSkillURL(s, int32(version)), http.StatusSeeOther)
}

// handleSkillBack saves an earlier version once more.
func (p *Panel) handleSkillBack(w http.ResponseWriter, r *http.Request) {
	l, name := langOf(r), strings.ToLower(r.PathValue("name"))
	old, _ := strconv.ParseInt(r.PostForm.Get("old"), 10, 32)
	version, _ := strconv.ParseInt(r.PostForm.Get("version"), 10, 32)
	was, err := p.skill(r.Context(), name, int32(old))
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	s, err := p.saveSkill(r, was.Files, int32(version))
	if said, refused := refusal(err); refused {
		p.answer(w, r, http.StatusConflict, trouble{Title: l.T("That did not work"), Text: refusalIn(l, said), URL: skillURL(name), Action: l.T("Back")})
		return
	}
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	http.Redirect(w, r, savedSkillURL(s, int32(version)), http.StatusSeeOther)
}

func (p *Panel) handleRemoveSkill(w http.ResponseWriter, r *http.Request) {
	name := strings.ToLower(r.PathValue("name"))
	_, err := p.clients.Agents.RemoveSkill(r.Context(), connect.NewRequest(&prosav1.RemoveSkillRequest{Name: name}))
	p.wentAway(w, r, err, "/agents/skills", skillURL(name))
}

// --- a skill from a folder ------------------------------------------------------------

// mostUpload has room for a skill that is a little too large, so that the
// answer can say so.
const mostUpload = 4 << 20

// withFiles reads a form with files, and no more than a skill needs. It comes
// before csrfProtected, which would read all of it to find the token.
func (p *Panel) withFiles(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, mostUpload)
		err := r.ParseMultipartForm(mostUpload)
		if r.MultipartForm != nil {
			defer func() { _ = r.MultipartForm.RemoveAll() }()
		}
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) || errors.Is(err, multipart.ErrMessageTooLarge) {
			l := langOf(r)
			words := l.T("This is more than a skill can hold. It has up to 60 files and 1 MB in all.")
			if r.Header.Get("HX-Request") != "" {
				http.Error(w, words, http.StatusConflict)
				return
			}
			p.answer(w, r, http.StatusRequestEntityTooLarge, trouble{Title: l.T("That did not work"), Text: words, URL: "/agents/skills", Action: l.T("Back")})
			return
		}
		next(w, r)
	}
}

func (p *Panel) handleBringSkill(w http.ResponseWriter, r *http.Request) {
	l, name := langOf(r), strings.ToLower(r.PathValue("name"))
	version, _ := strconv.ParseInt(r.FormValue("version"), 10, 32)
	refuse := func(words string) {
		switch {
		case r.Header.Get("HX-Request") != "":
			http.Error(w, words, http.StatusConflict)
		case name == "":
			p.newSkillPage(w, r, &skillForm{BringError: words})
		default:
			p.skillPage(w, r, name, 0, func(_ *prosav1.Skill, f *skillForm) { f.BringError = words })
		}
	}
	files, words, err := broughtFiles(l, r)
	if err != nil {
		slog.Warn("skill upload failed", "err", err)
		words = l.T("The files did not arrive whole. Try again.")
	}
	if words != "" {
		refuse(words)
		return
	}
	brought, err := boards.CheckSkill(files)
	if err != nil {
		refuse(refusalIn(l, inWords(err.Error())))
		return
	}
	// A version only means something together with the name of its skill.
	if name != "" && brought.Name != name {
		refuse(l.T("This folder has the skill {other}, and here you change {name}. Bring it as a new skill instead.", "other", brought.Name, "name", name))
		return
	}
	s, err := p.saveSkill(r, files, int32(version))
	if said, refused := refusal(err); refused {
		refuse(refusalIn(l, said))
		return
	}
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	to := savedSkillURL(s, int32(version))
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", to)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// broughtFiles are the files of a form, with their paths below the folder that
// has the SKILL.md. words say what is wrong with the choice.
func broughtFiles(l *i18n.Locale, r *http.Request) (files []*prosav1.SkillFile, words string, err error) {
	if r.MultipartForm == nil || len(r.MultipartForm.File["files"]) == 0 {
		return nil, l.T("Choose a folder first."), nil
	}
	sent := r.MultipartForm.File["files"]
	paths, root, found := make([]string, len(sent)), "", 0
	for i, one := range sent {
		paths[i] = sentPath(one)
		if len(sent) == 1 && strings.EqualFold(path.Ext(paths[i]), ".md") {
			paths[i] = boards.SkillFile // one file alone is the skill
		}
		if path.Base(paths[i]) != boards.SkillFile {
			continue
		}
		switch dir := path.Dir(paths[i]); {
		case found == 0 || depth(dir) < depth(root):
			root, found = dir, 1
		case depth(dir) == depth(root) && dir != root:
			found++
		}
	}
	if found > 1 {
		return nil, l.T("There are several skills in this folder. Bring one at a time."), nil
	}
	for i, one := range sent {
		at := paths[i]
		if found > 0 && root != "." {
			var below bool
			if at, below = strings.CutPrefix(at, root+"/"); !below {
				continue
			}
		}
		// What a system or an editor hides in a folder is not part of the skill.
		if slices.ContainsFunc(strings.Split(at, "/"), func(part string) bool { return strings.HasPrefix(part, ".") && part != ".." }) {
			continue
		}
		body, err := one.Open()
		if err != nil {
			return nil, "", err
		}
		content, err := io.ReadAll(body)
		_ = body.Close()
		if err != nil {
			return nil, "", err
		}
		// A browser does not say what can run, but a script does.
		files = append(files, &prosav1.SkillFile{Path: at, Content: content, Executable: strings.HasPrefix(string(content), "#!")})
	}
	return files, "", nil
}

func depth(dir string) int {
	if dir == "." {
		return 0
	}
	return strings.Count(dir, "/") + 1
}

// sentPath is the name of a file with its folders, which FileHeader.Filename
// leaves out.
func sentPath(f *multipart.FileHeader) string {
	_, params, err := mime.ParseMediaType(f.Header.Get("Content-Disposition"))
	if name := params["filename"]; err == nil && name != "" {
		return name
	}
	return f.Filename
}
