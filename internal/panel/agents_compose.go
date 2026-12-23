package panel

import (
	"cmp"
	"crypto/rand"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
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
	InPlace  bool

	at      *prosav1.Machine
	folder  string
	agent   string
	freedom string
}

type optionGroup struct {
	Label   string
	Options []option
}

type option struct {
	Value, Label, Note string
	Selected, Disabled bool
}

// runSource is the session that a run goes on with.
type runSource struct {
	ID, Title, URL, Agent string
	Same                  bool // the same agent goes on in the same session
	Lost                  string
	Place                 string
	Elsewhere             bool // its project is not on the chosen machine
	device, agent, folder string
	model                 string
}

func newRunSource(s *prosav1.Session) *runSource {
	title, _ := promptTitle(s.GetFirstPrompt())
	return &runSource{
		ID: s.Id, Title: title, URL: sessionURL(s.Id), Agent: displayAgent(s.Agent),
		Place:  placeOf(firstNonEmpty(s.ProjectRemote, s.ProjectPath)).Name,
		device: s.DeviceId, agent: s.Agent, folder: s.ProjectPath, model: s.GetModel(),
	}
}

func sessionURL(id string) string { return withQuery("/sessions", url.Values{"session": {id}}) }

// newComposer fills the form from what was chosen, else from the session to
// go on with, else from the last run. The freedom is never carried over.
func newComposer(form url.Values, machines []*prosav1.Machine, source *runSource, last *prosav1.Run) *composer {
	c := &composer{
		Prompt: form.Get("prompt"), RequestID: firstNonEmpty(form.Get("request"), rand.Text()), Source: source,
		InPlace: form.Get("in_place") != "",
	}
	device, folder, _ := strings.Cut(form.Get("project"), "|")
	agent, model, effort, profile := form.Get("agent"), form.Get("model"), form.Get("effort"), form.Get("profile")
	switch {
	case device != "":
	case source != nil:
		device, folder = source.device, source.folder
		agent = firstNonEmpty(agent, source.agent)
		if model == "" && agent == source.agent {
			model = source.model
		}
	case last != nil:
		device, folder = last.DeviceId, last.Folder
		if agent == "" {
			agent, model, effort, profile = last.Agent, last.Model, last.Effort, last.Profile
		}
	}
	c.chooseProject(machines, device, folder)
	if c.at == nil {
		return c
	}
	c.chooseAgent(agent)
	c.chooseHow(model, effort, profile)
	c.chooseFreedom(form.Get("freedom"))
	c.chooseLimit(form.Get("limit"))
	if source != nil {
		source.Same = source.device == c.at.DeviceId && source.agent == c.agent && source.folder == c.folder
		worktree := strings.Contains(source.folder, "/worktrees/")
		if source.device == c.at.DeviceId && !source.Same && source.agent == c.agent && !opens(c.at, source.folder) && source.folder != "" && !worktree {
			source.Lost = "prosa runner allow " + shortenHomePath(source.folder)
		}
	}
	return c
}

// opens reports whether a machine lets agents into a folder.
func opens(m *prosav1.Machine, folder string) bool {
	return slices.ContainsFunc(m.Folders, func(f *prosav1.MachineFolder) bool { return runs.Below(folder, f.Path) })
}

// samePlace finds the project of the source on a machine.
func (s *runSource) samePlace(m *prosav1.Machine) string {
	for _, f := range m.Folders {
		if f.Git && s.Place != "" && (f.Name == s.Place || placeOf(firstNonEmpty(f.Remote, f.Path)).Name == s.Place) {
			return f.Path
		}
	}
	return ""
}

func (c *composer) chooseProject(machines []*prosav1.Machine, device, folder string) {
	machines = slices.Clone(machines)
	slices.SortStableFunc(machines, func(a, b *prosav1.Machine) int {
		if a.Online != b.Online {
			if a.Online {
				return -1
			}
			return 1
		}
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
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
	case c.Source != nil:
		c.folder = c.Source.samePlace(c.at)
		c.Source.Elsewhere = c.folder == ""
	default:
		c.folder = c.at.Folders[0].Path
		if i := slices.IndexFunc(c.at.Folders, func(f *prosav1.MachineFolder) bool { return f.Git }); i >= 0 {
			c.folder = c.at.Folders[i].Path
		}
	}
	for _, m := range machines {
		g := optionGroup{Label: m.Name}
		if !m.Online {
			g.Label += ", away"
		}
		same := map[string]int{}
		for _, f := range m.Folders {
			same[f.Name]++
		}
		found := false
		for _, f := range m.Folders {
			o := option{Value: m.DeviceId + "|" + f.Path, Label: f.Name, Selected: m == c.at && f.Path == c.folder}
			if same[f.Name] > 1 {
				o.Label += ", in " + path.Base(path.Dir(f.Path))
			}
			if !f.Git {
				o.Label += " (folder)"
			}
			found = found || o.Selected
			g.Options = append(g.Options, o)
		}
		slices.SortStableFunc(g.Options, func(a, b option) int {
			return cmp.Or(
				cmp.Compare(strings.Count(a.Label, " (folder)"), strings.Count(b.Label, " (folder)")),
				cmp.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)),
			)
		})
		if m == c.at && !found && c.folder != "" { // a folder inside a project
			g.Options = append([]option{{Value: m.DeviceId + "|" + c.folder, Label: shortenHomePath(c.folder), Selected: true}}, g.Options...)
		}
		c.Projects = append(c.Projects, g)
	}
	if c.folder == "" {
		c.Projects = append([]optionGroup{{Options: []option{{Label: "Choose one", Selected: true}}}}, c.Projects...)
	}
	c.Machine, c.Away = c.at.Name, !c.at.Online
	var in *prosav1.MachineFolder
	for _, f := range c.at.Folders {
		if runs.Below(c.folder, f.Path) && (in == nil || len(f.Path) > len(in.Path)) {
			in = f
		}
	}
	c.Git = c.folder == "" || in != nil && in.Git
}

