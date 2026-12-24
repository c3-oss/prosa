package panel

import "github.com/c3-oss/prosa/internal/i18n"

const nameForm = `<section class="form">
  <h1>{{t "New token"}}</h1>
  <p>{{t "Let another program read your analytics. A token cannot change anything."}}</p>
  <form method="post" action="#">
    {{template "form-field" .}}
    <div class="btn-row"><button class="btn btn-primary" type="submit">{{t "Create token"}}</button><a class="btn btn-quiet" href="#" data-close>{{t "Cancel"}}</a></div>
  </form>
</section>`

const thingsTable = `<div class="sheet things">
  <table>
    <thead><tr><th>{{t "Name"}}</th><th>{{t "Sessions"}}</th><th>{{t "Last used"}}</th><th><span class="sr-only">{{t "Actions"}}</span></th></tr></thead>
    <tbody>{{range .}}<tr>
      <th scope="row">{{template "thing" .Row}}</th>
      <td data-name="{{t "Sessions"}}">{{.Sessions}}</td>
      <td data-name="{{t "Last used"}}">{{.Used}}</td>
      <td class="things-end">{{template "row-menu" .Menu}}</td>
    </tr>{{end}}</tbody>
  </table>
</div>`

func galleryThings() []part {
	const forms, things = "Forms", "People and things"
	return []part{
		{
			ID: "form", Name: "Form in a dialog", Also: "modal, create, new, edit, rename, invite", Group: forms,
			To:       "make or change one thing",
			When:     "For a few fields. A button on the page says what it makes and leads to the form. With its data-dialog the form comes over the page. Without scripts, and in a new tab, it is a page.",
			Not:      "A yes or no (question). A form that is always open inside a list.",
			Write:    "The page of the form holds one .form with the title first. dialog.js fetches it, sends its form, and follows a redirect. An answer with a .form in it takes the place of the last one, so what went wrong has to be inside, which is how problems, a next step and a text to copy once arrive. Answer 422 with what was typed when a value is wrong. data-close closes it, and data-after is where to go then. is-wide gives it more room.",
			Keys:     [][2]string{{"Tab", "stays inside the dialog"}, {"Enter", "sends the form"}, {"Esc", "closes it, and the focus is back on the button"}},
			Hears:    "“Dialog” and its title, then the field with the focus.",
			Defines:  []string{},
			Scripted: []string{"form-dialog"},
			Examples: []example{
				{Name: "The button that opens it", Markup: `<a class="btn btn-primary" href="#" data-dialog>{{template "i-plus"}}{{t "New token"}}</a>`},
				{Name: "The form", Markup: nameForm, Data: sampleField("", "")},
				{Name: "In its dialog", Bare: true, Held: true, Markup: `<dialog class="pop form-dialog" open>` + nameForm + `</dialog>`, Data: sampleField("", "")},
				{Name: "The server refuses it", Note: "What was typed stays.", Markup: nameForm, Data: sampleField("w", "Give the token a name.")},
				{Name: "The answer comes in its place", Markup: `<section class="form" data-after="#">
  <h1>{{t "Copy your new token"}}</h1>
  <p>{{t "It is not shown again."}}</p>
  {{template "copy" .}}
  <div class="btn-row"><a class="btn btn-primary" href="#" data-close>{{t "Done"}}</a></div>
</section>`, Data: always("prosa_app_4f0c9d1e7ab25836")},
				{Name: "Wide", Markup: `<section class="form is-wide">
  <h1>{{t "Settings"}}</h1>
  {{template "stages" (list (t "Settings") .)}}
</section>`, Data: sampleStages(1)},
			},
		},
		{
			ID: "form-field", Name: "Field of a form", Also: "input, select, label, hint, server error", Group: forms, Defines: []string{"form-field", "field-attrs"},
			To:    "ask for a value that the server checks",
			When:  "In every form that can come back with a problem. It ties the hint and the problem to the field.",
			Not:   "A row of filters (filter row).",
			Write: "Dot is a formField. Choices make it a dropdown, Kind is the type of the input or \"long\". Fields are required unless Optional.",
			Hears: "The label, the hint, and “invalid” with the problem.",
			Examples: []example{
				{Name: "With a hint", Markup: `{{template "form-field" .}}`, Data: sampleField("", "")},
				{Name: "With a problem", Note: "It goes when somebody writes.", Markup: `{{template "form-field" .}}`, Data: sampleField("w", "Give the token a name.")},
				{Name: "One of a few", Markup: `{{template "form-field" .}}`, Data: func(l *i18n.Locale) any {
					return formField{Name: "device", Label: l.T("Device"), Choices: sampleDevices(4)(l).([]choice)}
				}},
				{Name: "Long and optional", Markup: `{{template "form-field" .}}`, Data: func(l *i18n.Locale) any {
					return formField{Name: "about", Label: l.T("Name"), Kind: "long", Optional: true}
				}},
			},
		},
		{
			ID: "stages", Name: "Stages", Also: "wizard, stepper, onboarding, progress", Group: forms, Defines: []string{"stages"}, Proposal: true,
			To:    "do something in two to four steps",
			When:  "At the top of a form that is too long for one screen, or where a step takes time.",
			Not:   "One screen that fits. Going to the previous or next of many (steps).",
			Write: "Takes (list name []stage). newStages(1, …) opens the second. A URL on a stage that is done leads back to it. Where it is narrow only the open one keeps its words.",
			Hears: "A list with its name, “done” before what is done, and “current step”.",
			Examples: []example{
				{Name: "At the start", Markup: `{{template "stages" (list (t "Settings") .)}}`, Data: sampleStages(0)},
				{Name: "In the middle", Markup: `{{template "stages" (list (t "Settings") .)}}`, Data: sampleStages(1)},
				{Name: "On a phone", Markup: `<div style="width: 320px">{{template "stages" (list (t "Settings") .)}}</div>`, Data: sampleStages(1)},
			},
		},
		{
			ID: "setting", Name: "Setting", Also: "preference, row, option", Group: forms,
			To:    "change one thing that stays",
			When:  "In Settings: what it is on the left, its control on the right, several on one sheet. A choice saves at once.",
			Not:   "Making something new (form in a dialog).",
			Write: "The <p> is one line, and only where the name does not say it. Alpine's setting() saves a choice and says so in the role=\"status\".",
			Hears: "The control with its aria-label, and “Saved” after a change.",
			Examples: []example{
				{Name: "Several on a sheet", Markup: `<section class="sheet">
  <div class="setting">
    <div class="setting-about"><h3>{{t "Time window"}}</h3><p>{{t "What each page shows until you choose another window there."}}</p></div>
    {{template "pick-one" (list "window" (t "Default window") .)}}
  </div>
  <form class="setting" method="post" action="#">
    <div class="setting-about"><h3>{{t "Reset preferences"}}</h3></div>
    <button class="btn btn-danger" type="submit">{{t "Reset"}}</button>
  </form>
</section>`, Data: sampleWindows},
			},
		},
		{
			ID: "values", Name: "Values", Also: "details, properties, name and value, edit", Group: forms, Defines: []string{"value-row"}, Proposal: true,
			To:    "read what something is set to, and change one of it",
			When:  "For values that seldom change and are each changed in a dialog: the name of an organization, the place of a store.",
			Not:   "A choice that saves at once (setting). Values that nobody changes (facts).",
			Write: "Dot is a valueRow, in a <dl class=\"values\"> on a sheet. Value is a text, or template.HTML for a tag or an avatar.",
			Hears: "The name, the value, and the action with the name.",
			Examples: []example{
				{Name: "On a sheet", Markup: valuesList, Data: sampleValues},
			},
		},
		{
			ID: "chooser", Name: "Chooser", Also: "combobox, people picker, assign, assignee, search, popover", Group: forms, Defines: []string{"chooser", "chooser-list", "chooser-several", "assignees"}, Scripted: []string{"pick-face", "turn", "pick-said"},
			To:    "find people, teams or agents by name",
			When:  "To assign or to hand over. It has the face and the name, and a search over names and notes.",
			Not:   "A few words without faces (dropdown).",
			Write: "Dot is a chooser. With Post it sends the choice at once, without it is a field of the form around it. OnlyFace leaves the name out, for a card. For nobody, give an option with an empty Value and avatar(\"icon\", \"person\"). With Many it takes several in an order: a link with data-chooser opens it from its page, each press is sent alone with “on”, and the answer is the chooser again. Foot is what comes after choosing, and the focus never goes there by itself.",
			Keys:  [][2]string{{"Enter, arrow keys or a letter", "open it"}, {"Letters", "search"}, {"Arrow keys", "move through what was found"}, {"Enter", "takes it. Of several, it takes it or gives it back, and the list stays open"}, {"Tab", "of several, goes to what comes after the list"}, {"Esc", "closes it, and the focus is back on the button"}},
			Hears: "“Combo box”, its label and who is chosen, then each option. Of several, also who comes in which order, after each press.",
			Examples: []example{
				{Name: "At rest", Markup: `{{template "chooser" .}}`, Data: sampleChooser(false)},
				{Name: "Only the face", Markup: `{{template "chooser" .}}`, Data: sampleChooser(true)},
				{Name: "Several, in an order", Markup: `<a class="btn" href="#several" data-chooser>{{t "Assign agents"}}</a>
<template id="several">{{template "chooser" .}}</template>`, Data: sampleSeveral},
			},
		},
		{
			ID: "avatar", Name: "Avatar", Also: "profile picture, initials, face, team, organization", Group: things, Small: true,
			To:    "recognize somebody at a glance",
			When:  "Before the name of a person, a team, an organization or an agent. The color comes from the name, so it is the same everywhere.",
			Not:   "Without the name nearby, except in a stack or in the top bar.",
			Write: "avatar takes the kind and the name, then is-small, is-large or the agent that runs behind an agent with a name of its own. In Go it is avatar(\"person\", name). \"icon\" draws a thing without a face.",
			Hears: "Nothing. The name beside it is read.",
			Examples: []example{
				{Name: "A person", Note: "Round in Round, square in Sharp.", Markup: `{{avatar "person" .}} {{.}}`, Data: always("Marlow Reyes")},
				{Name: "By an address", Markup: `{{avatar "person" .}} {{.}}`, Data: always("ines.okafor@example.com")},
				{Name: "A team", Markup: `{{avatar "team" .}} {{.}}`, Data: always("Web")},
				{Name: "An organization", Markup: `{{avatar "org" .}} {{.}}`, Data: always("Harborline")},
				{Name: "An agent", Markup: `{{avatar "agent" .}} {{displayAgent .}}`, Data: always("claude-code")},
				{Name: "An agent with a name", Markup: `{{avatar "agent" . "codex"}} {{.}}`, Data: always("Night shift")},
				{Name: "A thing", Markup: `{{avatar "icon" "key"}} {{t "App tokens"}}`},
				{Name: "Small", Markup: `{{avatar "person" . "is-small"}} {{.}}`, Data: always("Marlow Reyes")},
				{Name: "Large", Markup: `{{avatar "person" . "is-large"}}`, Data: always("Marlow Reyes")},
				{Name: "The eight colors", Markup: `{{range .}}{{avatar "person" .}} {{end}}`, Data: always([]string{"Marlow Reyes", "Ines Okafor", "Tomás Vidal", "Priya Nair", "Jonas Lindqvist", "Aiko Mori", "Rafaela Prado", "Dana Whitfield", "Noor Haddad", "Lena Fischer"})},
			},
		},
		{
			ID: "faces", Name: "Stack of avatars", Also: "avatar group, assignees, members", Group: things, Small: true, Defines: []string{"faces"}, Proposal: true,
			To:    "show who is in it without a list",
			When:  "In a row or on a card, where the names are one step away.",
			Not:   "Where people need the names (table of things).",
			Write: "Dot is a faces. newFaces(label, all, 3) shows three and counts the rest, and never writes “+1”.",
			Hears: "The label and every name.",
			Examples: []example{
				{Name: "Three", Markup: `{{template "faces" .}}`, Data: sampleFaces(3)},
				{Name: "More than fit", Markup: `{{template "faces" .}}`, Data: sampleFaces(7)},
				{Name: "On a sheet", Markup: `<div class="sheet">{{template "faces" .}}</div>`, Data: sampleFaces(7)},
			},
		},
		{
			ID: "things", Name: "Table of things", Also: "members, teams, tokens, list, rows, admin", Group: things, Defines: []string{"thing"},
			To:    "see who or what there is, and act on one",
			When:  "For people, teams, tokens, agents. The name leads to the page of the thing, if it has one, and the whole row with it. Two or three short columns, then the menu.",
			Not:   "Numbers to compare (table). Sessions and projects, which have lists of their own.",
			Write: "A thing has a Face, a Name, and maybe a URL, a Note below it, and a Tag that says what is not usual. On a narrow screen the columns become a second line, with data-name before the value. With more than ten rows, put a find box above the table. One single action is a button in .things-end instead of a menu.",
			Hears: "A table with its heads. Each row starts with the name.",
			Examples: []example{
				{Name: "Rows with a menu", Markup: thingsTable, Data: sampleRows},
				{Name: "On a phone", Markup: `<div style="max-width: 358px">` + thingsTable + `</div>`, Bare: true, Data: sampleRows},
				{Name: "To find one", Note: "From about ten rows on.", Markup: `<div class="sheet things">
  <input class="input input-find" type="search" data-find-in="#members tbody" placeholder="{{t "Find a project"}}" aria-label="{{t "Find a project"}}" autocomplete="off">
  <table id="members"><tbody>{{range .}}<tr data-find="{{.Row.Name}}"><th scope="row">{{template "thing" .Row}}</th><td>{{.Used}}</td></tr>{{end}}</tbody></table>
</div>`, Data: sampleRows},
			},
		},
		{
			ID: "row-menu", Name: "Row menu", Also: "actions, kebab, overflow, more, dots", Group: things, Defines: []string{"row-menu"}, Small: true, Proposal: true,
			To:    "keep the rare actions of a row out of sight",
			When:  "At the end of a row, and beside the title of the page of that thing, for two actions or more.",
			Not:   "The main action of a page (button). One single action, which can be a button.",
			Write: "Dot is a rowMenu. An item leads to a URL, in a dialog with Dialog, or sends Fields to Post after the question in Confirm. What cannot be undone is Danger and comes last.",
			Keys:  [][2]string{{"Enter or Space", "opens it"}, {"Esc", "closes it"}},
			Hears: "“Actions for” and the name, then each action.",
			Examples: []example{
				{Name: "Closed", Markup: `{{template "row-menu" .}}`, Data: func(l *i18n.Locale) any { return sampleMenu(l, "Marlow Reyes") }},
				{Name: "Open", Bare: true, Markup: `<div style="width: 200px; padding-bottom: 96px; text-align: right"><details class="menu row-menu" open>
  <summary aria-label="{{t "Actions for {name}" "name" .Name}}">{{template "i-more"}}</summary>
  <div class="pop menu-pop"><p class="menu-name">{{.Name}}</p>{{range .Items}}<a class="menu-option{{if .Danger}} is-danger{{end}}" href="#">{{.Label}}</a>{{end}}</div>
</details></div>`, Data: func(l *i18n.Locale) any { return sampleMenu(l, "Marlow Reyes") }},
			},
		},
		{
			ID: "blank", Name: "Blank page", Also: "empty state, zero state, first use, onboarding", Group: things, Defines: []string{"blank"},
			To:    "begin where nothing was made yet",
			When:  "In place of a table of things that has no rows. The main action of the page moves here from the title.",
			Not:   "A search or a filter without results (empty).",
			Write: "Dot is a blank. The title says what is missing, one sentence says what it is good for, and the button makes the first one.",
			Hears: "“Heading level 2”, the sentence and the button.",
			Examples: []example{
				{Name: "With its first step", Markup: `{{template "blank" .}}`, Data: func(l *i18n.Locale) any {
					return blank{Title: l.T("No app tokens yet"), Text: l.T("Let another program read your analytics. A token cannot change anything."), Action: l.T("New token"), URL: "#", Dialog: true}
				}},
			},
		},
	}
}

