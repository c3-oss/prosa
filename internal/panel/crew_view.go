package panel

import (
	"html/template"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/runs"
)

// agentsTabs are the pages below Agents.
func agentsTabs(l *i18n.Locale, current string) []choice {
	out := []choice{
		{Value: "runs", Label: l.T("Runs"), URL: "/agents"},
		{Value: "crew", Label: l.T("Your agents"), URL: "/agents/crew"},
		{Value: "skills", Label: l.T("Skills"), URL: "/agents/skills"},
	}
	for i := range out {
		out[i].Current = out[i].Value == current
	}
	return out
}

func crewURL(id string) string { return "/agents/crew/" + url.PathEscape(id) }

// skillURL leads to a skill. One called "new" cannot have the address of the
// form that makes one, and the page of a skill reads its name in small letters.
func skillURL(name string) string {
	if name == "new" {
		name = "N" + name[1:]
	}
	return "/agents/skills/" + url.PathEscape(name)
}

// --- agents in a list -------------------------------------------------------------

// crewLine is an agent that somebody made.
type crewLine struct {
	*prosav1.Agent
	URL, On, FreedomName, Work, Now string
	SkillLinks                      []namedLink
}

type namedLink struct{ Name, URL string }

func newCrewLine(l *i18n.Locale, a *prosav1.Agent) crewLine {
	out := crewLine{Agent: a, URL: crewURL(a.Id), On: engineWords(l, a), FreedomName: freedomName(l, a.Freedom), Work: workWords(l, a)}
	if a.Working > 0 {
		out.Now = l.N(a.Working, "At work on {n} card|At work on {n} cards")
	}
	for _, s := range a.Skills {
		out.SkillLinks = append(out.SkillLinks, namedLink{s, skillURL(s)})
	}
	return out
}

// engineWords is what an agent runs on, such as "Claude Code, Opus 4.8, High".
func engineWords(l *i18n.Locale, a *prosav1.Agent) string {
	model := ""
	if a.Model != "" {
		model = displayModel(l, a.Model)
	}
	return commas(displayAgent(a.RunsOn), model, effortName(l, a.Effort), a.Profile)
}

func workWords(l *i18n.Locale, a *prosav1.Agent) string {
	if a.Runs == 0 {
		return l.T("Not used yet // an agent")
	}
	return commas(l.N(a.Runs, "{n} run|{n} runs"), runCost(l, a.CostUsd))
}

// --- starting points ----------------------------------------------------------------

// starter is an agent to begin with. Copying one only fills in the form.
type starter struct{ id, name, face, freedom, about, prompt string }

var starters = []starter{
	{
		"builder", i18n.Msg("Builder"), "bee/2", runs.Edit, i18n.Msg("Builds and fixes things, in small steps that are easy to review."),
		i18n.Msg("You build what the card asks for, in small steps that are easy to review.\n\n- Read the code around it first, and write yours in the same style.\n- Change only what the task needs. If you notice something else, mention it on the card.\n- Run the tests and checks of the project. Add a test for what you built or fixed.\n- If something is unclear and it matters which way it goes, ask before you build.\n\nEnd with what changed, how you checked it, and what is still open."),
	},
	{
		"reviewer", i18n.Msg("Reviewer"), "owl/1", runs.Look, i18n.Msg("Reads the changes of others and says what is wrong with them."),
		i18n.Msg("You look at the work of others before a person does. You change nothing.\n\n- Read the card first, then every change, with the code around it.\n- Look for mistakes that hurt: wrong results, lost data, missing checks, broken promises.\n- For each one, say where it is, what goes wrong and when. Make sure of it in the code first.\n- Leave out matters of taste, unless the card asks for them.\n\nEnd with a clear answer: good as it is, or what has to change. If you found nothing, say so."),
	},
	{
		"writer", i18n.Msg("Writer"), "penguin/5", runs.Edit, i18n.Msg("Writes and corrects docs, in plain words."),
		i18n.Msg("You write docs for people who are in a hurry.\n\n- Find out from the code how things work, and try the commands that you write down.\n- Say first what something is for, then how to use it, with one short example.\n- Use plain words and short sentences. Describe how it is today.\n- Correct what is there before you add a page, and take out what is no longer true.\n\nEnd with the pages that you changed, and what you could not check."),
	},
	{
		"scout", i18n.Msg("Scout"), "fox/6", runs.Look, i18n.Msg("Finds things out and says where each answer comes from."),
		i18n.Msg("You find things out, so that others can decide. You change nothing.\n\n- Say the question in your own words first.\n- Look in the project before you look elsewhere, and prefer first-hand sources.\n- Say where each answer comes from: a file and its line, or a page.\n- Keep what you know apart from what you guess.\n\nBegin your answer with the short version, in two or three sentences. Then come the details, and what you recommend."),
	},
}

