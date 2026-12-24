package panel

import (
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/boards"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/runs"
)

func galleryBoards() []part {
	const group = "Boards"
	return []part{
		{
			ID: "board-card", Name: "Card", Also: "task, ticket, issue, kanban", Group: group, Defines: []string{"board-card"},
			To:    "show a task on a board",
			When:  "In a column of a board.",
			Write: "Dot is a cardLine. It has one line for what the card needs or who works on it. boards.js moves the cards of a .board.",
			Keys:  [][2]string{{"Enter", "opens the card"}, {"Space", "picks it up and puts it down"}, {"Arrow keys", "move it"}},
			Hears: "The title as a link, what it needs as a link, then a button with those who are assigned.",
			Examples: []example{
				{Name: "It waits for an answer", Markup: `<ol class="board-cards" style="max-width: 280px">{{template "board-card" .}}</ol>`, Data: month(func(w sampleWork) any { return w.card().cardLine })},
				{Name: "Nobody has it", Markup: `<ol class="board-cards" style="max-width: 280px">{{template "board-card" .}}</ol>`, Data: func(l *i18n.Locale) any {
					return newCardLine(l, "", &prosav1.Card{BoardId: sampleBoard.Id, Number: 13, Title: samplePrompts[1], Column: boards.Todo, Comments: 2}, sampleBoard, nil)
				}},
			},
		},
		{
			ID: "card", Name: "Open card", Also: "task, detail, comments, assign", Group: group,
			Defines: []string{"card", "card-head", "card-status", "card-facts", "card-talk", "card-say"},
			To:      "read a task and decide about it",
			When:    "Over its board, or alone on a phone.",
			Write:   "Dot is a cardPage. Each part of it is drawn again by itself when something changes.",
			Hears:   "The title as a heading, what waits for an answer, the changes, what happened and a field to write, then who works on it.",
			Examples: []example{
				{Name: "It waits for an answer", Markup: `{{template "card" .}}`, Data: month(func(w sampleWork) any { return w.card() })},
			},
		},
		{
			ID: "changes", Name: "Changes to decide about", Also: "diff, patch, review, merge", Group: group, Defines: []string{"changes", "run-files"},
			To:    "show what agents changed, and take it or leave it",
			When:  "On a run and on a card.",
			Write: "Dot is a changesView. Can shows the buttons, otherwise Settled says what became of the changes. Lines have a number and a sign, so color is never alone.",
			Keys:  [][2]string{{"Enter or Space", "folds or opens a file"}},
			Hears: "How many files and lines, each file with a table of its lines, then the buttons. The first one names the branch.",
			Examples: []example{
				{Name: "To decide", Markup: `{{template "changes" .}}`, Data: sampleDecision(true)},
				{Name: "Decided", Markup: `{{template "changes" .}}`, Data: sampleDecision(false)},
			},
		},
		{
			ID: "crew", Name: "Agents that people make", Also: "bot, persona, roster", Group: group, Defines: []string{"crew-starters", "crew-who", "crew-how", "crew_how", "work-word"},
			To:    "make an agent, and say what it does",
			When:  "On the pages of agents.",
			Write: "crew-starters takes a []starterView, crew-who an agentForm, crew-how a crewHow and work-word a workLine. HTMX draws crew-how again when the program changes.",
			Hears: "Links with names and what each is for. The settings are fields with labels, then three radio buttons.",
			Examples: []example{
				{Name: "To begin with", Markup: `{{template "crew-starters" .}}`, Data: func(l *i18n.Locale) any { return starterViews(l, "reviewer") }},
				{Name: "Face, name and role", Markup: `<form class="crew-form">{{template "crew-who" .}}</form>`, Data: func(l *i18n.Locale) any {
					a := starterAgent(l, "reviewer")
					a.RunsOn = "claude-code"
					return newAgentForm(l, a, crewHow{RunsOn: a.RunsOn}, nil)
				}},
				{Name: "What it runs on", Markup: `{{template "crew-how" .}}`, Data: func(l *i18n.Locale) any {
					return newCrewHow(l, []*prosav1.Machine{sampleRunner}, &prosav1.Agent{RunsOn: "claude-code", Freedom: runs.Edit}, "")
				}},
				{Name: "At work", Markup: `{{template "work-word" .}}`, Data: func(l *i18n.Locale) any {
					return workLine{Busy: true, Word: l.T("Working for {time} // an agent", "time", l.Length(4*time.Minute))}
				}},
			},
		},
		{
			ID: "switch", Name: "Switch", Also: "toggle, on, off", Group: group,
			To:    "turn one thing on or off at once",
			When:  "Where the change holds as soon as it is pressed, such as the skills of an agent.",
			Not:   "A field of a form with a Save button (checkbox).",
			Write: "A checkbox with role=switch and .switch in a form with data-send and data-now. When it cannot be saved it goes back, and a message says why.",
			Keys:  [][2]string{{"Space", "turns it on or off"}},
			Hears: "Its name, “switch”, and on or off. After it is saved, that too.",
			Examples: []example{
				{Name: "On and off", Markup: `<div class="btn-row"><input class="switch" type="checkbox" role="switch" aria-label="small-steps" checked> <input class="switch" type="checkbox" role="switch" aria-label="release-notes"></div>`},
			},
		},
		{
			ID: "crew-theirs", Name: "Saved by somebody else", Also: "conflict, version", Group: group, Defines: []string{"crew-theirs"},
			To:    "say that a form is behind",
			When:  "Above a form, when somebody else saved the same thing in the meantime.",
			Write: "Dot is a theirs, from newTheirs. The form keeps what was written.",
			Hears: "An alert with who saved what, then a button that shows their text.",
			Examples: []example{
				{Name: "At rest", Markup: `{{template "crew-theirs" .}}`, Data: func(l *i18n.Locale) any {
					return newTheirs(l, 3, "robin@example.com", "panel", l.T("Instructions // of a skill or an agent"), "Read the card first, then every change.")
				}},
			},
		},
	}
}

