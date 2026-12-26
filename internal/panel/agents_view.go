package panel

import (
	"fmt"
	"html/template"
	"net/http"
	"regexp"
	"strings"
	"time"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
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

	// These stand before the ones of Run, in the language of the reader.
	Activity, Error, FreedomName string
}

// runStatus says how a run stands. Bad is for what went wrong.
type runStatus struct {
	Word string
	Bad  bool
	On   bool // it waits for the owner
	Done bool // nothing about it is worth a word in a list
}

func statusOf(l *i18n.Locale, run *prosav1.Run) runStatus {
	switch run.State {
	case runs.Saved:
		return runStatus{Word: l.T("Saved // a run, for later")}
	case runs.Queued:
		return runStatus{Word: l.T("Up next // a run")}
	case runs.Running:
		return runStatus{Word: l.T("Working // a run")}
	case runs.Waiting:
		return runStatus{Word: l.T("Needs you // a run"), On: true}
	case runs.Failed:
		return runStatus{Word: l.T("Failed // a run"), Bad: true}
	case runs.Interrupted:
		return runStatus{Word: l.T("Cut off // a run"), Bad: true}
	}
	switch {
	case run.Review == runs.ReviewOpen:
		return runStatus{Word: l.T("To review // the changes of a run"), On: true}
	case run.State == runs.Stopped:
		return runStatus{Word: l.T("Stopped // a run")}
	case run.Review == runs.ReviewKept:
		return runStatus{Word: l.T("Merged // the changes of a run")}
	case run.Review == runs.ReviewBranched:
		return runStatus{Word: l.T("On a branch // the changes of a run")}
	case run.Review == runs.ReviewDiscarded:
		return runStatus{Word: l.T("Discarded // the changes of a run")}
	}
	return runStatus{Word: l.T("Done // a run"), Done: true}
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
	lang     *i18n.Locale
	csrf     string
	machines map[string]*prosav1.Machine
	names    deviceNames
	fam      *families
}