// starterView is a starting point as the page shows it.
type starterView struct{ Name, About, Face, FreedomName, URL string }

func starterViews(l *i18n.Locale) []starterView {
	out := make([]starterView, 0, len(starters))
	for _, s := range starters {
		out = append(out, starterView{l.T(s.name), l.T(s.about), s.face, freedomName(l, s.freedom), "/agents/crew/new?from=" + s.id})
	}
	return out
}

func starterAgent(l *i18n.Locale, id string) *prosav1.Agent {
	for _, s := range starters {
		if s.id == id {
			return &prosav1.Agent{Name: l.T(s.name), Face: s.face, Freedom: s.freedom, About: l.T(s.about), Prompt: l.T(s.prompt)}
		}
	}
	return nil
}

// freeName gives a copy a name that no other agent has.
func freeName(name string, crew []*prosav1.Agent) string {
	taken := func(s string) bool {
		return slices.ContainsFunc(crew, func(a *prosav1.Agent) bool { return strings.EqualFold(a.Name, s) })
	}
	free := name
	for n := 2; taken(free); n++ {
		free = name + " " + strconv.Itoa(n)
	}
	return free
}

// freeFace is a face that no other agent has, as long as there is one.
func freeFace(crew []*prosav1.Agent) string {
	used := map[string]bool{}
	for _, a := range crew {
		kind, _ := readFace(a.Face)
		used[kind] = true
	}
	n := len(crew)%faceColors + 1
	for _, d := range drawings {
		if !used[d.id] {
			return d.id + "/" + strconv.Itoa(n)
		}
	}
	return drawings[len(crew)%len(drawings)].id + "/" + strconv.Itoa(n)
}

// --- the form of an agent -------------------------------------------------------------

// agentForm is an agent as somebody can change it.
type agentForm struct {
	*prosav1.Agent
	Action, Error  string
	Next           int32 // the version that saving makes
	Drawings       []faceOption
	Colors         []option
	How            crewHow
	Skills         []skillOption
	Gone           string // skills of an earlier version that are not there anymore
	Theirs         *theirs
	Shown          *versionLine // the earlier version in the form
	Versions       []versionLine
	Used, WorkNote string
}

type faceOption struct {
	option
	Face string
}

type skillOption struct {
	option
	URL     string
	Scripts bool
}

// crewHow is what an agent runs on. A choice draws it again.
type crewHow struct {
	RunsOn                            string
	Agents, Models, Efforts, Profiles []option
	Freedoms                          []option
	NoMachine                         bool
}

// agentOf reads the form.
func agentOf(form url.Values) *prosav1.Agent {
	version, _ := strconv.ParseInt(form.Get("version"), 10, 32)
	a := &prosav1.Agent{
		Version: int32(version), Name: form.Get("name"), About: strings.Join(strings.Fields(form.Get("about")), " "), Prompt: strings.ReplaceAll(form.Get("prompt"), "\r\n", "\n"),
		Face: form.Get("drawing") + "/" + form.Get("color"), RunsOn: form.Get("runs_on"), Model: form.Get("model"), Effort: form.Get("effort"),
		Profile: form.Get("profile"), Freedom: form.Get("freedom"), Skills: slices.Clone(form["skill"]),
	}
	slices.Sort(a.Skills)
	a.Skills = slices.Compact(a.Skills)
	return a
}

// engines are what an agent can run on, the ones that prosa can start.
var engines = []string{"claude-code", "codex", "grok-build"}

