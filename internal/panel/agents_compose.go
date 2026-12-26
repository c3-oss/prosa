package panel

import (
	"cmp"
	"crypto/rand"
	"errors"
	"html/template"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/runs"
)

// composer is the form that starts a run. It is drawn from what the machines
// offer, and again each time a choice changes what else can be chosen.
type composer struct {
	Prompt, RequestID, Error string
	Source                   *runSource

	Machine  string
	Away     bool
	Projects []optionGroup
	Agents   []option
	Problem  string // why the chosen agent cannot run
	Models   []option
	Efforts  []option
	Profiles []option
	Freedoms []option
	Limit    string
	MostRun  string
	Git      bool // the project can be copied
	Perhaps  bool // only the machine knows whether it can
	InPlace  bool
	Gone     string       // the project that was chosen, which is not open anymore
	Change   string       // the saved run that this form changes
	Seen     string       // when that run changed last, as this form knows it
	Behind   []behindLine // the replies that wait behind what this form changes
	Terms    string       // where the agent changes files and how it runs commands, as the notes of Freedoms say

	l       *i18n.Locale
	at      *prosav1.Machine
	folder  string
	agent   string
	freedom string
}

// behindLine is a reply that goes to the agent later, as it was written.
type behindLine struct{ Text, May string }

type optionGroup struct {
	Label   string
	Options []option
}

type option struct {
	Value, Label, Note string
	Selected, Disabled bool
	More               template.HTML // how to allow this one and those after it
}

// runSource is the session that a run goes on with.
type runSource struct {
	ID, Title, URL, Agent string
	Same                  bool // the same agent goes on in the same session
	Lost                  string
	Place                 string
	Elsewhere             bool   // its project is not on the chosen machine
	RunURL                string // the run that it belongs to already
	fits                  bool   // what is chosen is what the session has
	device, agent, folder string
	model, repo           string
}

func newRunSource(l *i18n.Locale, s *prosav1.Session) *runSource {
	title, _ := promptTitle(l, s.GetFirstPrompt())
	repo := ""
	if at := placeOf(s.ProjectRemote); at.Repo {
		repo = at.Slug
	}
	return &runSource{
		ID: s.Id, Title: title, URL: sessionURL(s.Id), Agent: displayAgent(s.Agent),
		Place:  placeOf(firstNonEmpty(s.ProjectRemote, s.ProjectPath)).label(l),
		device: s.DeviceId, agent: s.Agent, folder: s.ProjectPath, model: s.GetModel(), repo: repo,
	}
}

// How a form says that it goes on, so that sending it does that or nothing.
const (
	goesSame = "same" // in the same session
	goesNew  = "new"  // in a new one that knows it
)

func (s *runSource) Goes() string {
	if s.Same {
		return goesSame
	}
	return goesNew
}

func sessionURL(id string) string { return withQuery("/sessions", url.Values{"session": {id}}) }

// newComposer fills the form from what was chosen, else from the session to
// go on with, else from the last run. The freedom is never carried over.
func newComposer(l *i18n.Locale, form url.Values, machines []*prosav1.Machine, source *runSource, last *prosav1.Run) *composer {
	c := &composer{
		l: l, Prompt: form.Get("prompt"), RequestID: firstNonEmpty(form.Get("request"), rand.Text()), Source: source,
		InPlace: form.Get("in_place") != "",
	}
	device, folder, _ := strings.Cut(form.Get("project"), "|")
	agent, model, effort, profile := form.Get("agent"), form.Get("model"), form.Get("effort"), form.Get("profile")
	of := form.Get("model_of") // the agent that the model was chosen for
	switch {
	case device != "":
	case source != nil:
		device, folder = source.device, source.folder
		agent = firstNonEmpty(agent, source.agent)
		if model == "" && agent == source.agent {
			model, of = source.model, source.agent
		}
	case last != nil:
		device, folder = last.DeviceId, last.Folder
		if agent == "" {
			agent, model, effort, profile, of = last.Agent, last.Model, last.Effort, last.Profile, last.Agent
		}
	}
	c.chooseProject(machines, device, folder, form.Has("project"))
	if c.at == nil {
		return c
	}
	c.chooseAgent(agent)
	c.chooseHow(model, of, effort, profile)
	c.chooseFreedom(form.Get("freedom"))
	c.chooseLimit(form.Get("limit"))
	if source != nil {
		source.fits = source.device == c.at.DeviceId && source.agent == c.agent && source.folder == c.folder
		source.Same = source.fits && source.RunURL == ""
		worktree := strings.Contains(source.folder, "/worktrees/")
		if source.device == c.at.DeviceId && !source.Same && source.RunURL == "" && source.agent == c.agent && !opens(c.at, source.folder) && source.folder != "" && !worktree {
			source.Lost = "prosa runner allow " + shortenHomePath(source.folder)
		}
	}
	return c
}

