package panel

import (
	"net/url"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/runs"
)

func galleryRuns() []part {
	const group = "Running agents"
	return []part{
		{
			ID: "run", Name: "Run", Also: "task, job, state", Group: group, Defines: []string{"run-line", "run-status"},
			To:    "list what agents were asked to do",
			When:  "For runs one under the other, in the columns that sessions have.",
			Not:   "Sessions (list of sessions).",
			Write: "Dot is a runLine. Its state is a tag: filled when the run waits for its owner, red when it went wrong. A run that is just done has none.",
			Keys:  [][2]string{{"Enter", "opens the run"}},
			Hears: "One link per run, with its time, project, title, state, agent, machine, length and spend.",
			Examples: []example{
				{Name: "At rest", Markup: `<ol class="lines is-dated">{{range .}}{{template "run-line" .}}{{end}}</ol>`, Data: month(func(w sampleWork) any { return w.runs() })},
				{Name: "Only the state", Markup: `{{template "run-status" .}}`, Data: month(func(w sampleWork) any { return w.runs()[0] })},
			},
		},
		{
			ID: "bar-note", Name: "What needs you", Also: "inbox, notifications, badge", Group: group, Defines: []string{"bar-note"},
			To:    "see from every page that an agent waits",
			When:  "In the bar at the top, once.",
			Write: "Dot is a barNote, and barNote in bar.go fills it. Without anything there is no link. agents.js keeps it up to date.",
			Hears: "A link: “3 need you”.",
			Examples: []example{
				{Name: "At rest", Markup: `{{template "bar-note" .}}`, Data: func(*i18n.Locale) any {
					return barNote{Count: 3, Word: i18n.Msg("needs you|need you // after a number: 3 need you"), URL: "#"}
				}},
			},
		},
		{
			ID: "need", Name: "Something that needs you", Also: "question, permission, approve, allow, answer, review", Group: group, Defines: []string{"need", "run-ask", "line-count"},
			To:    "answer an agent, or look at what it changed",
			When:  "In the inbox, and at the top of what it is about.",
			Not:   "A question of the panel before something that cannot be undone (question).",
			Write: "Dot is a need. One press answers a single question, and Enter sends only what somebody wrote. agents.js sends the form and keeps a draft while the page changes. The page of what it is about leaves On out.",
			Hears: "Who asks and about what, the question, then the answers as buttons.",
			Examples: []example{
				{Name: "A question", Markup: `{{template "need" .}}`, Data: sampleNeed(&prosav1.RunQuestion{Kind: runs.Choice, Choices: []*prosav1.RunChoice{{
					Question: "Where should the backup go?",
					Options:  []*prosav1.RunOption{{Label: "The new bucket", Description: "Keeps the last thirty days"}, {Label: "Both buckets"}},
				}}})},
				{Name: "A permission", Markup: `{{template "need" .}}`, Data: sampleNeed(&prosav1.RunQuestion{
					Kind: runs.Permission, Tool: "Bash", Title: "Run a command", Detail: "npm test -- --watch=false", Rule: "commands that begin with npm test",
				})},
				{Name: "Changes to review", Markup: `{{template "need" .}}`, Data: sampleNeed(nil)},
			},
		},
		{
			ID: "run-settings", Name: "Settings of a run", Also: "composer, model, effort, permissions", Group: group, Defines: []string{"run-settings", "freedoms", "options", "no-enter"},
			To:    "choose where, who and how an agent works",
			When:  "In the form that starts a run. freedoms, how much the agent may do, stands alone too.",
			Write: "Dot is a composer. agents.js draws it again when a choice changes what else can be chosen. options fills a select from a []option. no-enter comes first in a form that only its own buttons send, so that Enter in a field does nothing.",
			Hears: "Each field with its label, then “Access” and three radio buttons with what they mean.",
			Examples: []example{
				{Name: "At rest", Markup: "<form class=\"sheet\">\n  {{template \"no-enter\"}}\n  {{template \"run-settings\" .}}\n</form>", Data: func(l *i18n.Locale) any {
					return newComposer(l, url.Values{}, []*prosav1.Machine{sampleRunner}, nil, nil)
				}},
				{Name: "Access", Markup: `{{template "freedoms" .}}`, Data: func(l *i18n.Locale) any { return freedoms(l, "codex", inCopy, sampleRunner, runs.Edit) }},
			},
		},
	}
}

var sampleRunner = &prosav1.Machine{
	DeviceId: "studio", Name: "studio", Online: true, MaxFreedom: runs.Edit,
	Agents: []*prosav1.MachineAgent{
		{Name: "claude-code", Models: []string{"claude-opus-4-1", "claude-sonnet-4-5"}, Efforts: []string{"low", "medium", "high"}},
		{Name: "codex", Models: []string{"gpt-5"}},
	},
	Folders: []*prosav1.MachineFolder{
		{Path: "/home/marlow/code/storefront", Name: "storefront", Git: true, Remote: "github.com/fernworks/storefront"},
		{Path: "/home/marlow/code/infra", Name: "infra", Git: true, Remote: "github.com/fernworks/infra"},
	},
}

// runs are one of each state that a list tells apart.
func (w sampleWork) runs() []runLine {
	lines := runLines{lang: w.l, fam: w.fam, machines: map[string]*prosav1.Machine{sampleRunner.DeviceId: sampleRunner}}
	var out []runLine
	for i, state := range []string{runs.Waiting, runs.Queued, runs.Failed, runs.Done} {
		start := w.now.Add(-time.Duration(i+1) * 50 * time.Minute)
		run := &prosav1.Run{
			Id: "sample", DeviceId: sampleRunner.DeviceId, Agent: sampleAgents[i], Title: samplePrompts[i], ProjectRemote: sampleProjects[i], State: state,
			CreatedAt: timestamppb.New(start), UpdatedAt: timestamppb.New(start), Seen: i > 2,
		}
		if runs.Ended(state) {
			run.StartedAt, run.FinishedAt, run.CostUsd = run.CreatedAt, timestamppb.New(start.Add(12*time.Minute)), 0.84
		}
		out = append(out, lines.of(run))
	}
	return out
}

// sampleNeed is a run that asks q, or one with changes to look at.
func sampleNeed(q *prosav1.RunQuestion) func(*i18n.Locale) any {
	return month(func(w sampleWork) any {
		run := w.runs()[0].Run
		run.Question = q
		if q == nil {
			run.State, run.Review, run.FilesChanged, run.LinesAdded, run.LinesRemoved = runs.Done, runs.ReviewOpen, 3, 48, 12
		}
		lines := runLines{lang: w.l, fam: w.fam, machines: map[string]*prosav1.Machine{sampleRunner.DeviceId: sampleRunner}}
		return lines.need(lines.of(run))
	})
}
