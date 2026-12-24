package panel

import (
	"cmp"
	"html/template"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/runs"
)

func agentURL(id string) string { return "/agents/" + url.PathEscape(id) }

// skillURL leads to a skill. One called "new" cannot have the address of the
// form that makes one, and the page of a skill reads its name in small letters.
func skillURL(name string) string {
	if name == "new" {
		name = "N" + name[1:]
	}
	return "/agents/skills/" + url.PathEscape(name)
}

// engineWords is what an agent runs on, such as "Claude Code, Opus 4.8, High".
func engineWords(l *i18n.Locale, a *prosav1.Agent) string {
	model := ""
	if a.Model != "" {
		model = displayModel(l, a.Model)
	}
	return commas(displayAgent(a.RunsOn), model, effortName(l, a.Effort), a.Profile)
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
type starterView struct {
	Name, About, URL string
	Face             template.HTML // none for an empty form
	Current          bool
}

// starterViews are the starting points, and an empty form as the last. The words
// above are whole sentences, which a line in a list does without.
func starterViews(l *i18n.Locale, current string) []starterView {
	out := make([]starterView, 0, len(starters)+1)
	for _, s := range starters {
		out = append(out, starterView{Name: l.T(s.name), About: strings.TrimSuffix(l.T(s.about), "."), Face: faceOf(s.face, ""), URL: "/agents/new?from=" + s.id, Current: s.id == current})
	}
	return append(out, starterView{Name: l.T("From scratch // a new agent"), About: l.T("An empty page"), URL: "/agents/new", Current: current == ""})
}

func starterAgent(l *i18n.Locale, id string) *prosav1.Agent {
	for _, s := range starters {
		if s.id == id {
			return &prosav1.Agent{Name: l.T(s.name), Face: s.face, Freedom: s.freedom, About: strings.TrimSuffix(l.T(s.about), "."), Prompt: l.T(s.prompt)}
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
	URL, Back, CSRF, RequestID string
	Name, About                formField
	Looks                      template.HTML
	Drawings                   []faceOption
	Colors                     []option
	How                        crewHow
	Skills                     []option
	Sum                        []string // what it runs on, its access and its skills, in a few words
	Refused                    trouble
	Theirs                     *theirs
}

type faceOption struct {
	option
	Face template.HTML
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
		{Value: runs.Full, Label: freedomName(l, runs.Full), Note: l.T("Does anything without asking, on cards that have full access too.")},
	}}
	for i := range out.Freedoms {
		out.Freedoms[i].Selected = out.Freedoms[i].Value == a.Freedom || i == 0 && !runs.ValidFreedom(a.Freedom)
	}
	return out
}

func newAgentForm(l *i18n.Locale, a *prosav1.Agent, how crewHow, skills []*prosav1.Skill) *agentForm {
	f := &agentForm{
		Agent: a, How: how, URL: "/agents/new", Back: "/agents", Looks: faceOf(a.Face, how.RunsOn),
		Name:  formField{Name: "name", Label: l.T("Name"), Value: a.Name, Attrs: `maxlength="40"`},
		About: formField{Name: "about", Label: l.T("Role // of an agent"), Value: a.About, Optional: true, Placeholder: l.T("Reviews changes"), Attrs: `maxlength="200"`},
	}
	if a.Id != "" {
		f.URL, f.Back = agentURL(a.Id)+"/settings", agentURL(a.Id)
	}
	kind, color := readFace(a.Face)
	known := slices.ContainsFunc(drawings, func(d faceDrawing) bool { return d.id == kind })
	if !known && kind != "" {
		f.Drawings = append(f.Drawings, faceOption{option{Value: kind, Label: l.T("As it is // a face"), Selected: true}, faceOf(a.Face, "")})
	}
	for i, d := range drawings {
		face := d.id + "/" + strconv.Itoa(color)
		f.Drawings = append(f.Drawings, faceOption{option{Value: d.id, Label: l.T(d.name), Selected: d.id == kind || kind == "" && i == 0}, faceOf(face, "")})
	}
	for n := range faceColors {
		v := strconv.Itoa(n + 1)
		f.Colors = append(f.Colors, option{Value: v, Label: l.T("Color {n}", "n", n+1), Selected: n+1 == color})
	}
	for _, s := range skills {
		f.Skills = append(f.Skills, option{Value: s.Name, Label: s.Name, Note: s.Description, Selected: slices.Contains(a.Skills, s.Name)})
	}
	f.Sum = []string{engineWords(l, &prosav1.Agent{RunsOn: how.RunsOn, Model: a.Model, Effort: a.Effort, Profile: a.Profile}), freedomName(l, a.Freedom)}
	if len(a.Skills) > 0 {
		f.Sum = append(f.Sum, l.N(len(a.Skills), "Skill: {names}|Skills: {names}", "names", strings.Join(a.Skills, ", ")))
	}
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
			N: a.Version, URL: agentURL(a.Id), When: relativeTime(l, at), WhenFull: stampSeconds(l, at), By: personName(a.MadeBy), Via: viaWords(l, a.MadeVia),
			Prompt: a.Prompt, Now: i == 0, Shown: a.Version == shown,
		}
		if i > 0 {
			v.URL += "/instructions?version=" + strconv.Itoa(int(a.Version))
		} else {
			v.URL += "/instructions"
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
		{was.About == is.About, l.T("the role // what changed in an agent")},
		{was.RunsOn == is.RunsOn && was.Profile == is.Profile, l.T("what it runs on // what changed in an agent")},
		{was.Model == is.Model, l.T("the model // what changed in an agent")},
		{was.Effort == is.Effort, l.T("the effort // what changed in an agent")},
		{was.Freedom == is.Freedom, l.T("the access // what changed in an agent")},
		{was.Prompt == is.Prompt, l.T("the instructions // what changed in an agent")},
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

// --- what an agent does ------------------------------------------------------------------

// agentWork is what an agent has on the boards.
type agentWork struct {
	Now    []workLine // what waits for the person first, then what it does
	Next   []workLine // assigned, and not started
	Lately []workLine // the newest first
}

type workLine struct {
	Title, URL, Board, Land string
	Word                    string // "Asks you", "Working for 4 min"
	Go                      string // what the person does about it
	On, Busy, Bad           bool
	When, WhenFull          string

	at time.Time
}

// agentWorks sorts the cards of all boards by the agents on them.
func agentWorks(l *i18n.Locale, cards []*prosav1.Card) map[string]*agentWork {
	out := map[string]*agentWork{}
	for _, c := range cards {
		for _, a := range c.Agents {
			w := out[a.AgentId]
			if w == nil {
				w = &agentWork{}
				out[a.AgentId] = w
			}
			line := workLine{Title: c.Title, URL: cardURL(c.BoardId, c.Number), Board: c.BoardName}
			if a.Since != nil {
				line.at = a.Since.AsTime()
				line.When, line.WhenFull = relativeTime(l, line.at), stampSeconds(l, line.at)
			}
			now := true
			switch waits := c.WaitsAgent == a.Name; {
			case a.State == runs.Waiting:
				line.On, line.Word = true, l.T("Asks you // an agent")
				if a.Question.GetKind() == runs.Permission {
					line.Word = l.T("Asks for permission // an agent")
				}
			case waits && c.WaitsFor == boards.WaitsStuck:
				line.On, line.Word = true, l.T("Needs help // an agent")
			case waits && c.WaitsFor == boards.WaitsLimit:
				line.On, line.Word = true, l.T("At its limit // an agent on a card")
			case waits && c.WaitsFor == boards.WaitsFailed:
				line.Bad, line.Word = true, l.T("Failed // a run")
			case c.WaitsFor == boards.WaitsChanges && a.State == runs.Done:
				line.On, line.Word = true, l.T("To review // the changes of a run")
			case a.State == runs.Running:
				line.Busy, line.Word = true, l.T("Working for {time} // an agent", "time", l.Length(max(nowFn().Sub(line.at), time.Minute)))
			case a.State == runs.Queued:
				line.Busy, line.Word = true, l.T("Starts in a moment")
			default:
				now = false
			}
			switch {
			case now:
				if !line.Busy {
					line.Go, _ = cardGo(l, c)
				}
				w.Now = append(w.Now, line)
			case a.RunId == "":
				if c.Column != boards.Done {
					w.Next = append(w.Next, line)
				}
			default:
				if line.Bad = a.State == runs.Failed || a.State == runs.Interrupted; line.Bad {
					line.Word = l.T("Failed // a run")
				}
				w.Lately = append(w.Lately, line)
			}
		}
	}
	for _, w := range out {
		slices.SortStableFunc(w.Now, func(a, b workLine) int { return cmp.Or(cmp.Compare(a.rank(), b.rank()), a.at.Compare(b.at)) })
		slices.SortStableFunc(w.Lately, func(a, b workLine) int { return b.at.Compare(a.at) })
	}
	return out
}

func (w workLine) rank() int {
	if w.On || w.Bad {
		return 0
	}
	return 1
}

// crewLine is an agent in the list.
type crewLine struct {
	*prosav1.Agent
	Row    thing
	Now    workLine
	More   string // "and 1 more"
	On     template.HTML
	Model  string
	Skills []namedLink
	Rest   int
	Menu   rowMenu
	rank   int
}

type namedLink struct{ Name, URL string }

func newCrewLine(l *i18n.Locale, csrf string, a *prosav1.Agent, w *agentWork) crewLine {
	out := crewLine{
		Agent: a, Row: thing{Face: faceOf(a.Face, ""), Name: a.Name, URL: agentURL(a.Id), Note: a.About}, On: agentMark(a.RunsOn), Menu: agentMenu(l, csrf, a), rank: 2,
	}
	if out.Model = displayAgent(a.RunsOn); a.Model != "" {
		out.Model = commas(out.Model, displayModel(l, a.Model))
	}
	if w == nil {
		w = &agentWork{}
	}
	switch {
	case len(w.Now) > 0:
		out.Now, out.rank = w.Now[0], w.Now[0].rank()
		if n := len(w.Now) - 1; n > 0 {
			out.More = l.T("and {n} more // cards", "n", n)
		}
	case len(w.Lately) > 0:
		out.Now = workLine{Word: l.T("Free // an agent"), Title: l.T("Last worked {ago}", "ago", w.Lately[0].When)}
	default:
		out.Now = workLine{Word: l.T("Free // an agent")}
	}
	const most = 2
	for _, s := range a.Skills[:min(most, len(a.Skills))] {
		out.Skills = append(out.Skills, namedLink{s, skillURL(s)})
	}
	out.Rest = len(a.Skills) - len(out.Skills)
	return out
}

func agentMenu(l *i18n.Locale, csrf string, a *prosav1.Agent) rowMenu {
	return rowMenu{Name: a.Name, CSRF: csrf, Items: []menuItem{
		{Label: l.T("Assign a card"), URL: agentURL(a.Id) + "/assign", Dialog: true},
		{Label: l.T("Make a copy"), URL: "/agents/new?copy=" + url.QueryEscape(a.Id)},
		{Label: l.T("Delete agent"), Post: agentURL(a.Id) + "/remove", Danger: true, Stay: true, Confirm: l.T("Delete {name}? Cards where it worked keep what it did.", "name", a.Name)},
	}}
}