// opens reports whether a machine lets agents into a folder.
func opens(m *prosav1.Machine, folder string) bool {
	return slices.ContainsFunc(m.Folders, func(f *prosav1.MachineFolder) bool { return runs.Below(folder, f.Path) })
}

// samePlace finds the repository of the source on a machine. The same name is
// not enough, and neither is one of two.
func (s *runSource) samePlace(m *prosav1.Machine) (folder string) {
	for _, f := range m.Folders {
		if here := placeOf(f.Remote); s.repo == "" || !here.Repo || here.Slug != s.repo {
			continue
		}
		if folder != "" {
			return ""
		}
		folder = f.Path
	}
	return folder
}

// chooseProject takes the project that the form or the last run names. One
// that a person asked for is never replaced by another.
func (c *composer) chooseProject(machines []*prosav1.Machine, device, folder string, asked bool) {
	machines = slices.Clone(machines)
	slices.SortStableFunc(machines, func(a, b *prosav1.Machine) int {
		if a.Online != b.Online {
			if a.Online {
				return -1
			}
			return 1
		}
		return c.l.Compare(a.Name, b.Name)
	})
	for _, m := range machines {
		if len(m.Folders) > 0 && (c.at == nil || m.DeviceId == device) {
			c.at = m
		}
	}
	if c.at == nil {
		return
	}
	folder = path.Clean(folder)
	switch known := slices.ContainsFunc(c.at.Folders, func(f *prosav1.MachineFolder) bool { return f.Path == folder }); {
	case c.at.DeviceId == device && known:
		c.folder = folder
	case c.at.DeviceId == device && opens(c.at, folder):
		c.folder = folder
	case asked && device != "":
		c.Gone = path.Base(folder)
	case c.Source != nil:
		c.folder = c.Source.samePlace(c.at)
		c.Source.Elsewhere = c.folder == ""
	case asked: // nothing was chosen yet
	default:
		c.folder = c.at.Folders[0].Path
		if i := slices.IndexFunc(c.at.Folders, func(f *prosav1.MachineFolder) bool { return f.Git }); i >= 0 {
			c.folder = c.at.Folders[i].Path
		}
	}
	called := map[string]int{}
	for _, m := range machines {
		called[m.Name]++
	}
	name := func(m *prosav1.Machine) string {
		if called[m.Name] > 1 {
			return m.Name + " (" + m.DeviceId[:min(8, len(m.DeviceId))] + ")"
		}
		return m.Name
	}
	for _, m := range machines {
		g := optionGroup{Label: name(m)}
		if !m.Online {
			g.Label = c.l.T("{machine}, away", "machine", g.Label)
		}
		// The projects come first, by name, and the plain folders after them.
		folders := slices.Clone(m.Folders)
		slices.SortStableFunc(folders, func(a, b *prosav1.MachineFolder) int {
			if a.Git != b.Git {
				if a.Git {
					return -1
				}
				return 1
			}
			return cmp.Or(c.l.Compare(a.Name, b.Name), strings.Compare(a.Path, b.Path))
		})
		found := false
		for _, f := range folders {
			o := option{Value: m.DeviceId + "|" + f.Path, Label: f.Name, Selected: m == c.at && f.Path == c.folder}
			if in := apart(f, m.Folders); in != "" {
				o.Label = c.l.T("{project}, in {folder}", "project", f.Name, "folder", in)
			}
			if !f.Git {
				o.Label = c.l.T("{name} (folder) // not a git project", "name", o.Label)
			}
			found = found || o.Selected
			g.Options = append(g.Options, o)
		}
		if m == c.at && !found && c.folder != "" { // a folder inside a project
			g.Options = append([]option{{Value: m.DeviceId + "|" + c.folder, Label: shortenHomePath(c.folder), Selected: true}}, g.Options...)
		}
		c.Projects = append(c.Projects, g)
	}
	if c.folder == "" {
		c.Projects = append([]optionGroup{{Options: []option{{Label: c.l.T("Choose one // project"), Selected: true}}}}, c.Projects...)
	}
	c.Machine, c.Away = name(c.at), !c.at.Online
	var in *prosav1.MachineFolder
	for _, f := range c.at.Folders {
		if runs.Below(c.folder, f.Path) && (in == nil || len(f.Path) > len(in.Path)) {
			in = f
		}
	}
	c.Perhaps = in != nil && !in.Git && in.Path != c.folder
	c.Git = c.folder == "" || c.Perhaps || in != nil && in.Git
}