func sampleDecision(can bool) func(*i18n.Locale) any {
	return func(l *i18n.Locale) any {
		out := &changesView{URL: "#", Title: filesChanged(l, 2), Lines: lineCount{2, 1}, Files: newChangeViews(l, sampleChanges, true), Where: "storefront", Onto: "main", Can: can}
		if out.Agents, out.Done, out.Faces = l.T("Builder"), 1, faceOf("bee/2", "claude-code"); !can {
			out.Agents, out.Settled = "", l.T("Merged. These changes are in your project.")
		}
		return out
	}
}

var sampleBoard = &prosav1.Board{
	Id: "storefront", Name: "Storefront", DeviceId: sampleRunner.DeviceId, Folder: sampleRunner.Folders[0].Path, Remote: sampleProjects[0],
	Counts: []int32{4, 3, 1, 1, 9}, Working: 1, NeedsYou: 1,
}

var sampleChanges = []*prosav1.RunChange{
	{Path: "shop/gallery.js", Kind: "changed", Added: 2, Removed: 1, Patch: "@@ -12,3 +12,4 @@ function show(picture) {\n   const next = pictures[at];\n-  next.click();\n+  next.focus();\n+  say(next.alt);\n   return next;\n"},
	{Path: "shop/gallery.png", Kind: "added", LeftOut: "binary"},
}

func (w sampleWork) board() boardLine {
	return boardLine{Board: sampleBoard, URL: boardURL(sampleBoard.Id), Land: w.fam.land(boardPlace(sampleBoard))}
}

// card has an agent that asks and one that waits for it.
func (w sampleWork) card() *cardPage {
	ago := func(minutes int) *timestamppb.Timestamp {
		return timestamppb.New(w.now.Add(-time.Duration(minutes) * time.Minute))
	}
	builder, reviewer := starterAgent(w.l, "builder"), starterAgent(w.l, "reviewer")
	builder.Id, builder.RunsOn, reviewer.Id, reviewer.RunsOn = "builder", "claude-code", "reviewer", "codex"
	person := &prosav1.Author{Kind: "person", Name: "marlow@example.com"}
	question := &prosav1.RunQuestion{Id: "1", Kind: runs.Permission, Tool: "Bash", Title: "Run a command", Detail: "npm test -- --watch=false"}
	page := newCardPage(w.l, "", &prosav1.GetCardResponse{
		Board: sampleBoard, Changes: sampleChanges,
		Card: &prosav1.Card{
			BoardId: sampleBoard.Id, BoardName: sampleBoard.Name, Number: 12, Title: samplePrompts[0], Body: "The arrow keys should move through the pictures.", Column: boards.Blocked,
			MadeBy: person, CreatedAt: ago(90), UpdatedAt: ago(2), Comments: 1, SpentUsd: 0.84, Turns: 1, FilesChanged: 2, LinesAdded: 2, LinesRemoved: 1, Review: runs.ReviewOpen,
			Limits: &prosav1.CardLimits{Freedom: runs.Edit, MaxUsd: 5, MaxTurns: 20}, WaitsFor: boards.WaitsQuestion, WaitsText: question.Title, WaitsAgent: builder.Name, WaitsAgentId: builder.Id,
			Agents: []*prosav1.CardAgent{
				{AgentId: builder.Id, Name: builder.Name, Face: builder.Face, RunsOn: builder.RunsOn, Starts: boards.StartsNow, RunId: "sample", State: runs.Waiting, Question: question, CostUsd: 0.84, Turns: 1},
				{AgentId: reviewer.Id, Name: reviewer.Name, Face: reviewer.Face, RunsOn: reviewer.RunsOn, Starts: boards.StartsAfter, Waits: true},
			},
		},
		Notes: []*prosav1.CardNote{
			{Id: 1, Kind: "made", By: person, CreatedAt: ago(90)},
			{Id: 2, Kind: "comment", By: person, Body: "Keep the order that the pictures have now.", CreatedAt: ago(40)},
			{Id: 3, Kind: "started", By: person, Names: []string{builder.Name, reviewer.Name}, CreatedAt: ago(12)},
			{Id: 4, Kind: "asked", By: person, Names: []string{builder.Name}, CreatedAt: ago(8), Answers: []string{"Start again"}, Question: &prosav1.RunQuestion{
				Kind: runs.Choice, Choices: []*prosav1.RunChoice{{Question: "What happens after the last picture?"}},
			}},
		},
	}, []*prosav1.Agent{builder, reviewer}, sampleRunner, "marlow@example.com")
	page.Board = w.board()
	return page
}
