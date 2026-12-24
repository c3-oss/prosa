package panel

import (
	"net/http"
	"net/url"

	"github.com/c3-oss/prosa/internal/i18n"
)

const deviceField = `<label class="field"><span>{{t "Device name"}}</span><input class="input" name="device" value="{{.}}" autocomplete="off"></label>`

const cutField = `<label class="field"><span>{{t "Device"}}</span>
  <select class="input" name="device">{{range .}}<option value="{{.Value}}"{{if .Current}} selected{{end}}>{{.Label}}</option>{{end}}</select></label>`

const oneTick = `<label class="tick"><input type="checkbox" name="keep" checked><span>{{t "Time window"}} <small>{{t "What each page shows until you choose another window there."}}</small></span></label>`

func galleryControls() []part {
	const group = "Controls"
	return []part{
		{
			ID: "button", Name: "Button", Also: "action, submit, danger, waiting, loading", Group: group, Small: true,
			To:    "do something",
			When:  "For an action: save, revoke, load more. One primary button per page at most, for the one main thing. Quiet beside a title. Danger only for what cannot be undone, always with a question before.",
			Not:   "Moving inside running text (link button), choosing one of a few values (segments), or folding a part of the page (fold).",
			Write: "A link that acts as a button is an <a class=\"btn\">. The words are a verb, and what it acts on when that is not clear. A button with only an icon needs aria-label and title.",
			Keys:  [][2]string{{"Enter", "presses it"}, {"Space", "presses it. On a link it scrolls, as everywhere"}},
			Hears: "Its words and “button”. A button with only an icon says its aria-label.",
			Examples: []example{
				{Name: "At rest", Markup: `<button class="btn" type="button">{{t "Log out"}}</button>`},
				{Name: "Pointed at", Markup: `<button class="btn" type="button">{{t "Log out"}}</button>`, Pose: "hover"},
				{Name: "Focused", Note: "Only when the focus comes by key.", Markup: `<button class="btn" type="button">{{t "Log out"}}</button>`, Pose: "focus"},
				{Name: "Pressed", Note: "Moves by a pixel in Sharp and shrinks in Round.", Markup: `<button class="btn" type="button">{{t "Log out"}}</button>`, Pose: "hover+active"},
				{Name: "Waiting", Note: "feedback.js adds is-used while the server works on it.", Markup: `<button class="btn is-used" type="button">{{t "Show earlier days"}}</button>`},
				{Name: "Disabled", Note: "Say nearby why it cannot be used. Better still, leave it out.", Markup: `<button class="btn" type="button" disabled>{{t "Save"}}</button>`},
				{Name: "Primary", Markup: `<button class="btn btn-primary" type="submit">{{t "Save"}}</button>`},
				{Name: "Quiet", Note: "Beside a title.", Markup: `<button class="btn btn-quiet" type="button">{{template "i-pencil"}} {{t "Rename"}}</button>`},
				{Name: "Danger", Markup: `<button class="btn btn-danger" type="submit">{{t "Revoke"}}</button>`},
				{Name: "Danger, pointed at", Markup: `<button class="btn btn-danger" type="submit">{{t "Revoke"}}</button>`, Pose: "hover"},
				{Name: "Only an icon", Markup: `<button class="btn btn-quiet btn-icon" type="button" aria-label="{{t "Close"}}" title="{{t "Close"}}">{{template "i-close"}}</button>`},
				{Name: "Large", Note: "The one step of the sign-in pages.", Markup: `<a class="btn btn-primary btn-large" href="#">{{t "Continue with GitHub"}}</a>`},
				{Name: "On a sheet", Note: "The surface sets --btn, so the same button is a step darker here.", Markup: `<div class="sheet"><button class="btn" type="button">{{t "Log out"}}</button></div>`},
				{Name: "Long text", Note: "A button never wraps on a page. Shorten the words before anything else.", Markup: `<button class="btn" type="button">{{n 1240 "Load earlier turns ({n} more)|Load earlier turns ({n} more)"}}</button>`},
			},
		},
		{
			ID: "buttons", Name: "Button row", Also: "form actions, toolbar", Group: group,
			To:    "offer two or three actions together",
			When:  "Under a form, a question or a text that asks for a decision. The main action comes first.",
			Not:   "One button. More than three actions, because then nothing stands out.",
			Hears: "Each button in turn. The row has no name of its own.",
			Examples: []example{
				{Name: "At rest", Markup: `<div class="btn-row"><button class="btn btn-primary" type="submit">{{t "Save"}}</button><button class="btn btn-quiet" type="button">{{t "Cancel"}}</button></div>`},
				{Name: "Where it does not fit", Note: "It takes two rows, and a long button breaks its words.", Markup: `<div class="btn-row" style="width: 210px"><button class="btn btn-primary" type="submit">{{n 1240 "Load earlier turns ({n} more)|Load earlier turns ({n} more)"}}</button><button class="btn btn-quiet" type="button">{{t "Cancel"}}</button></div>`},
			},
		},
		{
			ID: "link-button", Name: "Link button", Also: "text button, unfold", Group: group, Small: true,
			To:    "act or unfold inside text",
			When:  "For a small action that belongs to a sentence, or to open what is folded below it (a <summary>).",
			Not:   "The main action of a page or a form (button). Going to another page from a sentence (a plain <a>).",
			Keys:  [][2]string{{"Enter or Space", "presses it"}},
			Hears: "Its words and “button”. On a <summary> also “collapsed” or “expanded”.",
			Examples: []example{
				{Name: "At rest", Markup: `<a class="link-btn" href="#">{{t "Clear all"}}</a>`},
				{Name: "Pointed at", Markup: `<a class="link-btn" href="#">{{t "Clear all"}}</a>`, Pose: "hover"},
				{Name: "Focused", Markup: `<a class="link-btn" href="#">{{t "Clear all"}}</a>`, Pose: "focus"},
				{Name: "Unfolds what is below", Markup: "<details>\n  <summary class=\"link-btn\">{{t \"Show by device\"}}</summary>\n  <p>marlow-laptop</p>\n</details>"},
				{Name: "Beside the main menu", Note: "The quiet links at the end of the top bar.", Markup: `<a class="top-link" href="#">{{t "Settings"}}</a>`},
			},
		},
		{
			ID: "segments", Name: "Segments", Also: "toggle, segmented control, radio group", Group: group,
			To:      "pick one of a few values",
			When:    "For two to five short values that fit side by side and that people switch between. All of them stay in view.",
			Not:     "Long names or more than five values (dropdown), or moving to another view of a page (tabs).",
			Write:   "choices takes the name of the row and a []choice, whose links redraw the page. Keep saves the choice as a preference. Inside a form, pick-one sends the value under its name instead.",
			Keys:    [][2]string{{"Tab", "goes from one link to the next, or into the row of a form"}, {"Arrow keys", "move between the values of a form"}, {"Enter", "takes a link"}},
			Hears:   "The name of the row, then each value as a link, and “current” on the one that is on. In a form they are radio buttons.",
			Defines: []string{"choices", "named-choices", "pick-one"},
			Examples: []example{
				{Name: "One of a few", Markup: `{{template "choices" (list (t "Time window") .)}}`, Data: sampleWindows},
				{Name: "Pointed at", Markup: `{{template "choices" (list (t "Time window") .)}}`, Data: sampleWindows, Pose: "hover a:first-child"},
				{Name: "Focused", Markup: `{{template "choices" (list (t "Time window") .)}}`, Data: sampleWindows, Pose: "focus a:first-child"},
				{Name: "With its name in front", Markup: `{{template "named-choices" (list (t "Sort by") .)}}`, Data: sampleSorts},
				{Name: "In a form", Markup: `{{template "pick-one" (list "window" (t "Default window") .)}}`, Data: sampleWindows},
			},
		},
		{
			ID: "tabs", Name: "Tabs", Also: "navigation", Group: group, Defines: []string{"tabs"},
			To:    "move between views of a page",
			When:  "When each view has content of its own and an address. The swatch is for regions of the map.",
			Not:   "Changing one value of what is shown (segments).",
			Keys:  [][2]string{{"Tab", "goes from one to the next, as they are links"}},
			Hears: "The name of the row and “navigation”, then each view as a link, and “current page” on the open one.",
			Examples: []example{
				{Name: "Three views", Markup: `{{template "tabs" (list (t "Insights") .)}}`, Data: func(l *i18n.Locale) any { return sampleChoices(l, "Overview", "Tools", "Models") }},
				{Name: "With a color and a note", Markup: `{{template "tabs" (list (t "Regions") .)}}`, Data: month(func(w sampleWork) any {
					return []choice{{Label: "fernworks", Land: w.fam.region("fernworks"), Note: "58", URL: "#", Current: true}, {Label: "tidepool", Land: w.fam.region("tidepool"), Note: "12", URL: "#"}}
				})},
				{Name: "Very many", Note: "They wrap, and on a phone they scroll sideways out to the edges.", Markup: `{{template "tabs" (list (t "Insights") .)}}`, Data: func(l *i18n.Locale) any {
					return sampleChoices(l, "Overview", "Tools", "Models", "Agents", "Projects", "Profiles", "Devices", "Sessions", "Subagents", "Settings", "Activity", "Folders")
				}},
			},
		},
		{
			ID: "tabs-line", Name: "Tabs with an action", Also: "toolbar, area, sub navigation", Group: group, Proposal: true,
			To:    "move between the pages of an area that share one main action",
			When:  "Under the title of an area, when each of its pages leads to making the same thing.",
			Not:   "An action for one page only (page head).",
			Write: "On a phone the tabs scroll and the action stays.",
			Hears: "The tabs, then the action.",
			Examples: []example{
				{Name: "At rest", Markup: `<div class="tabs-line">{{template "tabs" (list (t "Settings") .)}}<a class="btn btn-primary" href="#" data-dialog>{{template "i-plus"}}{{t "New token"}}</a></div>`, Data: func(l *i18n.Locale) any {
					return sampleChoices(l, "Overview", "Sessions", "Activity")
				}},
			},
		},
		{
			ID: "field", Name: "Text field", Also: "input, form, validation, error", Group: group,
			To:       "write something short",
			When:     "For a name, an address or a search. The label stands above it and stays.",
			Not:      "One of the values that prosa knows (dropdown or segments). A placeholder is no label.",
			Write:    "Wrap the input in .field with its label in a <span>. required, pattern and minlength work as in HTML, and fields.js says what is wrong below the field, in the language of the page. autocomplete=\"off\" keeps the list of the browser away.",
			Keys:     [][2]string{{"Enter", "sends the form"}},
			Hears:    "The label, “edit text” and the value. When it is wrong, “invalid” and the text below it.",
			Defines:  []string{},
			Scripted: []string{"problem"},
			Examples: []example{
				{Name: "At rest", Markup: deviceField, Data: always("marlow-laptop")},
				{Name: "Focused", Markup: deviceField, Data: always("marlow-laptop"), Pose: "focus input"},
				{Name: "Without a value", Note: "The hint is an example of what to write. It goes when somebody writes.", Markup: `<label class="field"><span>{{t "Name"}}</span><input class="input" name="name" placeholder="prosa-webp-widgets" autocomplete="off"></label>`},
				{Name: "Wrong", Note: "Press Save to see it happen. The text goes when the value is right.", Markup: "<form>\n  <label class=\"field\"><span>{{t \"Device name\"}}</span><input class=\"input\" name=\"friendly_name\" autocomplete=\"off\" required></label>\n  <button class=\"btn\" type=\"submit\">{{t \"Save\"}}</button>\n</form>"},
				{Name: "Disabled", Markup: `<label class="field"><span>{{t "Device name"}}</span><input class="input" name="device" value="marlow-laptop" disabled></label>`},
				{Name: "Very long text", Markup: deviceField, Data: always("the-machine-under-the-desk-in-the-room-at-the-end-of-the-hall")},
				{Name: "With a key that opens it", Note: "keyboard.js focuses it. The key hides while somebody writes, and on touch screens.", Markup: `<form class="has-key" style="max-width: 210px"><input class="input" type="search" name="q" placeholder="{{t "Search sessions"}}" aria-label="{{t "Search sessions"}}" autocomplete="off"><kbd aria-hidden="true">/</kbd></form>`},
			},
		},
		{
			ID: "textarea", Name: "Long text field", Also: "textarea, multiline", Group: group,
			To:    "write more than a line",
			When:  "For a prompt, a note or a description.",
			Not:   "A name or anything that fits one line (text field).",
			Write: "It grows with the text up to 60% of the window, so it has no handle to pull. A browser without field-sizing shows the rows it asks for.",
			Keys:  [][2]string{{"Enter", "starts a line"}, {"Tab", "leaves the field"}},
			Hears: "The label, “edit text, multi-line” and the text.",
			Examples: []example{
				{Name: "At rest", Markup: `<label class="field"><span>{{t "Name"}}</span><textarea class="input" name="note" rows="3"></textarea></label>`},
				{Name: "Long text", Markup: `<label class="field"><span>{{t "Name"}}</span><textarea class="input" name="note" rows="3">{{.}}</textarea></label>`, Data: always("Move the nightly backup to the new bucket.\n\nKeep the last thirty days, and tell me before anything is deleted. The old bucket stays until the first restore from the new one has worked.\n\nWrite down what you changed.")},
			},
		},
		{
			ID: "number", Name: "Number field", Also: "stepper, spinner, amount", Group: group, Proposal: true,
			To:       "write an amount",
			When:     "For something that is counted or paid and that people move up and down: hours, dollars, runs.",
			Not:      "A code, a year or an ID (text field with inputmode=\"numeric\").",
			Write:    "Write a plain number input with min, max and step. fields.js puts the buttons for less and more on it, and the arrows of the browser are gone. data-by is what one press adds, where that is not the step.",
			Scripted: []string{"number"},
			Keys:     [][2]string{{"Up and Down", "one step more or less"}},
			Hears:    "The label, “spin button” and the value. The two buttons are left out, because the arrow keys do the same.",
			Examples: []example{
				{Name: "At rest", Markup: numberField, Data: always(3)},
				{Name: "At its end", Note: "The button for less does nothing at the smallest value.", Markup: numberField, Data: always(0)},
				{Name: "Focused", Markup: numberField, Data: always(3), Pose: "focus input"},
			},
		},
		{
			ID: "find", Name: "Find box", Also: "search, filter a list", Group: group, Defines: []string{"find-project"},
			To:    "narrow a list by name",
			When:  "Above a list of more than about ten names that are already on the page.",
			Not:   "Searching what is on the server (the search in the top bar).",
			Write: "data-find-in names the list. Each entry has its words in data-find, small letters, and a group that empties has data-find-group. A .find-empty after the list says that nothing matches.",
			Keys:  [][2]string{{"Enter", "opens the first match"}, {"Esc", "empties it"}},
			Hears: "Its name and “search”. The list gets shorter without a word, so .find-empty is there for when nothing is left.",
			Examples: []example{
				{Name: "At rest", Markup: `{{template "find-project" "#some-list"}}`},
				{Name: "With its list", Note: "Write “infra”, then something that is not there.", Markup: `<input class="input input-find" type="search" placeholder="{{t "Find a project"}}" aria-label="{{t "Find a project"}}" data-find-in="#places" autocomplete="off">
<ul class="side-list" id="places">{{range .}}{{template "side-item" .}}{{end}}</ul>
<p class="find-empty empty" hidden>{{t "No project has that name in this window."}}</p>`, Data: month(func(w sampleWork) any { return w.index() })},
			},
		},
		{
			ID: "dropdown", Name: "Dropdown", Also: "select, combobox, list, menu", Group: group, Defines: []string{"pick-parts"}, Proposal: true,
			To:       "pick one of many values",
			When:     "For more than five values, or names too long to stand side by side.",
			Not:      "Two to five short values (segments), several values at once (menu), or anything with a list of the browser (<datalist> fails a test).",
			Write:    "Write a plain <select class=\"input\">. select.js puts a button over it and draws the list. The select keeps the value, so forms, required, hx-get and change work as usual. More than ten options get a find box.",
			Keys:     [][2]string{{"Up, Down, Enter or Space", "open it"}, {"Letters", "lead to an option"}, {"Enter or Tab", "takes it"}, {"Esc", "leaves the value as it was"}},
			Hears:    "The label, “combo box” and the value, then each option with its place in the list.",
			Scripted: []string{"pick", "pick-open", "pick-pop", "pick-name", "pick-find", "pick-group", "is-at", "by-keys"},
			Examples: []example{
				{Name: "At rest", Markup: cutField, Data: sampleDevices(4)},
				{Name: "Pointed at", Markup: cutField, Data: sampleDevices(4), Pose: "hover .pick"},
				{Name: "Focused", Markup: cutField, Data: sampleDevices(4), Pose: "focus .pick-open"},
				{Name: "Nothing chosen", Note: "The empty option is the hint. Save opens the list.", Markup: `<form>
  <label class="field"><span>{{t "Project"}}</span>
    <select class="input" name="project" required><option value="">{{t "Find a project"}}</option>{{range .}}<option>{{.}}</option>{{end}}</select></label>
  <button class="btn" type="submit">{{t "Save"}}</button>
</form>`, Data: always([]string{"fernlog", "infra", "storefront"})},
				{Name: "In groups", Markup: `<label class="field"><span>{{t "Project"}}</span>
  <select class="input" name="project">{{range .}}<optgroup label="{{.Region}}"><option>{{.Name}}</option></optgroup>{{end}}</select></label>`, Data: month(func(w sampleWork) any { return w.projects() })},
				{Name: "Very many", Note: "With a find box.", Markup: cutField, Data: sampleDevices(40)},
				{Name: "Very long text", Note: "The button cuts it, and the list shows it whole.", Markup: cutField, Data: always([]choice{{Value: "1", Label: "the-machine-under-the-desk-in-the-room-at-the-end-of-the-corridor-on-the-second-floor", Current: true}, {Value: "2", Label: "studio"}})},
				{Name: "Disabled", Markup: `<label class="field"><span>{{t "Device"}}</span><select class="input" disabled><option>marlow-laptop</option></select></label>`},
			},
		},
		{
			ID: "filters", Name: "Filter row", Also: "menu, search, window of time", Group: group, Defines: []string{"filters", "who-menu"},
			To:    "choose what a page is about",
			When:  "On every page of data, under its title: the window of time, a menu per dimension and a chip per filter that is on.",
			Not:   "Settings, or a choice that is only about how the page looks (segments).",
			Write: "Build it with newPageFilters and newFilterMenu. It is a plain GET form, so every filtered page is a link. A menu with one option is left out. An option of a menu that acts by itself is a <button class=\"menu-option\">. Where others are seen too, newPageFilters adds the menu of whose sessions the page is about.",
			Keys:  [][2]string{{"Enter or Space", "opens a menu, and ticks an option"}, {"Esc", "closes the menu"}},
			Hears: "“Agent: All agents” and “collapsed” on a menu, then a group of checkboxes.",
			Examples: []example{
				{Name: "Nothing chosen", Markup: `{{template "filters" .}}`, Data: sampleFilters(false, 6)},
				{Name: "With filters on", Markup: `<header class="head">{{template "filters" .}}</header>`, Data: sampleFilters(true, 6)},
				{Name: "Very many", Note: "A menu of more than twelve has a find box.", Markup: `{{template "filters" .}}`, Data: sampleFilters(false, 60)},
				{Name: "With the sessions of others", Note: "Whose sessions comes first, because it changes what all the others are about.", Markup: `{{template "filters" .}}`, Data: sampleWhose},
				{Name: "A menu, open", Held: true, Markup: `<div class="menus"><details class="menu" data-popup open>
  <summary><span class="menu-value">{{t "All agents"}}</span>{{template "i-chevron"}}</summary>
  <div class="pop menu-pop"><div class="menu-list" role="group" aria-label="{{t "Agent"}}">
    {{range .}}<label class="menu-option"><input type="checkbox" name="agent" value="{{.}}"><span>{{displayAgent .}}</span></label>{{end}}
  </div></div>
</details></div>`, Data: always([]string{"claude-code", "codex", "cursor", "gemini"})},
				{Name: "A menu with nothing in it", Held: true, Markup: `<div class="menus"><details class="menu" data-popup open>
  <summary><span class="menu-value">{{t "All agents"}}</span>{{template "i-chevron"}}</summary>
  <div class="pop menu-pop"><p class="menu-empty">{{t "Nothing has that name."}}</p></div>
</details></div>`},
			},
		},
		{
			ID: "chip", Name: "Chip", Also: "pill, remove a filter", Group: group, Small: true,
			To:    "show a filter and take it away",
			When:  "Under the filter row, one per filter that is on. The row draws them.",
			Not:   "A kind, a count or a state (tag). A chip can always be pressed.",
			Hears: "What it filters by, and “link”. The balloon says “Remove this filter”.",
			Examples: []example{
				{Name: "At rest", Markup: oneChip, Data: always("Claude Code")},
				{Name: "Pointed at", Markup: oneChip, Data: always("Claude Code"), Pose: "hover"},
				{Name: "Focused", Markup: oneChip, Data: always("Claude Code"), Pose: "focus"},
				{Name: "Very long text", Markup: oneChip, Data: always("github.com/fernworks/the-shop-that-sells-ferns-and-other-plants")},
			},
		},
		{
			ID: "tick", Name: "Checkbox and radio", Also: "switch, toggle, option", Group: group,
			To:    "say yes or no, or choose with an explanation",
			When:  "For a setting that goes with the rest of a form. Radio buttons when each choice needs a line that explains it.",
			Not:   "Short values that need no explanation (segments).",
			Write: "A real input in a <label class=\"tick\">. Several stand in a <fieldset class=\"ticks\"> with a <legend>. Checkboxes in the menus of the filter row have the same drawing.",
			Keys:  [][2]string{{"Space", "ticks it"}, {"Arrow keys", "move between radio buttons"}},
			Hears: "The words with the explanation, “checkbox” and “checked” or “not checked”.",
			Examples: []example{
				{Name: "At rest", Markup: oneTick},
				{Name: "Focused", Markup: oneTick, Pose: "focus input"},
				{Name: "Disabled", Markup: `<label class="tick"><input type="checkbox" disabled><span>{{t "Subagents"}}</span></label>`},
				{Name: "One of several", Markup: `<fieldset class="ticks">
  <legend>{{t "Shape"}}</legend>
  <label class="tick"><input type="radio" name="shape" checked><span>{{t "Sharp // a shape"}} <small>{{t "Straight edges, tiles side by side"}}</small></span></label>
  <label class="tick"><input type="radio" name="shape"><span>{{t "Round // a shape"}} <small>{{t "Soft corners, tiles apart"}}</small></span></label>
</fieldset>`},
			},
		},
		{
			ID: "fold", Name: "Fold", Also: "accordion, collapse, disclosure", Group: group, Defines: []string{"fold"},
			To:    "fold a part of a page and remember it",
			When:  "For a block that some people want out of the way every day. The choice is saved as a preference.",
			Not:   "Something that is opened once (a <details> with a link button).",
			Write: "Dot is (list label id preference folded). The part with that id has is-folded while it is folded.",
			Keys:  [][2]string{{"Enter or Space", "folds or opens it"}},
			Hears: "The label, “button” and “expanded” or “collapsed”.",
			Examples: []example{
				{Name: "Open", Markup: `{{template "fold" (list (t "Totals") "totals" "home.totals" false)}}`},
				{Name: "Folded", Markup: `{{template "fold" (list (t "Totals") "totals" "home.totals" true)}}`},
			},
		},
		{
			ID: "day-pick", Name: "Day picker", Also: "calendar, date picker", Group: group, Defines: []string{"day-pick"},
			To:       "go to a date",
			When:     "To jump to a day in a long history.",
			Not:      "A day everybody knows by heart, such as a birthday (three text fields).",
			Write:    "Dot is a dayPick. day.js draws the calendar, with the first day of the week and the order of a date from the language. A day can also be written, with or without the marks between the numbers, so nobody depends on the calendar.",
			Keys:     [][2]string{{"Arrow keys", "a day or a week"}, {"Page Up and Page Down", "a month, with Shift a year"}, {"Home and End", "the ends of the week"}, {"Enter", "goes there"}, {"Esc", "closes it"}},
			Hears:    "“Go to a day, dialog”, then each day whole, such as “Sunday, November 22, 2026”.",
			Scripted: []string{"day-pop", "day-one"},
			Examples: []example{
				{Name: "At rest", Note: "Press it. On a phone it opens at the bottom of the screen.", Markup: `{{template "day-pick" .}}`, Data: func(*i18n.Locale) any {
					today := nowFn().Format("2006-01-02")
					return dayPick{Name: "day", Value: today, Max: today}
				}},
			},
		},
		{
			ID: "steps", Name: "Steps", Also: "pagination, previous, next", Group: group, Small: true,
			To:    "go back and forward",
			When:  "Between neighbours of the same kind: weeks, subagents, matches.",
			Not:   "Pages of a list with a known end (Previous and Next as words).",
			Write: "Icon buttons in a .steps. At an end, a <span class=\"btn btn-icon is-off\"> keeps the place, so the other button does not move.",
			Hears: "The name of the row, then “Previous week, link” and “Next week, link”. The end that is off is left out.",
			Examples: []example{
				{Name: "Both ways", Markup: `<nav class="steps" aria-label="{{t "Move through time"}}">
  <a class="btn btn-icon" href="#" aria-label="{{t "Previous week"}}" title="{{t "Previous week"}}">{{template "i-left"}}</a>
  <a class="btn btn-icon" href="#" aria-label="{{t "Next week"}}" title="{{t "Next week"}}">{{template "i-right"}}</a>
</nav>`},
				{Name: "At the end", Markup: `<nav class="steps" aria-label="{{t "Move through time"}}">
  <a class="btn btn-icon" href="#" aria-label="{{t "Previous week"}}" title="{{t "Previous week"}}">{{template "i-left"}}</a>
  <span class="btn btn-icon is-off" aria-hidden="true">{{template "i-right"}}</span>
</nav>`},
			},
		},
		{
			ID: "question", Name: "Question", Also: "dialog, modal, confirm, prompt, alert", Group: group,
			To:       "ask before something that cannot be undone",
			When:     "Before an action that destroys something or cuts somebody off.",
			Not:      "Anything that can be undone. Do it, and offer the way back.",
			Write:    "Put data-confirm on the form or on one of its buttons. The question names the thing and says what happens. The dialog repeats the words of the button. A script asks with window.ask(question, yes, danger). confirm(), alert() and prompt() fail a test.",
			Keys:     [][2]string{{"Tab", "stays inside the question"}, {"Enter", "presses the button with the focus, which is Cancel at first"}, {"Esc", "cancels"}},
			Hears:    "“Alert dialog” and the question, then “Cancel, button”.",
			Scripted: []string{"ask"},
			Examples: []example{
				{Name: "On a form", Note: "Press Revoke.", Markup: `<form method="post" data-confirm="{{t "Revoke {device}? Its token stops working and it can no longer send sessions." "device" .}}">
  <button class="btn btn-danger" type="submit">{{t "Revoke"}}</button>
</form>`, Data: always("marlow-laptop")},
			},
		},
		{
			ID: "copy", Name: "Text to copy", Also: "clipboard, code, command, token", Group: group, Defines: []string{"copy", "copy-link", "invite-links"},
			To:    "take a text elsewhere",
			When:  "For a token, a command or an address that belongs in another window. copy-link when nobody reads the address.",
			Not:   "A text that people only read.",
			Keys:  [][2]string{{"Enter or Space", "copies it, or selects it where the browser does not let a page copy"}, {"Ctrl+C or ⌘C", "copies what is selected"}},
			Hears: "The text, “Copy, button”, and then “Copied” or how to copy it by hand.",
			Examples: []example{
				{Name: "At rest", Markup: `{{template "copy" .}}`, Data: always("prosa login --server https://prosa.example.com")},
				{Name: "The browser does not copy", Note: "On a page without https. The text is selected, and “Copied” never shows.", Markup: `<div class="copy">
  <code>{{.}}</code><button class="btn" type="button" data-copy>{{t "Copy"}}</button>
  <p class="note">{{t "The browser did not let this page copy. The text is selected: press Ctrl+C."}}</p>
</div>`, Data: always("prosa login --server https://prosa.example.com")},
				{Name: "Only the button", Note: "For an address that nobody reads. It shows when the browser does not copy.", Markup: `{{template "copy-link" .}}`, Data: always("https://prosa.example.com/join/0f6c")},
				{Name: "A link for each address", Markup: `<div class="sheet">{{template "invite-links" .}}</div>`, Data: always([]inviteLink{{Email: "ines@example.com", URL: "https://prosa.example.com/join/0f6c"}, {Email: "noa@example.com", URL: "https://prosa.example.com/join/7b21", Before: "Already invited on Dec 3 as an admin"}, {Email: "priya@example.com"}})},
				{Name: "Very long text", Markup: `{{template "copy" .}}`, Data: always("prosa_app_4f0c9d1e7ab25836c1f09e7d2ab4536877e0c1d9f2a34b5c6d7e8f90a1b2c3d4e5f60718293a4b5c")},
			},
		},
	}
}