func sampleField(value, problem string) func(*i18n.Locale) any {
	return func(l *i18n.Locale) any {
		f := formField{Name: "name", Label: l.T("Name"), Hint: l.T("For example, the program that will use it."), Value: value}
		if problem != "" {
			f.Problem = l.T(problem)
		}
		return f
	}
}

const valuesList = `<section class="sheet"><dl class="values">{{range .}}{{template "value-row" .}}{{end}}</dl></section>`

func sampleValues(l *i18n.Locale) any {
	return []valueRow{
		{Name: l.T("Name"), Value: "Harborline", Action: l.T("Rename"), URL: "#", Dialog: true},
		{Name: l.T("Device"), Value: "marlow-laptop", Note: "marlow-laptop.local", Action: l.T("Revoke"), URL: "#", Dialog: true},
		{Name: l.T("Last used"), Value: l.T("Today")},
	}
}

func sampleChooser(onlyFace bool) func(*i18n.Locale) any {
	return func(l *i18n.Locale) any {
		person := func(name, email string) chooserOption {
			return chooserOption{Value: email, Label: name, Note: email, Face: avatar("person", name), Current: name == "Ines Okafor"}
		}
		return chooser{Name: "who", Label: l.T("Name"), Post: "#", OnlyFace: onlyFace, Groups: []chooserGroup{
			{Label: "Harborline", Options: []chooserOption{person("Marlow Reyes", "marlow@example.com"), person("Ines Okafor", "ines.okafor@example.com"), person("Tomás Vidal", "tomas@example.com")}},
			{Label: l.T("Agents"), Options: []chooserOption{
				{Value: "claude-code", Label: "Claude Code", Face: avatar("agent", "claude-code")},
				{Value: "night-shift", Label: "Night shift", Note: "Codex", Face: avatar("agent", "Night shift", "codex")},
			}},
		}}
	}
}

