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

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/i18n"
)

func (p *Panel) skillRoutes() {
	get := func(path string, h http.HandlerFunc) { p.mux.HandleFunc("GET "+path, p.requireSession(h)) }
	post := func(path string, h http.HandlerFunc) {
		p.mux.HandleFunc("POST "+path, p.requireSession(p.csrfProtected(h)))
	}
	get("/agents/skills", p.handleSkills)
	get("/agents/skills/{name}", p.handleSkill)
	get("/agents/skills/{name}/edit", p.handleSkillForm(false))
	get("/agents/skills/{name}/files", p.handleSkillForm(true))
	post("/agents/skills/{name}/edit", p.handleWriteSkill)
	post("/agents/skills/{name}/back", p.handleSkillBack)
	post("/agents/skills/{name}/remove", p.handleRemoveSkill)
	get("/agents/skills/new", p.handleSkillForm(false))
	get("/agents/skills/new/files", p.handleSkillForm(true))
	post("/agents/skills/new", p.handleWriteSkill)
	for _, path := range []string{"/agents/skills/new/files", "/agents/skills/{name}/files"} {
		p.mux.HandleFunc("POST "+path, p.requireSession(p.withFiles(p.csrfProtected(p.handleBringSkill))))
	}
}

func (p *Panel) handleSkills(w http.ResponseWriter, r *http.Request) {
	l, csrf := langOf(r), p.csrfFromRequest(r)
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
		lines = append(lines, newSkillLine(l, csrf, s, crew))
	}
	p.drawCrew(w, r, "skills", "skills", l.T("Skills"), false, map[string]any{"Skills": lines, "Blank": blank{
		Title: l.T("No skills yet"), Text: l.T("A skill has the instructions for one kind of task, such as writing release notes. An agent reads it when it needs it."),
		Action: l.T("New skill"), URL: "/agents/skills/new",
	}})
}

func (p *Panel) skill(ctx context.Context, name string, version int32) (*prosav1.Skill, error) {
	resp, err := p.clients.Agents.GetSkill(ctx, connect.NewRequest(&prosav1.GetSkillRequest{Name: name, Version: version}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.Skill, nil
}

// handleSkill draws a skill, now or as it was.
func (p *Panel) handleSkill(w http.ResponseWriter, r *http.Request) {
	l, ctx, name, version := langOf(r), r.Context(), strings.ToLower(r.PathValue("name")), int64(0)
	if s := r.URL.Query().Get("version"); s != "" {
		var err error
		if version, err = strconv.ParseInt(s, 10, 32); err != nil || version < 1 {
			p.missing(w, r)
			return
		}
	}
	now, err := p.skill(ctx, name, 0)
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	shown := now
	if version > 0 && int32(version) != now.Version {
		if shown, err = p.skill(ctx, name, int32(version)); err != nil {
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
	page := newSkillPage(l, p.csrfFromRequest(r), now, shown, crew)
	page.Removed = !slices.ContainsFunc(list, func(s *prosav1.Skill) bool { return s.Name == name })
	p.drawCrew(w, r, "skill", "skills", name, false, map[string]any{"Page": page})
}

// handleSkillForm is where a skill is written, or brought as a folder.
func (p *Panel) handleSkillForm(bring bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p.skillFormPage(w, r, strings.ToLower(r.PathValue("name")), func(_ *prosav1.Skill, f *skillForm) { f.Bring = bring })
	}
}

// skillFormPage draws the form of a skill, or of a new one without a name. change puts
// in what somebody typed.
func (p *Panel) skillFormPage(w http.ResponseWriter, r *http.Request, name string, change func(now *prosav1.Skill, f *skillForm)) {
	l := langOf(r)
	var now *prosav1.Skill
	if name != "" {
		var err error
		if now, err = p.skill(r.Context(), name, 0); err != nil {
			p.unavailable(w, r, err)
			return
		}
	}
	f, title := newSkillForm(l, p.csrfFromRequest(r), now), l.T("New skill")
	if now != nil {
		title = now.Name
	}
	change(now, f)
	p.drawCrew(w, r, "skill_form", "skills", title, f.Refused.Text != "" || f.Theirs != nil, map[string]any{"Form": f, "Ways": []choice{
		{Label: l.T("Write it // a skill"), URL: "/agents/skills/new", Current: !f.Bring}, {Label: l.T("Bring a folder // of a skill"), URL: "/agents/skills/new/files", Current: f.Bring},
	}})
}

// saveSkill sends the files of a skill. version is the one that they change.
func (p *Panel) saveSkill(r *http.Request, files []*prosav1.SkillFile, version int32) (*prosav1.Skill, error) {
	resp, err := p.clients.Agents.SaveSkill(r.Context(), connect.NewRequest(&prosav1.SaveSkillRequest{Files: files, Version: version, AskedBy: p.whoAsks(r)}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.Skill, nil
}

// handleWriteSkill saves a skill that was written in a form, a new one or a changed one.
func (p *Panel) handleWriteSkill(w http.ResponseWriter, r *http.Request) {
	l, form := langOf(r), r.PostForm
	about, body := form.Get("about"), strings.ReplaceAll(form.Get("body"), "\r\n", "\n")
	name, version := strings.ToLower(r.PathValue("name")), formVersion(r)
	var files []*prosav1.SkillFile
	if name == "" {
		id := strings.TrimSpace(form.Get("name"))
		if !boards.ValidSkillName(id) {
			id = boards.Slug(id, 64)
		}
		files = []*prosav1.SkillFile{boards.WriteSkill(id, about, body)}
	} else {
		old, err := p.skill(r.Context(), name, version)
		if err != nil {
			p.unavailable(w, r, err)
			return
		}
		files = rewriteSkill(old, about, body)
	}
	s, err := p.saveSkill(r, files, version)
	if words, refused := whyNot(l, err); refused {
		p.skillFormPage(w, r, name, func(now *prosav1.Skill, f *skillForm) {
			f.About.Value, f.Body.Value = about, body
			if now == nil {
				f.Name.Value, f.Refused.Text = form.Get("name"), words
				return
			}
			if connect.CodeOf(err) == connect.CodeAborted {
				f.Theirs = newTheirs(l, now.Version, now.MadeBy, now.MadeVia, "", skillBody(now.Files))
				return
			}
			f.Refused.Text = words
		})
		return
	}
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	http.Redirect(w, r, skillURL(s.Name), http.StatusSeeOther)
}

// handleSkillBack saves an earlier version once more.
func (p *Panel) handleSkillBack(w http.ResponseWriter, r *http.Request) {
	l, name := langOf(r), strings.ToLower(r.PathValue("name"))
	old, _ := strconv.ParseInt(r.PostForm.Get("old"), 10, 32)
	was, err := p.skill(r.Context(), name, int32(old))
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	s, err := p.saveSkill(r, was.Files, formVersion(r))
	if said, refused := refusal(err); refused {
		p.answer(w, r, http.StatusConflict, trouble{Title: l.T("That did not work"), Text: refusalIn(l, said), URL: skillURL(name), Action: l.T("Back")})
		return
	}
	if err != nil {
		p.unavailable(w, r, err)
		return
	}
	http.Redirect(w, r, skillURL(s.Name), http.StatusSeeOther)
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
		default:
			p.skillFormPage(w, r, name, func(_ *prosav1.Skill, f *skillForm) { f.Bring, f.Refused.Text = true, words })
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
	to := skillURL(s.Name)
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