const numberField = `<label class="field"><span>{{t "Sessions"}}</span><input class="input" type="number" name="sessions" value="{{.}}" min="0" max="20"></label>`

const oneChip = `<a class="chip" href="#" title="{{t "Remove this filter"}}"><span class="chip-label">{{t "Agent"}}</span> <span class="chip-value">{{.}}</span>{{template "i-close"}}</a>`

func sampleWindows(l *i18n.Locale) any {
	out := windowChoices(l, "30d")
	for i := range out {
		out[i].URL = "#"
	}
	return out
}

func sampleSorts(l *i18n.Locale) any {
	return []choice{
		{Label: l.T("Name"), URL: "#"},
		{Label: l.T("Sessions"), URL: "#", Current: true, Arrow: "down"},
		{Label: l.T("Spend"), URL: "#"},
	}
}

var sampleMachines = []string{"marlow-laptop", "studio", "build-box", "kitchen-tablet"}

func sampleDevices(n int) func(*i18n.Locale) any {
	return func(l *i18n.Locale) any {
		var out []choice
		for i := range n {
			name := sampleMachines[i%len(sampleMachines)]
			if i >= len(sampleMachines) {
				name += "-" + l.Int(int64(i/len(sampleMachines)+1))
			}
			out = append(out, choice{Value: name, Label: name, Current: i == 1})
		}
		return out
	}
}