func (p *Panel) newRunLines(r *http.Request, machines []*prosav1.Machine, list []*prosav1.Run) runLines {
	l := runLines{lang: langOf(r), csrf: p.csrfFromRequest(r), machines: map[string]*prosav1.Machine{}}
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
	here, in := runPlace(run), l.lang
	out := runLine{
		Run: run, URL: "/agents/runs/" + run.Id, Place: here.label(in), Land: l.fam.land(here), Away: true,
		Mark: agentMark(run.Agent), AgentName: displayAgent(run.Agent), Status: statusOf(in, run), Spend: runCost(in, run.CostUsd),
		Activity: activities.or(in, run.Activity), Error: problems.or(in, run.Error), FreedomName: freedomName(in, run.Freedom),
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
	out.When, out.WhenFull = relativeTime(in, at), stampSeconds(in, at)
	if run.StartedAt != nil && run.FinishedAt != nil && run.FinishedAt.AsTime().After(run.StartedAt.AsTime()) && runs.Ended(run.State) {
		took := run.FinishedAt.AsTime().Sub(run.StartedAt.AsTime())
		if out.Length = in.Length(took); took < time.Minute {
			out.Length = in.Duration(max(took, time.Second))
		}
	}
	if run.FilesChanged > 0 {
		out.Changes = commas(in.N(run.FilesChanged, "{n} file|{n} files"), "+"+in.Int(int64(run.LinesAdded))+" −"+in.Int(int64(run.LinesRemoved)))
	}
	if run.State == runs.Waiting && run.Question != nil {
		out.Ask = &runAsk{RunQuestion: questionIn(in, run.Question), RunID: run.Id, CSRF: l.csrf, Agent: out.AgentName}
	}
	return out
}

// NeedsYou is a method so that templates and lists agree.
func (l runLine) NeedsYou() bool { return runs.NeedsYou(l.State, l.Review) }

// Ended reports whether the agent is done, well or not.
func (l runLine) Ended() bool { return runs.Ended(l.State) }

// Settling is set while the machine does what was decided about the changes.
func (l runLine) Settling() bool { return l.Ended() && l.Activity != "" }

func freedomName(l *i18n.Locale, f string) string {
	switch f {
	case runs.Edit:
		return l.T("Can edit // the access of an agent")
	case runs.Full:
		return l.T("Full access // of an agent")
	}
	return l.T("Can read // the access of an agent")
}

// runCost is short for sums that most often are cents.
func runCost(l *i18n.Locale, usd float64) string {
	switch {
	case usd <= 0:
		return ""
	case usd < 0.01:
		return "<" + l.USD(0.01)
	}
	return l.USD(usd)
}

// machineView is a machine that takes runs.
type machineView struct {
	*prosav1.Machine
	Row        thing
	Menu       rowMenu
	Agents     []machineAgent
	Freedom    string
	Limits     string
	FolderList string
}

type machineAgent struct {
	Mark                   template.HTML
	Name, Version, Problem string
}

func newMachineView(l *i18n.Locale, m *prosav1.Machine, csrf string) machineView {
	v := machineView{Machine: m, Freedom: freedomName(l, m.MaxFreedom), Row: thing{Face: avatar("icon", "disk"), Name: m.Name}}
	switch {
	case !m.Online:
		v.Row.Note = l.T("Last seen {ago}", "ago", relativeTime(l, m.LastSeen.AsTime()))
		v.Menu = rowMenu{Name: m.Name, CSRF: csrf, Items: []menuItem{{
			Label: l.T("Take off this list"), Post: "/agents/machines/" + m.DeviceId + "/forget", Danger: true,
			Confirm: l.T("Take {machine} off this list? What waits for it is saved for later. It comes back when its runner is on again.", "machine", m.Name),
		}}}
	case m.Running > 0:
		v.Row.Note = l.N(m.Running, "On, {n} working|On, {n} working // a machine")
	default:
		v.Row.Note = l.T("On // a machine")
	}
	for _, a := range m.Agents {
		v.Agents = append(v.Agents, machineAgent{Mark: agentMark(a.Name), Name: displayAgent(a.Name), Version: a.Version, Problem: problems.or(l, a.Problem)})
	}
	var limits []string
	if m.MaxRunning > 0 {
		limits = append(limits, l.N(m.MaxRunning, "{n} at once|{n} at once // runs"))
	}
	if m.MaxCostRun > 0 {
		limits = append(limits, l.T("{amount} for each start // spend of a machine", "amount", l.USDShort(m.MaxCostRun)))
	}
	if m.MaxCostDay > 0 {
		limits = append(limits, l.T("{amount} a day // spend of a machine", "amount", l.USDShort(m.MaxCostDay)))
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
	Word  string // what happened to the file, when it is more than a change
}

// diffLine is a line of a patch: "+", "-", "@" or " ".
type diffLine struct{ Kind, Old, New, Text string }

func changeWord(l *i18n.Locale, c *prosav1.RunChange) string {
	switch c.Kind {
	case "added":
		return l.T("new // a file")
	case "removed":
		return l.T("deleted // a file")
	case "renamed":
		return l.T("was {name} // the old name of a file", "name", c.OldPath)
	}
	oldMode, newMode, _ := modePatch(c.Patch)
	switch {
	case oldMode == "":
		return ""
	case newMode == "120000":
		return l.T("is a link now // a file")
	case oldMode == "120000":
		return l.T("is a file now // a link")
	case oldMode == "100644" && newMode == "100755":
		return l.T("is executable now // a file")
	case oldMode == "100755" && newMode == "100644":
		return l.T("is no longer executable // a file")
	default:
		return l.T("mode changed // a file")
	}
}

func modePatch(patch string) (oldMode, newMode, body string) {
	old, rest, ok := strings.Cut(patch, "\n")
	oldWords := strings.Fields(old)
	if !ok || len(oldWords) != 3 || oldWords[0] != "old" || oldWords[1] != "mode" {
		return "", "", patch
	}
	new, body, ok := strings.Cut(rest, "\n")
	newWords := strings.Fields(new)
	if !ok || len(newWords) != 3 || newWords[0] != "new" || newWords[1] != "mode" {
		return "", "", patch
	}
	return oldWords[2], newWords[2], body
}

// newChangeViews opens the files by themselves, as long as they are short. At
// work they stay closed, below what the agent does.
func newChangeViews(l *i18n.Locale, in []*prosav1.RunChange, working bool) []changeView {
	out := make([]changeView, 0, len(in))
	room := 400
	if working {
		room = 0
	}
	for _, c := range in {
		v := changeView{RunChange: c, Lines: parsePatch(l, c.Patch), Word: changeWord(l, c)}
		if len(v.Lines) > 0 && len(v.Lines) <= room {
			v.Open, room = true, room-len(v.Lines)
		}
		out = append(out, v)
	}
	return out
}

func parsePatch(l *i18n.Locale, patch string) []diffLine {
	oldMode, newMode, patch := modePatch(patch)
	if patch == "" && oldMode == "" {
		return nil
	}
	var (
		out        []diffLine
		was, is, n int
	)
	if oldMode != "" {
		out = append(out, diffLine{Kind: "@", Text: l.T("Mode {old} → {new}", "old", oldMode, "new", newMode)})
	}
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
			d.Kind, d.Text = " ", l.T("(no line break at the end) // of a file")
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

// neverSent reports whether nothing says that the agent got one of these messages,
// or will.
func neverSent(messages []*prosav1.RunMessage) bool {
	for _, m := range messages {
		if m.StartedAt != nil || m.Outcome == "" {
			return false
		}
	}
	return len(messages) > 0
}

func squeeze(s string) string { return strings.Join(strings.Fields(s), " ") }

// deadline is a time that is hours away.
func deadline(l *i18n.Locale, until time.Time) string {
	if localDay(until).Equal(localDay(nowFn())) {
		return clock(l, until)
	}
	return l.Stamp(l.Format(until.In(time.Local), l.Dates.Day), clock(l, until))
}

var backticks = regexp.MustCompile("`([^`\n]+)`")

// codeSpans shows what an agent put between backticks as code.
func codeSpans(s string) template.HTML {
	return template.HTML(backticks.ReplaceAllString(template.HTMLEscapeString(s), "<code>$1</code>")) // #nosec G203 -- escaped above
}
