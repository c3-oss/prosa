package panel

import (
	"fmt"
	"html/template"
	"net/http"
	"regexp"
	"strings"
	"time"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/panel/render"
	"github.com/c3-oss/prosa/internal/runs"
)

// runLine is a run in a list.
type runLine struct {
	*prosav1.Run
	URL, Place, Land string
	Machine          string
	Away             bool
	Mark             template.HTML
	AgentName        string
	Status           runStatus
	When, WhenFull   string
	Length, Spend    string
	Changes          string // "3 files, +10 −2"
	Ask              *runAsk
}

// runStatus says how a run stands. Bad is for what went wrong.
type runStatus struct {
	Word string
	Bad  bool
	On   bool // it waits for the owner
}

func statusOf(run *prosav1.Run) runStatus {
	switch run.State {
	case runs.Saved:
		return runStatus{Word: "Saved"}
	case runs.Queued:
		return runStatus{Word: "Up next"}
	case runs.Running:
		return runStatus{Word: "Working"}
	case runs.Waiting:
		return runStatus{Word: "Needs you", On: true}
	case runs.Failed:
		return runStatus{Word: "Failed", Bad: true}
	case runs.Interrupted:
		return runStatus{Word: "Cut off", Bad: true}
	}
	switch {
	case run.Review == runs.ReviewOpen:
		return runStatus{Word: "To review", On: true}
	case run.State == runs.Stopped:
		return runStatus{Word: "Stopped"}
	case run.Review == runs.ReviewKept:
		return runStatus{Word: "Kept"}
	case run.Review == runs.ReviewBranched:
		return runStatus{Word: "On a branch"}
	case run.Review == runs.ReviewDiscarded:
		return runStatus{Word: "Thrown away"}
	}
	return runStatus{Word: "Done"}
}

// runAsk is what a run wants to know, with the form that answers it.
type runAsk struct {
	*prosav1.RunQuestion
	RunID, CSRF, Agent string
}

func (a runAsk) IsChoice() bool { return a.Kind == runs.Choice }

// runLines turns runs into lines, with the names of machines and the colors of
// projects.
type runLines struct {
	csrf     string
	machines map[string]*prosav1.Machine
	names    deviceNames
	fam      *families
}

func (p *Panel) newRunLines(r *http.Request, machines []*prosav1.Machine, list []*prosav1.Run) runLines {
	l := runLines{csrf: p.csrfFromRequest(r), machines: map[string]*prosav1.Machine{}}
	for _, m := range machines {
		l.machines[m.DeviceId] = m
	}
	regions := make([]string, 0, len(list))
	for _, run := range list {
		regions = append(regions, runPlace(run).Region)
		if l.machines[run.DeviceId] == nil && l.names == nil {
			l.names, _ = p.loadDeviceNames(r.Context())
		}
	}
	l.fam = p.familiesFor(r, regions)
	return l
}

func runPlace(run *prosav1.Run) place { return placeOf(firstNonEmpty(run.ProjectRemote, run.Folder)) }

func (l runLines) of(run *prosav1.Run) runLine {
	here := runPlace(run)
	out := runLine{
		Run: run, URL: "/agents/runs/" + run.Id, Place: here.Name, Land: l.fam.land(here), Away: true,
		Mark: agentMark(run.Agent), AgentName: displayAgent(run.Agent), Status: statusOf(run), Spend: runCost(run.CostUsd),
	}
	if m := l.machines[run.DeviceId]; m != nil {
		out.Machine, out.Away = m.Name, !m.Online
	} else {
		out.Machine = l.names.of(run.DeviceId)
	}
	at := run.UpdatedAt.AsTime()
	switch {
	case run.FinishedAt != nil && runs.Ended(run.State):
		at = run.FinishedAt.AsTime()
	case run.State == runs.Saved || run.State == runs.Queued:
		at = run.CreatedAt.AsTime()
	}
	out.When, out.WhenFull = relativeTime(at), stampSeconds(at)
	if run.StartedAt != nil && run.FinishedAt != nil && run.FinishedAt.AsTime().After(run.StartedAt.AsTime()) && runs.Ended(run.State) {
		took := run.FinishedAt.AsTime().Sub(run.StartedAt.AsTime())
		if out.Length = formatLength(took); took < time.Minute {
			out.Length = fmt.Sprintf("%ds", max(1, int(took.Seconds())))
		}
	}
	if run.FilesChanged > 0 {
		out.Changes = fmt.Sprintf("%s, +%d −%d", pluralize(int64(run.FilesChanged), "file", "files"), run.LinesAdded, run.LinesRemoved)
	}
	if run.State == runs.Waiting && run.Question != nil {
		out.Ask = &runAsk{RunQuestion: run.Question, RunID: run.Id, CSRF: l.csrf, Agent: out.AgentName}
	}
	return out
}