func (c *composer) chooseAgent(agent string) {
	all := c.at.Agents
	i := slices.IndexFunc(all, func(a *prosav1.MachineAgent) bool { return a.Name == agent })
	if i < 0 {
		i = max(0, slices.IndexFunc(all, func(a *prosav1.MachineAgent) bool { return a.Problem == "" }))
	}
	if len(all) == 0 {
		c.Problem = "There is no agent that prosa can start on " + c.Machine + "."
		return
	}
	c.agent, c.Problem = all[i].Name, all[i].Problem
	for n, a := range all {
		o := option{Value: a.Name, Label: displayAgent(a.Name), Selected: n == i}
		if a.Problem != "" {
			o.Label += " (not ready)"
		}
		c.Agents = append(c.Agents, o)
	}
}

func (c *composer) chooseHow(model, effort, profile string) {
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
	if model != "" && !slices.Contains(models, model) && runs.ValidModel(model) && modelFits(c.agent, model) {
		models = append(slices.Clone(models), model)
	}
	c.Models = pick("As set there", models, model, displayModel)
	c.Efforts = pick("As set there", a.Efforts, effort, titleWord)
	if len(a.Profiles) > 0 {
		c.Profiles = pick("Default", a.Profiles, profile, func(s string) string { return s })
	}
}

// modelFits keeps the name of a model from moving to another agent.
func modelFits(agent, model string) bool {
	claude := strings.HasPrefix(model, "claude") || slices.Contains([]string{"haiku", "sonnet", "opus", "fable"}, model)
	return claude == (agent == "claude-code")
}

func (c *composer) chooseFreedom(want string) {
	if !runs.ValidFreedom(want) || !runs.Within(want, c.at.MaxFreedom) {
		want = runs.Look
	}
	c.freedom = want
	c.Freedoms = freedoms(c.agent, c.Git && !c.InPlace, c.at, want)
}

func freedoms(agent string, copied bool, m *prosav1.Machine, chosen string) []option {
	where := "Changes files right in the project."
	if copied {
		where = "Changes files in a copy."
	}
	edit := where + " Asks you before it runs a command."
	if agent != "claude-code" {
		edit = where + " Runs commands in its own sandbox."
	}
	out := []option{
		{Value: runs.Look, Label: "Look", Note: "Reads and answers. Changes nothing."},
		{Value: runs.Edit, Label: "Edit", Note: edit},
		{Value: runs.Full, Label: "Full", Note: "Does anything on " + m.Name + " without asking."},
	}
	for i := range out {
		out[i].Selected = out[i].Value == chosen
		if !runs.Within(out[i].Value, m.MaxFreedom) {
			out[i].Disabled, out[i].Note = true, "Not allowed on "+m.Name+"."
		}
	}
	return out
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
		return nil, fmt.Errorf("no machine takes runs yet")
	}
	device, folder, _ := strings.Cut(form.Get("project"), "|")
	if folder == "" {
		return nil, fmt.Errorf("choose a project to work in first")
	}
	limit := 0.0
	if s := strings.TrimSpace(strings.ReplaceAll(form.Get("limit"), ",", ".")); s != "" {
		v, err := strconv.ParseFloat(strings.TrimPrefix(s, "$"), 64)
		if err != nil || v < 0 {
			return nil, fmt.Errorf("the limit is an amount of dollars, such as 2.50")
		}
		limit = v
	}
	req := &prosav1.CreateRunRequest{
		DeviceId: device, Folder: folder, Agent: form.Get("agent"), Profile: form.Get("profile"),
		Model: form.Get("model"), Effort: form.Get("effort"), Freedom: form.Get("freedom"), InPlace: form.Get("in_place") != "",
		LimitUsd: limit, Prompt: form.Get("prompt"), SaveOnly: form.Get("then") == "save", AskedBy: by, RequestId: form.Get("request"),
	}
	if c.Source != nil {
		if c.Source.Same {
			req.ResumeSessionId = c.Source.ID
		} else {
			req.ContextSessionId = c.Source.ID
		}
	}
	return req, nil
}