// apart is as much of the path to a folder as it takes to tell it from the
// others with its name. It is empty when the name is enough.
func apart(f *prosav1.MachineFolder, all []*prosav1.MachineFolder) string {
	parts := func(p string) []string { return strings.Split(strings.Trim(path.Dir(p), "/"), "/") }
	var others [][]string
	for _, o := range all {
		if o.Name == f.Name && o.Path != f.Path {
			others = append(others, parts(o.Path))
		}
	}
	if len(others) == 0 {
		return ""
	}
	own := parts(f.Path)
	for n := 1; n <= len(own) && own[0] != ""; n++ {
		end := own[len(own)-n:]
		if !slices.ContainsFunc(others, func(o []string) bool { return len(o) >= n && slices.Equal(o[len(o)-n:], end) }) {
			return strings.Join(end, "/")
		}
	}
	return path.Dir(f.Path)
}

// folderWith is the folder of a machine that dir is in, or nil.
func folderWith(m *prosav1.Machine, dir string) *prosav1.MachineFolder {
	var in *prosav1.MachineFolder
	for _, f := range m.Folders {
		if runs.Below(dir, f.Path) && (in == nil || len(f.Path) > len(in.Path)) {
			in = f
		}
	}
	return in
}

func (c *composer) chooseAgent(agent string) {
	all := c.at.Agents
	i := slices.IndexFunc(all, func(a *prosav1.MachineAgent) bool { return a.Name == agent })
	if i < 0 {
		i = max(0, slices.IndexFunc(all, func(a *prosav1.MachineAgent) bool { return a.Problem == "" }))
	}
	if len(all) == 0 {
		c.Problem = c.l.T("There is no agent that prosa can start on {machine}.", "machine", c.Machine)
		return
	}
	c.agent, c.Problem = all[i].Name, problems.or(c.l, all[i].Problem)
	for n, a := range all {
		o := option{Value: a.Name, Label: displayAgent(a.Name), Selected: n == i}
		if a.Problem != "" {
			o.Label = c.l.T("{agent} (not ready)", "agent", o.Label)
		}
		c.Agents = append(c.Agents, o)
	}
}

func (c *composer) chooseHow(model, of, effort, profile string) {
	i := slices.IndexFunc(c.at.Agents, func(a *prosav1.MachineAgent) bool { return a.Name == c.agent })
	if i < 0 {
		return
	}
	a := c.at.Agents[i]
	pick := func(first string, values []string, chosen string, label func(string) string) []option {
		out := []option{{Label: first, Selected: !slices.Contains(values, chosen)}}
		for _, v := range values {
			out = append(out, option{Value: v, Label: label(v), Selected: v == chosen})
		}
		return out
	}
	models := a.Models
	if model != "" && !slices.Contains(models, model) && runs.ValidModel(model) && of == c.agent {
		models = append(slices.Clone(models), model)
	}
	c.Models = pick(c.l.T("As set there // model or effort, in the settings of the agent"), models, model, func(s string) string { return displayModel(c.l, s) })
	c.Efforts = pick(c.l.T("As set there // model or effort, in the settings of the agent"), a.Efforts, effort, func(s string) string { return effortName(c.l, s) })
	if len(a.Profiles) > 0 {
		c.Profiles = pick(c.l.T("Default // the profile an agent uses by itself"), a.Profiles, profile, func(s string) string { return s })
	}
}

// effortName is how hard an agent thinks. A word that prosa does not know
// stays as the agent writes it.
func effortName(l *i18n.Locale, effort string) string {
	switch effort {
	case "minimal":
		return l.T("Minimal // effort")
	case "low":
		return l.T("Low // effort")
	case "medium":
		return l.T("Medium // effort")
	case "high":
		return l.T("High // effort")
	case "max":
		return l.T("Max // effort")
	}
	return titleWord(effort)
}

// Agent is the one that the settings are drawn for.
func (c *composer) Agent() string { return c.agent }

func (c *composer) chooseFreedom(want string) {
	if !runs.ValidFreedom(want) || !runs.Within(want, c.at.MaxFreedom) {
		want = runs.Look
	}
	c.freedom = want
	where := inProject
	switch {
	case c.InPlace || !c.Git:
	case c.Perhaps:
		where = i18n.Msg("Changes files in a copy, or in the folder itself when it has no git.")
	default:
		where = inCopy
	}
	c.Freedoms = freedoms(c.l, c.agent, where, c.at, want)
	c.Terms = c.terms()
}

// terms names what the notes of the freedoms promise. A form that was drawn for
// other terms has to be looked at again. Working in the project itself is a box
// that somebody ticks, so it is not part of them.
func (c *composer) terms() string {
	place, commands := "project", "sandbox"
	switch {
	case c.Perhaps:
		place = "perhaps"
	case c.Git:
		place = "copy"
	}
	if c.agent == "claude-code" {
		commands = "asks"
	}
	return place + " " + commands
}