// NeedsYou is a method so that templates and lists agree.
func (l runLine) NeedsYou() bool { return runs.NeedsYou(l.State, l.Review) }

// Ended reports whether the agent is done, well or not.
func (l runLine) Ended() bool { return runs.Ended(l.State) }

// Settling is set while the machine does what was decided about the changes.
func (l runLine) Settling() bool { return l.Ended() && l.Activity != "" }

func (l runLine) FreedomName() string { return freedomName(l.Freedom) }

func freedomName(f string) string {
	switch f {
	case runs.Edit:
		return "Edit"
	case runs.Full:
		return "Full"
	}
	return "Look"
}

// runCost is short for sums that most often are cents.
func runCost(usd float64) string {
	switch {
	case usd <= 0:
		return ""
	case usd < 0.01:
		return "<$0.01"
	}
	return formatUSD(usd)
}

// machineView is a machine that takes runs.
type machineView struct {
	*prosav1.Machine
	Seen, SeenFull string
	Agents         []machineAgent
	Freedom        string
	Limits         string
	Folders        string
	FolderList     string
}

type machineAgent struct {
	Mark                   template.HTML
	Name, Version, Problem string
}

func newMachineView(m *prosav1.Machine) machineView {
	seen := m.LastSeen.AsTime()
	v := machineView{
		Machine: m, Seen: relativeTime(seen), SeenFull: stampSeconds(seen), Freedom: freedomName(m.MaxFreedom),
		Folders: pluralize(int64(len(m.Folders)), "folder", "folders"),
	}
	for _, a := range m.Agents {
		v.Agents = append(v.Agents, machineAgent{Mark: agentMark(a.Name), Name: displayAgent(a.Name), Version: a.Version, Problem: a.Problem})
	}
	var limits []string
	if m.MaxRunning > 0 {
		limits = append(limits, fmt.Sprintf("%d at once", m.MaxRunning))
	}
	if m.MaxCostRun > 0 {
		limits = append(limits, formatUSDShort(m.MaxCostRun)+" for each start")
	}
	if m.MaxCostDay > 0 {
		limits = append(limits, formatUSDShort(m.MaxCostDay)+" a day")
	}
	v.Limits = strings.Join(limits, ", ")
	names := make([]string, 0, len(m.Folders))
	for _, f := range m.Folders {
		names = append(names, shortenHomePath(f.Path))
	}
	v.FolderList = strings.Join(names, "\n")
	return v
}

// changeView is a file that a run changed.
type changeView struct {
	*prosav1.RunChange
	Lines []diffLine
	Open  bool
}

// diffLine is a line of a patch: "+", "-", "@" or " ".
type diffLine struct{ Kind, Old, New, Text string }

func (c changeView) Word() string {
	switch c.Kind {
	case "added":
		return "new"
	case "removed":
		return "deleted"
	case "renamed":
		return "was " + c.OldPath
	}
	return ""
}

// newChangeViews opens the files by themselves, as long as they are short. At
// work they stay closed, below what the agent does.
func newChangeViews(in []*prosav1.RunChange, working bool) []changeView {
	out := make([]changeView, 0, len(in))
	room := 400
	if working {
		room = 0
	}
	for _, c := range in {
		v := changeView{RunChange: c, Lines: parsePatch(c.Patch)}
		if len(v.Lines) > 0 && len(v.Lines) <= room {
			v.Open, room = true, room-len(v.Lines)
		}
		out = append(out, v)
	}
	return out
}

