package panel

import (
	"html/template"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/panel/render"
)

// skillLine is a skill in the list.
type skillLine struct {
	*prosav1.Skill
	Row            thing
	Users          faces
	When, WhenFull string
	Menu           rowMenu
}

func newSkillLine(l *i18n.Locale, csrf string, s *prosav1.Skill, crew []*prosav1.Agent) skillLine {
	at := s.CreatedAt.AsTime()
	out := skillLine{
		Skill: s, Row: thing{Name: s.Name, URL: skillURL(s.Name), Note: s.Description}, Menu: skillMenu(l, csrf, s),
		Users: newFaces(l.T("Used by // a skill"), usersOf(s, crew), 4), When: relativeTime(l, at), WhenFull: stampSeconds(l, at),
	}
	if s.Scripts {
		out.Row.Tag = l.T("Has a script // a skill")
	}
	return out
}

func usersOf(s *prosav1.Skill, crew []*prosav1.Agent) []face {
	var out []face
	for _, a := range crew {
		if slices.Contains(s.Agents, a.Name) {
			out = append(out, face{Name: a.Name, Drawn: faceOf(a.Face, a.RunsOn)})
		}
	}
	return out
}

func skillMenu(l *i18n.Locale, csrf string, s *prosav1.Skill) rowMenu {
	at := skillURL(s.Name)
	return rowMenu{Name: s.Name, CSRF: csrf, Items: []menuItem{
		{Label: l.T("Edit // a skill"), URL: at + "/edit", Dialog: true},
		{Label: l.T("Replace with a folder // a skill"), URL: at + "/files"},
		{Label: l.T("Delete skill"), Post: at + "/remove", Danger: true, Stay: true, Confirm: l.T("Delete the skill {name}?", "name", s.Name)},
	}}
}

// skillPage is one skill to read.
type skillPage struct {
	Name, About, URL, CSRF string
	Text                   template.HTML
	Version, Newest        int32
	Scripts, Removed, Old  bool
	Command                string
	Files                  []skillFileView // without its SKILL.md
	SizeText               string
	Users                  []namedFace
	Saved                  versionLine
	Versions               []versionLine
	Menu                   rowMenu
}

type namedFace struct {
	Name, URL string
	Face      template.HTML
}

func newSkillPage(l *i18n.Locale, csrf string, now, shown *prosav1.Skill, crew []*prosav1.Agent) *skillPage {
	at := shown.CreatedAt.AsTime()
	f := &skillPage{
		Name: now.Name, About: shown.Description, Text: render.Markdown(skillBody(shown.Files)), URL: skillURL(now.Name), CSRF: csrf, Version: shown.Version, Newest: now.Version,
		Scripts: shown.Scripts, Old: shown.Version != now.Version, SizeText: l.Size(shown.Size), Command: "prosa runner skills allow " + now.Name, Menu: skillMenu(l, csrf, now),
		Saved: versionLine{N: shown.Version, When: relativeTime(l, at), WhenFull: stampSeconds(l, at), By: personName(shown.MadeBy), Via: viaWords(l, shown.MadeVia)},
	}
	f.Menu.Items = f.Menu.Items[1:] // the page has a button for the first
	for _, one := range skillFileViews(l, shown.Files) {
		if one.Path != boards.SkillFile {
			f.Files = append(f.Files, one)
		}
	}
	for _, a := range crew {
		if slices.Contains(now.Agents, a.Name) {
			f.Users = append(f.Users, namedFace{a.Name, agentURL(a.Id), faceOf(a.Face, a.RunsOn)})
		}
	}
	for n := now.Version; n > max(0, now.Version-12); n-- {
		v := versionLine{N: n, URL: f.URL, Now: n == now.Version, Shown: n == shown.Version}
		if !v.Now {
			v.URL += "?version=" + strconv.Itoa(int(n))
		}
		if v.Shown {
			v.When, v.WhenFull = f.Saved.When, f.Saved.WhenFull
		}
		f.Versions = append(f.Versions, v)
	}
	return f
}

// skillForm is a skill as somebody can write it, or bring it.
type skillForm struct {
	URL, Back, CSRF string
	Is              string // the name of the one that it changes
	Version         int32
	Name            formField
	About, Body     formField
	Bring           bool // a folder, instead of writing it here
	Refused         trouble
	Theirs          *theirs
}