var errOtherTerms = i18n.Msg("The settings changed with what you chose. Look at them, then press the button again.")

var (
	inProject = i18n.Msg("Changes files right in the project.")
	inCopy    = i18n.Msg("Changes files in a copy.")
)

func freedoms(l *i18n.Locale, agent, where string, m *prosav1.Machine, chosen string) []option {
	edit := l.T(where) + " " + l.T("Asks you before it runs a command.")
	if agent != "claude-code" {
		edit = l.T(where) + " " + l.T("Runs commands in its own sandbox.")
	}
	out := []option{
		{Value: runs.Look, Label: freedomName(l, runs.Look), Note: l.T("Reads and answers. Changes nothing.")},
		{Value: runs.Edit, Label: freedomName(l, runs.Edit), Note: edit},
		{Value: runs.Full, Label: freedomName(l, runs.Full), Note: l.T("Does anything on {machine} without asking.", "machine", m.Name)},
	}
	for i := range out {
		out[i].Selected = out[i].Value == chosen
	}
	onlyWhat(l, m, out)
	return out
}

// onlyWhat turns off the freedoms that the machine does not allow.
func onlyWhat(l *i18n.Locale, m *prosav1.Machine, out []option) {
	more := allowMore(l, m)
	for i := range out {
		if !runs.Within(out[i].Value, m.MaxFreedom) {
			out[i].Disabled, out[i].Note, out[i].More = true, l.T("Not allowed on {machine}.", "machine", m.Name), more
			more = ""
		}
	}
}

// allowMore says how to let agents do more on a machine that does not allow all.
func allowMore(l *i18n.Locale, m *prosav1.Machine) template.HTML {
	switch m.MaxFreedom {
	case runs.Full:
		return ""
	case runs.Edit:
		return l.Rich("For *Full access* on {machine}, run there: `prosa runner on --freedom full`", "machine", m.Name)
	}
	return l.Rich("For *Can edit* on {machine}, run there: `prosa runner on --freedom edit`. For *Full access*, end it with `full`.", "machine", m.Name)
}

func (c *composer) chooseLimit(want string) {
	if v, err := strconv.ParseFloat(strings.TrimSpace(want), 64); err == nil && v > 0 && (c.at.MaxCostRun == 0 || v <= c.at.MaxCostRun) {
		c.Limit = strings.TrimSpace(want)
	} else if c.at.MaxCostRun > 0 {
		c.Limit = strconv.FormatFloat(c.at.MaxCostRun, 'f', -1, 64)
	}
	if c.at.MaxCostRun > 0 {
		c.MostRun = strconv.FormatFloat(c.at.MaxCostRun, 'f', -1, 64)
	}
}

// request turns the form into what the server takes.
func (c *composer) request(form url.Values, by string) (*prosav1.CreateRunRequest, error) {
	if c.at == nil {
		return nil, errors.New(c.l.T("No machine takes runs yet."))
	}
	device, folder, _ := strings.Cut(form.Get("project"), "|")
	if folder == "" {
		return nil, errors.New(c.l.T("Choose a project to work in first."))
	}
	if form.Has("terms") && form.Get("terms") != c.Terms && form.Get("freedom") != runs.Look {
		return nil, errors.New(c.l.T(errOtherTerms))
	}
	limit := 0.0
	if s := strings.TrimSpace(strings.ReplaceAll(form.Get("limit"), ",", ".")); s != "" {
		v, err := strconv.ParseFloat(strings.TrimPrefix(s, "$"), 64)
		if err != nil || !(v > 0) {
			return nil, errors.New(c.l.T("The limit is an amount of dollars, such as {example}.", "example", c.l.Decimal(2.5, 2)))
		}
		limit = v
	}
	req := &prosav1.CreateRunRequest{
		DeviceId: device, Folder: folder, Agent: form.Get("agent"), Profile: form.Get("profile"),
		Model: form.Get("model"), Effort: form.Get("effort"), Freedom: form.Get("freedom"), InPlace: form.Get("in_place") != "",
		LimitUsd: limit, Prompt: form.Get("prompt"), SaveOnly: form.Get("then") == "save", AskedBy: by, RequestId: form.Get("request"),
	}
	if c.Source != nil {
		switch goes := form.Get("goes"); {
		case goes == goesSame && c.Source.fits: // the server refuses it when another run has it by now
			req.ResumeSessionId = c.Source.ID
		case goes == goesNew:
			req.ContextSessionId = c.Source.ID
		default:
			return nil, errors.New(c.l.T(errOtherTerms))
		}
	}
	return req, nil
}