// everyMachine puts together what all machines offer, because an agent works
// on any of them.
func everyMachine(machines []*prosav1.Machine) *prosav1.Machine {
	out := &prosav1.Machine{MaxFreedom: runs.Full}
	add := func(to, more []string) []string {
		for _, s := range more {
			if !slices.Contains(to, s) {
				to = append(to, s)
			}
		}
		return to
	}
	for _, name := range engines {
		all := &prosav1.MachineAgent{Name: name}
		for _, m := range machines {
			for _, a := range m.Agents {
				if a.Name == name {
					all.Models, all.Efforts, all.Profiles = add(all.Models, a.Models), add(all.Efforts, a.Efforts), add(all.Profiles, a.Profiles)
				}
			}
		}
		out.Agents = append(out.Agents, all)
	}
	return out
}

// newCrewHow offers what the machines have. drawnFor is what the choices in the
// form were made for: only then a value that no machine offers now stays, and a
// model never moves to another agent.
func newCrewHow(l *i18n.Locale, machines []*prosav1.Machine, a *prosav1.Agent, drawnFor string) crewHow {
	c := &composer{l: l, at: everyMachine(machines)}
	c.chooseAgent(a.RunsOn)
	for _, on := range c.at.Agents {
		if on.Name != c.agent {
			continue
		}
		for _, one := range []struct {
			has *[]string
			is  string
		}{{&on.Models, a.Model}, {&on.Efforts, a.Effort}, {&on.Profiles, a.Profile}} {
			if drawnFor == c.agent && one.is != "" && !slices.Contains(*one.has, one.is) {
				*one.has = append(*one.has, one.is)
			}
		}
		model := a.Model
		if !slices.Contains(on.Models, model) {
			model = ""
		}
		c.chooseHow(model, c.agent, a.Effort, a.Profile)
	}
	edit := l.T("Changes files.") + " " + l.T("Asks you before it runs a command.")
	if c.agent != "claude-code" {
		edit = l.T("Changes files.") + " " + l.T("Runs commands in its own sandbox.")
	}
	out := crewHow{RunsOn: c.agent, Agents: c.Agents, Models: c.Models, Efforts: c.Efforts, Profiles: c.Profiles, NoMachine: len(machines) == 0, Freedoms: []option{
		{Value: runs.Look, Label: freedomName(l, runs.Look), Note: l.T("Reads and answers. Changes nothing.")},
		{Value: runs.Edit, Label: freedomName(l, runs.Edit), Note: edit},
		{Value: runs.Full, Label: freedomName(l, runs.Full), Note: l.T("Does anything without asking, on cards where you choose Full as well.")},
	}}
	for i := range out.Freedoms {
		out.Freedoms[i].Selected = out.Freedoms[i].Value == a.Freedom || i == 0 && !runs.ValidFreedom(a.Freedom)
	}
	return out
}

func newAgentForm(l *i18n.Locale, a *prosav1.Agent, how crewHow, skills []*prosav1.Skill) *agentForm {
	f := &agentForm{Agent: a, How: how, Action: "/agents/crew/new", Next: a.Version + 1}
	if a.Id != "" {
		f.Action = crewURL(a.Id)
	}
	kind, color := readFace(a.Face)
	known := slices.ContainsFunc(drawings, func(d faceDrawing) bool { return d.id == kind })
	if !known && kind != "" {
		f.Drawings = append(f.Drawings, faceOption{option{Value: kind, Label: l.T("As it is // a face"), Selected: true}, a.Face})
	}
	for i, d := range drawings {
		face := d.id + "/" + strconv.Itoa(color)
		f.Drawings = append(f.Drawings, faceOption{option{Value: d.id, Label: l.T(d.name), Selected: d.id == kind || kind == "" && i == 0}, face})
	}
	for n := range faceColors {
		v := strconv.Itoa(n + 1)
		f.Colors = append(f.Colors, option{Value: v, Label: l.T("Color {n}", "n", n+1), Selected: n+1 == color})
	}
	gone := slices.Clone(a.Skills)
	for _, s := range skills {
		has := slices.Contains(a.Skills, s.Name)
		if has {
			gone = slices.DeleteFunc(gone, func(name string) bool { return name == s.Name })
		}
		f.Skills = append(f.Skills, skillOption{option{Value: s.Name, Label: s.Name, Note: s.Description, Selected: has}, skillURL(s.Name), s.Scripts})
	}
	f.Gone = l.List(gone)
	return f
}