// sampleWhose is the filter row of someone who sees the sessions of a team.
func sampleWhose(l *i18n.Locale) any {
	out := sampleFilters(false, 6)(l).(pageFilters)
	link := func(name string) choice { return choice{Label: name, URL: "#"} }
	out.Who = &whoMenu{
		Summary: "Payments", Active: true,
		Groups: []whoGroup{
			{Choices: []choice{link(l.T(ownName)), link(l.T("Everyone you see"))}},
			{Label: l.T("Teams"), Choices: []choice{{Label: "Payments", URL: "#", Current: true}}},
			{Label: l.T("People"), Choices: []choice{link("Ines Duarte"), {Label: "Kenji Watanabe", URL: "#", Note: l.T("Usage only")}}},
		},
	}
	return out
}

func sampleFilters(on bool, projects int) func(*i18n.Locale) any {
	return func(l *i18n.Locale) any {
		var agents, names []string
		var active []activeFilter
		for i := range projects {
			names = append(names, placeOf(sampleProjects[i%len(sampleProjects)]).Name)
			if i >= len(sampleProjects) {
				names[i] += "-" + l.Int(int64(i))
			}
		}
		if on {
			agents = []string{"claude-code", "codex"}
			active = []activeFilter{{Param: "agent", Label: l.T("Agent"), Value: "claude-code", RemoveURL: "#"}, {Param: "agent", Label: l.T("Agent"), Value: "codex", RemoveURL: "#"}}
		}
		agent := func(v string) filterOption { return filterOption{Label: displayAgent(v)} }
		r := withLanguage(&http.Request{URL: &url.URL{}}, l)
		out := newPageFilters(
			r, "#", "30d", active, "30d",
			newFilterMenu(l, filterMenu{Param: "agent", Label: l.T("Agent"), Short: l.T("Agent"), Summary: l.T("All agents")}, sampleAgents[1:5], agents, agent),
			newFilterMenu(l, filterMenu{Param: "project", Label: l.T("Project"), Short: l.T("Project"), Summary: l.T("All projects")}, names, nil, nil),
		)
		return out
	}
}