func newSkillForm(l *i18n.Locale, csrf string, s *prosav1.Skill) *skillForm {
	f := &skillForm{
		URL: "/agents/skills/new", Back: "/agents/skills", CSRF: csrf,
		Name: formField{
			Name: "name", Label: l.T("Name"), First: true, Hint: l.T("Small letters, digits and hyphens."), Placeholder: l.T("release-notes // an example of the name of a skill"),
			Attrs: `maxlength="64" autocapitalize="off" spellcheck="false"`,
		},
		About: formField{
			Name: "about", Label: l.T("What it is for, and when to use it"), Kind: "long", Hint: l.T("An agent reads only this at first, and decides by it."), Attrs: `maxlength="1024"`,
			Placeholder: l.T("Writes release notes from the commits since the last tag. Use it when somebody asks for a release."),
		},
		Body: formField{Name: "body", Label: l.T("Instructions // of a skill or an agent"), Kind: "long"},
	}
	if s != nil {
		f.Is, f.Version, f.Back, f.About.Value, f.Body.Value = s.Name, s.Version, skillURL(s.Name), s.Description, skillBody(s.Files)
		f.URL = f.Back + "/edit"
	}
	return f
}

type skillFileView struct {
	Path, SizeText, Text string
	IsText, Long, Runs   bool
}

// mostShown is how much of a file a page shows.
const mostShown = 200 << 10

func skillFileViews(l *i18n.Locale, files []*prosav1.SkillFile) []skillFileView {
	out := make([]skillFileView, 0, len(files))
	for _, f := range files {
		v := skillFileView{Path: f.Path, SizeText: l.Size(int64(len(f.Content))), Runs: canRun(f)}
		v.IsText = utf8.Valid(f.Content) && !strings.ContainsRune(string(f.Content), 0)
		if v.Long = len(f.Content) > mostShown; v.IsText && !v.Long {
			v.Text = string(f.Content)
		}
		if f.Path == boards.SkillFile {
			out = append([]skillFileView{v}, out...)
			continue
		}
		out = append(out, v)
	}
	return out
}

// canRun asks the rule of the server about one file.
func canRun(f *prosav1.SkillFile) bool {
	if f.Path == boards.SkillFile {
		return f.Executable
	}
	s, err := boards.CheckSkill([]*prosav1.SkillFile{boards.WriteSkill("one", "one", "one"), f})
	return err == nil && s.Scripts
}

func mainFile(files []*prosav1.SkillFile) *prosav1.SkillFile {
	for _, f := range files {
		if f.Path == boards.SkillFile {
			return f
		}
	}
	return nil
}

func skillBody(files []*prosav1.SkillFile) string {
	f := mainFile(files)
	if f == nil {
		return ""
	}
	return boards.SkillBody(strings.TrimPrefix(string(f.Content), "\ufeff"))
}

// rewriteSkill puts a new description and text into a skill. Its other files
// stay, and so does everything else in the head of its SKILL.md.
func rewriteSkill(s *prosav1.Skill, about, body string) []*prosav1.SkillFile {
	about, body = strings.Join(strings.Fields(about), " "), strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))
	old := mainFile(s.Files)
	if old == nil {
		return append(slices.Clone(s.Files), boards.WriteSkill(s.Name, about, body))
	}
	if about == s.Description && body == skillBody(s.Files) {
		return s.Files
	}
	fresh := boards.WriteSkill(s.Name, about, body)
	text := strings.TrimPrefix(strings.ReplaceAll(string(old.Content), "\r\n", "\n"), "\ufeff")
	if rest, ok := strings.CutPrefix(text, "---\n"); ok {
		head, _, _ := strings.Cut(rest, "\n---")
		described := strings.SplitN(string(fresh.Content), "\n", 4)[2]
		var kept []string
		dropping := false
		for line := range strings.SplitSeq(head, "\n") {
			more := line == "" || line[0] == ' ' || line[0] == '\t'
			if !more {
				key, _, _ := strings.Cut(line, ":")
				if dropping = strings.TrimSpace(key) == "description"; dropping {
					kept = append(kept, described)
				}
			}
			if !dropping {
				kept = append(kept, line)
			}
		}
		fresh.Content = []byte("---\n" + strings.Join(kept, "\n") + "\n---\n\n" + body + "\n")
	}
	fresh.Executable = old.Executable
	out := slices.Clone(s.Files)
	out[slices.Index(out, old)] = fresh
	return out
}