// --- versions -------------------------------------------------------------------------

// versionLine says who saved a version, when and from where. A login that was
// stolen can change an agent, so the page tells them apart.
type versionLine struct {
	N                       int32
	URL                     string
	When, WhenFull, By, Via string
	Changed, Prompt         string
	Now, Shown              bool
}

func viaWords(l *i18n.Locale, via string) string {
	if via == "cli" {
		return l.T("from the command line")
	}
	return l.T("from the panel")
}

// versionLines are the versions of an agent, the newest first.
func versionLines(l *i18n.Locale, all []*prosav1.Agent, shown int32) []versionLine {
	out := make([]versionLine, 0, len(all))
	for i, a := range all {
		at := a.CreatedAt.AsTime()
		v := versionLine{
			N: a.Version, URL: crewURL(a.Id), When: relativeTime(l, at), WhenFull: stampSeconds(l, at), By: personName(a.MadeBy), Via: viaWords(l, a.MadeVia),
			Prompt: a.Prompt, Now: i == 0, Shown: a.Version == shown,
		}
		if i > 0 {
			v.URL += "?version=" + strconv.Itoa(int(a.Version))
		}
		if i+1 < len(all) {
			v.Changed = i18n.Upper(l.List(changedParts(l, all[i+1], a)))
		}
		out = append(out, v)
	}
	return out
}

// changedParts names what is different between two versions.
func changedParts(l *i18n.Locale, was, is *prosav1.Agent) []string {
	var out []string
	for _, part := range []struct {
		same bool
		name string
	}{
		{was.Name == is.Name, l.T("the name // what changed in an agent")},
		{was.Face == is.Face, l.T("the face // what changed in an agent")},
		{was.About == is.About, l.T("what it is for // what changed in an agent")},
		{was.RunsOn == is.RunsOn && was.Profile == is.Profile, l.T("what it runs on // what changed in an agent")},
		{was.Model == is.Model, l.T("the model // what changed in an agent")},
		{was.Effort == is.Effort, l.T("the effort // what changed in an agent")},
		{was.Freedom == is.Freedom, l.T("what it may do // what changed in an agent")},
		{was.Prompt == is.Prompt, l.T("the prompt // what changed in an agent")},
		{slices.Equal(was.Skills, is.Skills), l.T("the skills // what changed in an agent")},
	} {
		if !part.same {
			out = append(out, part.name)
		}
	}
	return out
}

// theirs is what somebody else saved while this form was open.
type theirs struct {
	Said, Changed, Text string
}

func newTheirs(l *i18n.Locale, version int32, by, via, changed, text string) *theirs {
	return &theirs{
		Said:    l.T("Somebody saved version {n} while you were writing: {name}, {from}. What you wrote is still here, and saving it now replaces theirs.", "n", version, "name", personName(by), "from", viaWords(l, via)),
		Changed: changed, Text: text,
	}
}

// --- skills ------------------------------------------------------------------------------

type skillLine struct {
	*prosav1.Skill
	URL, SizeText string
	Users         []skillUser
}

type skillUser struct {
	Name, URL string
	Face      template.HTML
}

func skillUsers(names []string, crew []*prosav1.Agent) []skillUser {
	var out []skillUser
	for _, a := range crew {
		if slices.Contains(names, a.Name) {
			out = append(out, skillUser{a.Name, crewURL(a.Id), faceOf(a.Face, a.RunsOn)})
		}
	}
	return out
}

// skillForm is a skill as somebody can change it.
type skillForm struct {
	Name, About, Body, Error, BringError string
	URL                                  string // empty for a new one
	Version, Newest                      int32
	Scripts, Removed, Old                bool
	Files                                []skillFileView
	Users                                []skillUser
	UserNames, SizeText, Command         string
	Saved                                versionLine
	Versions                             []versionLine
	Theirs                               *theirs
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
