package panel

import (
	"strings"

	"github.com/c3-oss/prosa/internal/i18n"
)

const longTitle = "Make the product page usable with a keyboard, then check every step of the payment with a screen reader and write down what it says"

func galleryContent() []part {
	const page, list = "Page", "Lists and figures"
	return []part{
		{
			ID: "page-head", Name: "Page head", Also: "title, header", Group: page,
			To:    "say what a page is about",
			When:  "At the top of every page: one h1 that is a sentence or a name, the main action of the page at its end, then the filter row or the tabs.",
			Not:   "A part of a page (sheet head).",
			Write: "Give the title room for two lines. A .head-line puts something small on the same line, and .head-action at its end. A .head-note is one short line, only where the title does not say it.",
			Hears: "“Heading level 1”. The skip link lands just before it.",
			Examples: []example{
				{Name: "A title", Markup: `<header class="head"><h1>{{t "Settings"}}</h1></header>`},
				{Name: "With its main action", Markup: `<header class="head">
  <div class="head-line"><h1>{{t "App tokens"}}</h1><a class="btn btn-primary head-action" href="#" data-dialog>{{template "i-plus"}}{{t "New token"}}</a></div>
  <p class="head-note">{{t "Let another program read your analytics. A token cannot change anything."}}</p>
</header>`},
				{Name: "The page of one thing, with tabs", Markup: `<header class="head">
  <div class="head-line">{{avatar "person" .Name "is-large"}}<h1>{{.Name}}</h1><a class="btn head-action" href="#">{{template "i-pencil"}}{{t "Rename"}}</a>{{template "row-menu" .Menu}}</div>
  {{template "tabs" (list .Name .Views)}}
</header>`, Data: func(l *i18n.Locale) any {
					return data{"Name": "Marlow Reyes", "Menu": sampleMenu(l, "Marlow Reyes"), "Views": sampleChoices(l, "Overview", "Sessions", "Activity")}
				}},
				{Name: "With a choice beside it", Markup: `<header class="head">
  <div class="head-line"><h1>{{n .Count "{n} session|{n} sessions"}}</h1>{{template "choices" (list (t "Show the work as") .Views)}}</div>
</header>`, Data: func(l *i18n.Locale) any {
					return data{"Count": 227, "Views": sampleChoices(l, "Log // the list of days", "Calendar")}
				}},
				{Name: "The names of the layouts", Note: "stack puts sheets one under the other, pair side by side, pair-wide-left with more room on the left. with-aside keeps short lists on the right, in an .aside.", Markup: `<div class="stack">
  <div class="pair pair-wide-left"><section class="sheet">{{template "sheet-head" (list (t "Projects"))}}</section><section class="sheet">{{template "sheet-head" (list (t "Models"))}}</section></div>
  <div class="with-aside"><section class="sheet">{{template "sheet-head" (list (t "Activity"))}}</section><aside class="aside"><section><h2>{{t "Tools"}}</h2><p class="note">{{t "No tool calls recorded."}}</p></section></aside></div>
</div>`},
				{Name: "One sheet where two would stand", Markup: `<div class="pair is-alone"><section class="sheet">{{template "sheet-head" (list (t "Projects"))}}</section></div>`},
			},
		},
		{
			ID: "sheet", Name: "Sheet", Also: "card, box, surface, panel", Group: page, Defines: []string{"sheet-head"},
			To:    "hold a chart, a table or a list",
			When:  "Around everything that is not a title or a control. Its head says what it shows and what that counts.",
			Not:   "A sheet inside a sheet. A card that is pressed as a whole.",
			Write: "sheet-head takes (list title note). A sheet sets the colors of the controls on it.",
			Hears: "“Heading level 3”, then the note.",
			Examples: []example{
				{Name: "With its head", Markup: `<section class="sheet">{{template "sheet-head" (list (t "Latest sessions") (t "Without subagents."))}}{{template "sessions-list" .}}</section>`, Data: month(func(w sampleWork) any { return w.lines(2, false) })},
				{Name: "Empty", Markup: `<p class="sheet empty">{{t "No sessions from this device in this window."}}</p>`},
			},
		},
		{
			ID: "empty", Name: "Empty", Also: "empty state, no results", Group: page, Defines: []string{"nothing", "none-started"},
			To:    "say why there is nothing, and what to do next",
			When:  "Whenever a list, a sheet or a page has nothing to show. A page always offers the next step.",
			Not:   "Something that did not load (notice).",
			Write: "nothing takes (list sentence pageFilters) and offers to clear the filters only when some are on. none-started is for a window in which only earlier sessions ran.",
			Hears: "The sentence and its link.",
			Examples: []example{
				{Name: "A page without filters", Markup: `{{template "nothing" (list (t "No projects match.") .)}}`, Data: always(pageFilters{})},
				{Name: "A page with filters on", Markup: `{{template "nothing" (list (t "No projects match.") .)}}`, Data: always(pageFilters{Active: []activeFilter{{Label: "Agent", Value: "Codex"}}, Clear: "#"})},
				{Name: "Only earlier sessions ran", Markup: `{{template "none-started" (t "No session started here in this window.")}}`},
				{Name: "A small part of a page", Markup: `<p class="empty">{{t "Nothing in this window."}}</p>`},
				{Name: "A note under a list", Note: "Says how to read what is above it.", Markup: `<p class="note">{{t "No tool calls recorded."}}</p>`},
			},
		},
		{
			ID: "connect", Name: "Connect a computer", Also: "onboarding, first steps, install", Group: page, Defines: []string{"connect"},
			To:    "start sending sessions",
			When:  "On a page that is empty because the person has no device yet.",
			Not:   "A page that is empty because of its filters (empty).",
			Write: "Build it with Panel.connect, which gives nothing once there is a device.",
			Hears: "Its title, then the steps as a numbered list.",
			Examples: []example{
				{Name: "At rest", Markup: `{{template "connect" .}}`, Data: always(connecting{Command: "prosa setup --server https://prosa.example.com", Known: true})},
				{Name: "With several organizations", Markup: `{{template "connect" .}}`, Data: always(connecting{Command: "prosa login --server https://prosa.example.com", Known: true, Here: "Harborline"})},
			},
		},
		{
			ID: "notice", Name: "Notice", Also: "alert, message, error, warning, toast, banner", Group: page, Defines: []string{"reason", "went-wrong"}, Scripted: []string{"failure"},
			To:    "say how something ended",
			When:  "After an action, or where a part did not load. It says what happened and what to do. What a program answered is folded below it.",
			Not:   "Advice that is always there (note), or a problem with one field (text field).",
			Write: "role=\"status\" for good news, role=\"alert\" for bad. reason takes the text that the server answered. When a part of a page does not load, feedback.js shows its own notice with Try again.",
			Hears: "The text at once, because of its role.",
			Examples: []example{
				{Name: "It worked", Markup: `<p class="notice" role="status">{{t "Device updated."}}</p>`},
				{Name: "It will not for much longer", Markup: `<p class="notice is-warn" role="status">{{t "The storage is almost full"}}. <a href="#">{{t "See Storage"}}</a></p>`},
				{Name: "It did not", Markup: `<p class="notice is-bad" role="alert">{{t "Your preferences did not load."}} <a href="#">{{t "Try again"}}</a></p>`},
				{Name: "In a form", Note: "Between the title and the first field. Empty when nothing went wrong.", Markup: `{{template "went-wrong" .}}`, Data: func(l *i18n.Locale) any {
					return trouble{Text: l.T("The token was not created. Try again."), Reason: "rpc error: code = Unavailable desc = connection refused"}
				}},
				{Name: "With what the server answered", Markup: `<div class="notice is-bad" role="alert"><p>{{t "The app tokens did not load."}} <a href="#">{{t "Try again"}}</a></p>{{template "reason" .}}</div>`, Data: always("rpc error: code = Unavailable desc = connection refused")},
			},
		},
		{
			ID: "tag", Name: "Tag", Also: "badge, label, pill", Group: page, Small: true,
			To:    "mark a kind, a count or a state",
			When:  "Beside a name, one or two words. kindBadge draws the kinds of a session with their explanation in a balloon.",
			Not:   "Something to press (chip or button).",
			Hears: "Its words, as part of the sentence it stands in.",
			Examples: []example{
				{Name: "A kind", Markup: `{{kindBadge "goal"}}`},
				{Name: "Something is wrong", Markup: `<span class="tag is-bad">{{t "Revoked // a token or a device"}}</span>`},
				{Name: "A count that is new", Markup: `<span class="tag is-on">3</span>`},
				{Name: "The four kinds", Markup: `{{range .}}{{kindBadge .}} {{end}}`, Data: always([]string{"goal", "workflow", "ralph", "orch"})},
			},
		},
		{
			ID: "facts", Name: "Facts", Also: "description list, details, metadata", Group: page,
			To:    "list what is known about one thing",
			When:  "For names and values that are read and not compared: a device, a session, a request.",
			Not:   "Numbers that matter (figures), or the same facts about several things (table).",
			Hears: "Each name with its value, as a description list.",
			Examples: []example{
				{Name: "At rest", Markup: factsList, Data: always(data{"Host": "marlow-laptop", "ID": "0d4c7c1e-5b0f"})},
				{Name: "Very long text", Note: "Values break anywhere, so nothing is cut.", Markup: factsList, Data: always(data{"Host": strings.Repeat("the-machine-under-the-desk.", 5), "ID": strings.Repeat("0d4c7c1e-5b0f-", 9)})},
			},
		},
		{
			ID: "figures", Name: "Figures", Also: "stats, metrics, numbers, KPI", Group: list, Defines: []string{"figures", "figure-choices", "delta"},
			To:    "show the numbers that matter",
			When:  "Up to four per row, under the filter row. As figure-choices, pressing one redraws the page by it.",
			Not:   "More than eight numbers (table), or a number that needs its history (chart).",
			Write: "figures takes a []figure. (figure label value note) builds one inside a template. A figure without a value is left out.",
			Hears: "Each name, its value, the change and the note. As choices they are links, and “current” on the one that is on.",
			Examples: []example{
				{Name: "To read", Markup: `{{template "figures" .}}`, Data: month(func(w sampleWork) any { return w.figures(false) })},
				{Name: "To choose by", Markup: `{{template "figure-choices" .}}`, Data: month(func(w sampleWork) any { return w.figures(true) })},
				{Name: "To choose by, pointed at", Markup: `{{template "figure-choices" .}}`, Data: month(func(w sampleWork) any { return w.figures(true) }), Pose: "hover a:nth-child(2)"},
				{Name: "One figure", Markup: `{{template "figures" .}}`, Data: month(func(w sampleWork) any { return w.figures(false)[:1] })},
			},
		},
		{
			ID: "bars", Name: "Bars", Also: "bar chart, progress, ranking", Group: list, Defines: []string{"bars", "bar-row"},
			To:    "rank names by one number",
			When:  "For up to about ten names in order of size. .strip is one bar cut into its parts.",
			Not:   "Change over time (chart), or more than two numbers per name (table).",
			Write: "Dot is a []barRow, with Percent of the largest. A longer list is <ul class=\"bars\" data-more=\"8\"> around bar-row. .is-danger colors bars of something bad.",
			Hears: "A list with each name and its number. The bar itself is not read.",
			Examples: []example{
				{Name: "At rest", Markup: `{{template "bars" .}}`, Data: month(func(w sampleWork) any { return w.bars() })},
				{Name: "With a second number", Markup: `{{template "bars" .}}`, Data: func(l *i18n.Locale) any {
					return []barRow{{Name: "exec_command", Value: l.Int(1240), Rate: l.Share(3, 100), Percent: 100}, {Name: "apply_patch", Value: l.Int(310), Rate: l.Share(12, 100), Percent: 25}}
				}},
				{Name: "Something bad", Markup: `<div class="is-danger">{{template "bars" .}}</div>`, Data: always([]barRow{{Name: "exit 1", Value: "12", Percent: 100}, {Name: "timeout", Value: "3", Percent: 25}})},
				{Name: "Very many", Note: "The rest waits behind a button.", Markup: `<ul class="bars" data-more="5">{{range .}}{{template "bar-row" .}}{{end}}</ul>`, Data: func(l *i18n.Locale) any {
					var out []barRow
					for i := range 24 {
						out = append(out, barRow{Name: "internal/shop/part-" + l.Int(int64(i+1)), Value: l.Int(int64(90 - 3*i)), Percent: 100 - float64(i)*3.3})
					}
					return out
				}},
				{Name: "One bar in parts", Markup: `<div class="strip" role="img" aria-label="{{range .}}{{.Title}}. {{end}}">{{range .}}<span class="{{.Land}}" style="flex-grow: {{.Percent}}" data-tip aria-label="{{.Title}}"></span>{{end}}</div>`, Data: month(func(w sampleWork) any { return w.day().Bars })},
			},
			Scripted: []string{"show-more"},
		},
		{
			ID: "table", Name: "Table", Also: "grid, columns, sort", Group: list, Scripted: []string{"th-sort"},
			To:    "compare several numbers per name",
			When:  "For rows with the same three or more columns.",
			Not:   "Sessions and projects, which have lists of their own.",
			Write: "Numbers have class n. data-sort lets the names of the columns sort it, by data-worth where the text does not. A wide table stands in a .table-scroll. A bar and its number share a .bar-cell.",
			Keys:  [][2]string{{"Enter or Space", "on the name of a column sorts by it, and again turns the order"}},
			Hears: "A table with its heads, and “sorted descending” on the column it goes by.",
			Examples: []example{
				{Name: "To sort", Markup: `<div class="sheet table-scroll"><table class="table" data-sort>
  <thead><tr><th>{{t "Project"}}</th><th>{{t "Tokens"}}</th><th class="n">{{t "Sessions"}}</th><th class="n">{{t "Spend"}}</th></tr></thead>
  <tbody>{{range .}}<tr><th><span class="swatch {{.Land}}"></span>{{.Name}}</th><td class="bar-cell" data-worth="{{.Percent}}"><i class="bar" style="width: {{.Percent}}%"></i><span>{{.Tokens}}</span></td><td class="n">{{.Sessions}}</td><td class="n">{{.Spend}}</td></tr>{{end}}</tbody>
</table></div>`, Data: month(func(w sampleWork) any { return w.projects() })},
			},
		},
		{
			ID: "sessions", Name: "List of sessions", Also: "feed, history, rows", Group: list, Defines: []string{"sessions-list", "dated-sessions", "session-line", "session-cells"},
			To:    "list sessions",
			When:  "Everywhere sessions are listed, so that they have the same columns. dated-sessions adds the date and the project, for lists that mix them.",
			Not:   "Anything that is not a session.",
			Write: "Build the rows with newSessionLine, and inPlace for the dated ones. session-cells are the cells alone, for a row that is another element. The columns fold by the width of the list, not of the window.",
			Keys:  [][2]string{{"Enter", "opens the session"}},
			Hears: "One link per session, with its time, title, agent, length, tokens and spend.",
			Examples: []example{
				{Name: "Of one day and project", Markup: `<div class="sheet">{{template "sessions-list" .}}</div>`, Data: month(func(w sampleWork) any { return w.lines(4, false) })},
				{Name: "Mixed", Markup: `<div class="sheet">{{template "dated-sessions" .}}</div>`, Data: month(func(w sampleWork) any { return w.lines(5, true) })},
				{Name: "Pointed at", Markup: `<div class="sheet">{{template "sessions-list" .}}</div>`, Data: month(func(w sampleWork) any { return w.lines(1, false) }), Pose: "hover .line"},
				{Name: "Very long text", Markup: `<div class="sheet">{{template "sessions-list" .}}</div>`, Data: month(func(w sampleWork) any {
					out := w.lines(1, false)
					out[0].Title = longTitle
					return out
				})},
				{Name: "Of several people", Note: "Each has its person. One of whom only figures are seen says so in place of its title, and does not open.", Markup: `<div class="sheet">{{template "sessions-list" .}}</div>`, Data: month(func(w sampleWork) any {
					out := w.lines(3, false)
					out[0].Person, out[1].Person, out[2].Person = w.l.T(ownName), "Ines Duarte", "Kenji Watanabe"
					out[2].Hidden, out[2].Title, out[2].Plain, out[2].Kinds = true, w.l.T("Usage only"), false, nil
					return out
				})},
				{Name: "In a narrow place", Note: "The title takes two lines, and the rest goes below.", Markup: `<div class="sheet" style="max-width: 360px">{{template "sessions-list" .}}</div>`, Data: month(func(w sampleWork) any { return w.lines(3, false) })},
			},
		},
		{
			ID: "day", Name: "Day", Also: "timeline, log", Group: list,
			To:    "tell what was done on a day",
			When:  "On Home and on the page of a project: the name of the day, its figures and its sessions.",
			Hears: "The day as a heading, its figures, then the list.",
			Write: "An entry of <ol class=\"days\">. The link after a list says how many sessions are left, in a .day-rest.",
			Examples: []example{
				{Name: "At rest", Markup: `<ol class="days"><li class="day">
  <header class="day-head">
    <h2><a href="{{.URL}}">{{.Label}}</a> <span>{{.Full}}</span></h2>
    <p class="day-figures">{{range .Figures}}<span><b>{{.Value}}</b> {{.Unit}}</span>{{end}}</p>
  </header>
  {{template "sessions-list" (index .Places 0).Works}}
  <p class="day-rest"><a href="{{.URL}}">{{n 4 "{n} more|{n} more"}}</a></p>
</li></ol>
<p class="days-more"><a class="btn" href="#">{{t "Show earlier days"}}</a></p>`, Data: month(func(w sampleWork) any { return w.day() })},
			},
		},
		{
			ID: "projects", Name: "List of projects", Also: "rows", Group: list, Defines: []string{"projects-list", "project-head", "project-sorts", "project-row", "repo", "sort-arrow", "icon-github", "icon-gitlab"},
			To:    "list projects",
			When:  "Everywhere projects are listed with their figures. project-sorts is a head whose names sort the list.",
			Not:   "A few names to go to (plate or side list).",
			Write: "projects-list goes by sessions. A list by another measure has its own .project-list with role=\"table\" and a name, and data-by says which figure is set strong.",
			Keys:  [][2]string{{"Enter", "on the name opens the project, on the number of sessions its sessions"}},
			Hears: "A table with its heads, and each project as a row that begins with its name.",
			Examples: []example{
				{Name: "At rest", Markup: `{{template "projects-list" .}}`, Data: month(func(w sampleWork) any { return w.projects() })},
				{Name: "One item, by hours", Markup: `<div class="project-list" data-by="hours" role="table" aria-label="{{t "Projects"}}">{{template "project-head"}}{{range .}}{{template "project-row" .}}{{end}}</div>`, Data: month(func(w sampleWork) any { return w.projects()[:1] })},
				{Name: "A head that sorts", Markup: sortHead, Data: month(func(w sampleWork) any { return projectHeads(w.l, projectSorts(w.l, nil, ""), w.figures(true), true) })},
				{Name: "Sorted by name", Markup: sortHead, Data: month(func(w sampleWork) any {
					return projectHeads(w.l, projectSorts(w.l, nil, "name"), w.figures(true), false)
				})},
			},
		},
		{
			ID: "side-list", Name: "Side list", Also: "master and detail, sidebar", Group: list, Defines: []string{"side-item"},
			To:    "pick one of many things and see it beside the list",
			When:  "Beside the content, for profiles, devices or projects. .is-quiet sets those apart that were not used.",
			Not:   "Views of the same thing (tabs).",
			Write: "Dot is a sideItem. Mark is the logo of an agent, Land the color of a project, Note a second line.",
			Hears: "A list of links with name and number, and “current” on the open one.",
			Examples: []example{
				{Name: "At rest", Markup: `<ul class="side-list" style="max-width: 300px">{{range .}}{{template "side-item" .}}{{end}}</ul>`, Data: month(func(w sampleWork) any { return w.index() })},
				{Name: "With a logo and a second line", Markup: `<ul class="side-list" style="max-width: 300px">{{range .}}{{template "side-item" .}}{{end}}</ul>`, Data: func(l *i18n.Locale) any {
					return []sideItem{
						{Mark: agentMark("claude-code"), Name: "Claude Code", Note: "default", Value: l.Int(58), Current: true, URL: "#"},
						{Mark: agentMark("codex"), Name: "Codex", Note: strings.Repeat("a-very-long-profile-", 4), Value: l.Int(12), URL: "#"},
					}
				}},
				{Name: "Set apart", Markup: `<ul class="side-list is-quiet" style="max-width: 300px">{{range .}}{{template "side-item" .}}{{end}}</ul>`, Data: always([]sideItem{{Mark: agentMark("gemini"), Name: "Gemini", Value: "0", URL: "#"}})},
			},
		},
	}
}

const factsList = `<dl class="facts"><dt>{{t "Hostname"}}</dt><dd>{{.Host}}</dd><dt>{{t "Device ID"}}</dt><dd class="mono">{{.ID}}</dd></dl>`

const sortHead = `<div class="project-list" role="table" aria-label="{{t "Projects"}}">{{template "project-sorts" .}}</div>`
