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
			ID: "board-tile", Name: "Board in a list", Also: "tile, kanban, project", Group: group, Defines: []string{"board-tile", "some-boards"},
			To:    "go to a board",
			When:  "Where boards are listed. some-boards is the last ones with a way to all of them, for other pages.",
			Write: "board-tile takes a boardLine, some-boards a boardStrip or nil. The bar has the cards of each column.",
			Hears: "One link per board, with its name, what needs you and its open cards. The bar is left out.",
			Examples: []example{
				{Name: "At rest", Markup: `{{template "some-boards" .}}`, Data: month(func(w sampleWork) any { return &boardStrip{Boards: []boardLine{w.board()}} })},
				{Name: "No board yet", Markup: `{{template "some-boards" .}}`, Data: always(&boardStrip{})},
			},
		},
		{
			ID: "board-card", Name: "Card", Also: "task, ticket, issue", Group: group, Defines: []string{"board-card", "card-needs"},
			To:    "show a task in a list",
			When:  "In a column of a board. card-needs is the same card in a list of what waits for its owner, with the question to answer.",
			Write: "Both take a cardLine. boards.js moves the cards of a .board.",
			Keys:  [][2]string{{"Enter", "opens the card"}, {"Space", "picks it up and puts it down"}, {"Arrow keys", "move it"}, {"M", "shows the columns"}},
			Hears: "The title as a link, the button that moves it, why it waits, then its agents and comments.",
			Examples: []example{
				{Name: "In a column", Markup: `<ol class="board-cards" style="max-width: 280px">{{template "board-card" .}}</ol>`, Data: month(func(w sampleWork) any { return w.card().cardLine })},
				{Name: "Among what needs you", Markup: `<ol class="run-list">{{template "card-needs" .}}</ol>`, Data: month(func(w sampleWork) any { return w.card().cardLine })},
			},
		},
		{
			ID: "card", Name: "Open card", Also: "task, detail, comments, assign", Group: group,
			Defines: []string{"card", "card-head", "card-wait", "card-words", "card-crew", "card-give", "card-changes", "card-talk", "card-say"},
			To:      "read a task and decide about it",
			When:    "Beside its board, or alone on a phone.",
			Write:   "Dot is a cardPage. Each part of it is drawn again by itself when something changes.",
			Hears:   "The title as a heading, what waits for an answer, who works on it, the changes, then what happened.",
			Examples: []example{
				{Name: "It waits for an answer", Markup: `{{template "card" .}}`, Data: month(func(w sampleWork) any { return w.card() })},
			},
		},
		{
			ID: "run-files", Name: "Changed files", Also: "diff, patch, review", Group: group, Defines: []string{"run-files"},
			To:    "show what an agent changed",
			When:  "On a run and on a card, above or below the decision about the changes.",
			Write: "Dot is a []changeView. Lines have a number and a sign, so color is never alone.",
			Keys:  [][2]string{{"Enter or Space", "folds or opens a file"}},
			Hears: "Each file with its lines added and removed, then a table of the lines.",
			Examples: []example{
				{Name: "At rest", Markup: `{{template "run-files" .}}`, Data: func(l *i18n.Locale) any { return newChangeViews(l, sampleChanges, false) }},
			},
		},
		{
			ID: "crew", Name: "Agents that people make", Also: "bot, persona, roster", Group: group, Defines: []string{"agents-tabs", "crew-starters", "crew-how", "crew_how"},
			To:    "make an agent",
			When:  "On the pages below Agents.",
			Write: "agents-tabs takes a []choice, crew-starters a []starterView and crew-how a crewHow. HTMX draws crew-how again when the agent it runs on changes.",
			Hears: "Links with names and what each is for. The settings are fields with labels, then three radio buttons.",
			Examples: []example{
				{Name: "The pages", Markup: `{{template "agents-tabs" .}}`, Data: func(l *i18n.Locale) any { return agentsTabs(l, "crew") }},
				{Name: "To begin with", Markup: `{{template "crew-starters" .}}`, Data: func(l *i18n.Locale) any { return starterViews(l) }},
				{Name: "What it runs on", Markup: `{{template "crew-how" .}}`, Data: func(l *i18n.Locale) any {
					return newCrewHow(l, []*prosav1.Machine{sampleRunner}, &prosav1.Agent{RunsOn: "claude-code", Freedom: runs.Edit}, "")
				}},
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
					return newTheirs(l, 3, "robin@example.com", "panel", l.T("Instructions"), "Read the card first, then every change.")
				}},
			},
		},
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
	return boardLines{lang: w.l, fam: w.fam, machines: map[string]*prosav1.Machine{sampleRunner.DeviceId: sampleRunner}}.of(sampleBoard)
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
			Limits: &prosav1.CardLimits{Freedom: runs.Edit, MaxUsd: 5, MaxTurns: 20}, WaitsFor: boards.WaitsQuestion, WaitsText: question.Title, WaitsAgent: builder.Name,
			Agents: []*prosav1.CardAgent{
				{AgentId: builder.Id, Name: builder.Name, Face: builder.Face, RunsOn: builder.RunsOn, Starts: boards.StartsNow, RunId: "sample", State: runs.Waiting, Question: question, CostUsd: 0.84, Turns: 1},
				{AgentId: reviewer.Id, Name: reviewer.Name, Face: reviewer.Face, RunsOn: reviewer.RunsOn, Starts: boards.StartsAfter, Waits: true},
			},
		},
		Notes: []*prosav1.CardNote{
			{Id: 1, Kind: "made", By: person, CreatedAt: ago(90)},
			{Id: 2, Kind: "comment", By: person, Body: "Keep the order that the pictures have now.", CreatedAt: ago(40)},
			{Id: 3, Kind: "started", By: person, Names: []string{builder.Name, reviewer.Name}, CreatedAt: ago(12)},
		},
	}, []*prosav1.Agent{builder, reviewer}, sampleRunner)
	page.Board = w.board()
	page.Land = page.Board.Land
	return page
}