func sampleSeveral(l *i18n.Locale) any {
	out := chooser{
		Name: "agent", Label: l.T("Assign agents"), Post: "#", Many: true, More: &menuItem{Label: l.T("New agent"), URL: "#"},
		Foot: &chooserFoot{Post: "#", Action: l.T("Start // agents on a card"), Text: l.T("{one}, then {next} // the order in which agents work", "one", l.T("Builder"), "next", l.T("Reviewer")), Note: l.T("Up to {amount} // that agents may spend", "amount", l.USD(2))},
	}
	var options []chooserOption
	for i, s := range starters {
		o := chooserOption{Value: s.id, Label: l.T(s.name), Note: l.T(s.about), Face: faceOf(s.face, "claude-code")}
		if i < 2 {
			o.Turn = i + 1
		}
		options = append(options, o)
	}
	out.Groups = []chooserGroup{{Options: options}}
	return out
}

func sampleStages(at int) func(*i18n.Locale) any {
	return func(l *i18n.Locale) any {
		out := newStages(at, l.T("Appearance"), l.T("App tokens"), l.T("Account"))
		for i := range at {
			out[i].URL = "#"
		}
		return out
	}
}

func sampleFaces(n int) func(*i18n.Locale) any {
	all := []face{
		{Kind: "person", Name: "Marlow Reyes"},
		{Kind: "person", Name: "Ines Okafor"},
		{Kind: "agent", Name: "Night shift", Runs: "codex"},
		{Kind: "person", Name: "Tomás Vidal"},
		{Kind: "person", Name: "Priya Nair"},
		{Kind: "person", Name: "Jonas Lindqvist"},
		{Kind: "person", Name: "Aiko Mori"},
	}
	return func(l *i18n.Locale) any { return newFaces(l.T("Agents"), all[:n], 3) }
}

func sampleMenu(l *i18n.Locale, name string) rowMenu {
	return rowMenu{Name: name, Items: []menuItem{{Label: l.T("Rename"), URL: "#", Dialog: true}, {Label: l.T("Revoke"), Post: "#", Danger: true}}}
}

type sampleRow struct {
	Row            thing
	Sessions, Used string
	Menu           rowMenu
}

func sampleRows(l *i18n.Locale) any {
	row := func(kind, name, note, sessions, used string) sampleRow {
		return sampleRow{thing{Face: avatar(kind, name), Name: name, URL: "#", Note: note}, sessions, used, sampleMenu(l, name)}
	}
	out := []sampleRow{
		row("person", "Marlow Reyes", "marlow@example.com", l.Int(1240), l.T("Today")),
		row("person", "Ines Okafor", "ines.okafor@example.com", l.Int(386), l.T("Yesterday")),
		row("person", "Bartholomew Featherstonehaugh", "bartholomew.featherstonehaugh@example.com", l.Int(9), l.T("never // used")),
	}
	out[2].Row.Tag, out[2].Row.Off = l.T("Revoked // a token or a device"), true
	return out
}