func parsePatch(patch string) []diffLine {
	if patch == "" {
		return nil
	}
	var (
		out        []diffLine
		was, is, n int
	)
	for line := range strings.Lines(patch) {
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			line = " "
		}
		d := diffLine{Kind: line[:1], Text: line[1:]}
		switch d.Kind {
		case "@":
			if _, err := fmt.Sscanf(line, "@@ -%d", &was); err != nil {
				was = 0
			}
			if i := strings.IndexByte(line, '+'); i >= 0 {
				if _, err := fmt.Sscanf(line[i:], "+%d", &is); err != nil {
					is = 0
				}
			}
			_, d.Text, _ = strings.Cut(line[2:], "@@")
			d.Text = strings.TrimSpace(d.Text)
			if n++; n == 1 && d.Text == "" && was <= 1 {
				continue // the file starts here
			}
		case "+":
			d.New = fmt.Sprint(is)
			is++
		case "-":
			d.Old = fmt.Sprint(was)
			was++
		case "\\":
			d.Kind, d.Text = " ", "(no line break at the end)"
		default:
			d.Kind, d.Old, d.New = " ", fmt.Sprint(was), fmt.Sprint(is)
			was, is = was+1, is+1
		}
		out = append(out, d)
	}
	return out
}

// pendingGroups are what was asked but is not in the transcript yet, drawn as
// the bubbles it will have there. The turns are the ones since from.
func pendingGroups(messages []*prosav1.RunMessage, turns []*prosav1.Turn, from int64, whole bool) []render.TurnGroup {
	// What was asked up to a message that is there is not pending.
	there := 0
	for i, m := range messages {
		if m.TurnsBefore != nil && *m.TurnsBefore >= 0 && *m.TurnsBefore < from+int64(len(turns)) {
			there = i + 1
		}
	}
	said := make([]string, 0, len(turns))
	for _, t := range turns {
		if t.Role == "user" {
			said = append(said, squeeze(t.Content))
		}
	}
	var out []render.TurnGroup
	for i, m := range messages {
		if i < there {
			continue
		}
		body := squeeze(m.Body)
		if r := []rune(body); len(r) > 300 {
			body = string(r[:300])
		}
		// Without its place, the words have to do, once an agent may have them.
		guess := there == 0 && m.TurnsBefore == nil && (m.StartedAt != nil || m.Outcome != "")
		found := -1
		for at, s := range said {
			if guess && strings.Contains(s, body) {
				found = at
				break
			}
		}
		if found >= 0 {
			said = said[found+1:]
			continue
		}
		if m.Outcome != "" && (!whole || guess && from > 0) && !neverSent(messages[i:]) {
			continue
		}
		turn := render.Turn{Role: "user", Body: render.PlainText(m.Body)}
		if m.StartedAt != nil {
			turn.Ts = m.StartedAt.AsTime()
		}
		out = append(out, render.TurnGroup{Kind: "single", Turn: turn})
	}
	return out
}

// neverSent reports whether the agent got none of these messages, and will not.
func neverSent(messages []*prosav1.RunMessage) bool {
	for _, m := range messages {
		if m.StartedAt != nil || m.Outcome == "" {
			return false
		}
	}
	return len(messages) > 0
}

func squeeze(s string) string { return strings.Join(strings.Fields(s), " ") }

// startsUntil says until when what was asked last waits for a machine that is away.
func startsUntil(messages []*prosav1.RunMessage) string {
	return dayTime(messages[len(messages)-1].CreatedAt.AsTime().Add(runs.StartWaits))
}

var backticks = regexp.MustCompile("`([^`\n]+)`")

// codeSpans shows what an agent put between backticks as code.
func codeSpans(s string) template.HTML {
	return template.HTML(backticks.ReplaceAllString(template.HTMLEscapeString(s), "<code>$1</code>")) // #nosec G203 -- escaped above
}
