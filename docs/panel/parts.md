# Parts: prosa-panel

<!-- Written by `just parts` from internal/panel/gallery_*.go. Change it there. -->

Find what you want to do, then copy the markup. A panel with the dev login shows all
of these with their states, at `/design`. The view types are in
`internal/panel/components.go`.

## Basics

| To | Use |
| --- | --- |
| choose a color by its role | [Colors](#colors) |
| set a text | [Type](#type) |
| place things and round them | [Space and corners](#space-and-corners) |
| add a small drawing | [Icons](#icons) |
| write a text of the panel | [Words](#words) |

### Colors

- **Use it:** Always through a token, so that all twelve themes follow. Ask what the color says, not how it looks.
- **Also called:** palette, contrast, tokens
- **Not for:** A literal color in a style sheet. A test refuses it.
- **Write it:** A container that paints a surface sets --btn, --btn-hover and --hover, and the controls on it only read them. Words use --link, --good and --bad. The accent, --ok and --danger are for areas and marks, because small text would be too pale in some themes.
- **Heard:** Nothing. Whatever a color says, a word or a shape says too.

### Type

- **Use it:** Seven sizes and three weights. Sharp is set in Overpass, Round in Nunito, and code, IDs and hashes in Overpass Mono.
- **Also called:** font, typography, text size
- **Not for:** A size of its own. Titles are h1 to h3, whose size comes with them.
- **Write it:** Weights come from --w-regular, --w-medium and --w-bold, because the two typefaces need other values for the same emphasis. Numbers that stand in a column have class n.
- **Heard:** The order of the headings, so none is left out for its size.

### Space and corners

- **Use it:** Blocks of a page are 16 px apart and sections 32. Corners come from the shape. Something moves for 90 ms when it is pressed and for 160 when it opens.
- **Also called:** spacing, padding, radius, motion, animation
- **Not for:** Motion that says nothing. prefers-reduced-motion turns all of it off.
- **Write it:** Controls are --control tall: 34 px, and 40 on phones. Columns of a list take --w-clock, --w-length and the others, which fit the longest value of a language.
- **Heard:** Nothing.

### Icons

- **Use it:** Beside words, or alone in a button that everybody knows: close, back, forward.
- **Also called:** svg, glyph
- **Not for:** Decoration. An icon that needs an explanation is a word.
- **Write it:** They are templates that draw 12 by 12 in the color of the text: {{template "i-check"}}. A new one goes to icons.html with the same line, and shows up here.
- **Heard:** Nothing. The button around it has an aria-label.

```html
{{/* Side by side */}}
<div class="btn-row">{{template "i-check"}}{{template "i-chevron"}}{{template "i-close"}}{{template "i-left"}}{{template "i-right"}}{{template "i-up"}}{{template "i-down"}}{{template "i-branch"}}{{template "i-plus"}}{{template "i-more"}}{{template "i-comment"}}{{template "i-nobody"}}{{template "i-calendar"}}{{template "i-pencil"}}{{template "i-look"}}{{template "i-find"}}{{template "i-key"}}{{template "i-person"}}{{template "i-people"}}{{template "i-org"}}{{template "i-lock"}}{{template "i-clock"}}{{template "i-disk"}}{{template "i-eye"}}{{template "i-sliders"}}{{template "i-leave"}}</div>
{{/* check */}}
{{template "i-check"}}
{{/* chevron */}}
{{template "i-chevron"}}
{{/* close */}}
{{template "i-close"}}
{{/* left */}}
{{template "i-left"}}
{{/* right */}}
{{template "i-right"}}
{{/* up */}}
{{template "i-up"}}
{{/* down */}}
{{template "i-down"}}
{{/* branch */}}
{{template "i-branch"}}
{{/* plus */}}
{{template "i-plus"}}
{{/* more */}}
{{template "i-more"}}
{{/* comment */}}
{{template "i-comment"}}
{{/* nobody */}}
{{template "i-nobody"}}
{{/* calendar */}}
{{template "i-calendar"}}
{{/* pencil */}}
{{template "i-pencil"}}
{{/* look */}}
{{template "i-look"}}
{{/* find */}}
{{template "i-find"}}
{{/* key */}}
{{template "i-key"}}
{{/* person */}}
{{template "i-person"}}
{{/* people */}}
{{template "i-people"}}
{{/* org */}}
{{template "i-org"}}
{{/* lock */}}
{{template "i-lock"}}
{{/* clock */}}
{{template "i-clock"}}
{{/* disk */}}
{{template "i-disk"}}
{{/* eye */}}
{{template "i-eye"}}
{{/* sliders */}}
{{template "i-sliders"}}
{{/* leave */}}
{{template "i-leave"}}
```

### Words

- **Use it:** Plain, short and friendly. Say what happened and what to do. A button is a verb, an empty page says the next step.
- **Also called:** copywriting, tone, glossary, translation
- **Not for:** Jargon, exclamation marks, filler, or a sentence put together from pieces.
- **Write it:** English is the key: {{t "Save"}}. Portuguese and Spanish stand in internal/i18n, and docs/panel/languages.md has the whole glossary and the tone. Leave room for words a third longer.
- **Heard:** The same words. The page says its language.

## Controls

| To | Use |
| --- | --- |
| do something | [Button](#button) |
| offer two or three actions together | [Button row](#button-row) |
| act or unfold inside text | [Link button](#link-button) |
| pick one of a few values | [Segments](#segments) |
| move between views of a page | [Tabs](#tabs) |
| move between the pages of an area that share one main action | [Tabs with an action](#tabs-with-an-action) |
| write something short | [Text field](#text-field) |
| write more than a line | [Long text field](#long-text-field) |
| write an amount | [Number field](#number-field) |
| narrow a list by name | [Find box](#find-box) |
| pick one of many values | [Dropdown](#dropdown) |
| choose what a page is about | [Filter row](#filter-row) |
| show a filter and take it away | [Chip](#chip) |
| say yes or no, or choose with an explanation | [Checkbox and radio](#checkbox-and-radio) |
| pick files or a folder | [File button](#file-button) |
| fold a part of a page and remember it | [Fold](#fold) |
| go to a date | [Day picker](#day-picker) |
| go back and forward | [Steps](#steps) |
| ask before something that cannot be undone | [Question](#question) |
| take a text elsewhere | [Text to copy](#text-to-copy) |

### Button

- **Use it:** For an action: save, revoke, load more. One primary button per page at most, for the one main thing. Quiet beside a title. Danger only for what cannot be undone, always with a question before.
- **Also called:** action, submit, danger, waiting, loading
- **Not for:** Moving inside running text (link button), choosing one of a few values (segments), or folding a part of the page (fold).
- **Write it:** A link that acts as a button is an &lt;a class="btn"&gt;. The words are a verb, and what it acts on when that is not clear. A button with only an icon needs aria-label and title.
- **Keys:** Enter presses it; Space presses it. On a link it scrolls, as everywhere.
- **Heard:** Its words and “button”. A button with only an icon says its aria-label.

```html
{{/* At rest */}}
<button class="btn" type="button">{{t "Log out"}}</button>
{{/* Waiting */}}
<button class="btn is-used" type="button">{{t "Show earlier days"}}</button>
{{/* Disabled */}}
<button class="btn" type="button" disabled>{{t "Save"}}</button>
{{/* Primary */}}
<button class="btn btn-primary" type="submit">{{t "Save"}}</button>
{{/* Quiet */}}
<button class="btn btn-quiet" type="button">{{template "i-pencil"}} {{t "Rename"}}</button>
{{/* Danger */}}
<button class="btn btn-danger" type="submit">{{t "Revoke"}}</button>
{{/* Only an icon */}}
<button class="btn btn-quiet btn-icon" type="button" aria-label="{{t "Close"}}" title="{{t "Close"}}">{{template "i-close"}}</button>
{{/* Large */}}
<a class="btn btn-primary btn-large" href="#">{{t "Sign in with GitHub"}}</a>
{{/* On a sheet */}}
<div class="sheet"><button class="btn" type="button">{{t "Log out"}}</button></div>
{{/* Long text */}}
<button class="btn" type="button">{{n 1240 "Load earlier turns ({n} more)|Load earlier turns ({n} more)"}}</button>
```

### Button row

No screen has it yet.

- **Use it:** Under a form, a question or a text that asks for a decision. The main action comes first.
- **Also called:** form actions, toolbar
- **Not for:** One button. More than three actions, because then nothing stands out.
- **Heard:** Each button in turn. The row has no name of its own.

```html
{{/* At rest */}}
<div class="btn-row"><button class="btn btn-primary" type="submit">{{t "Save"}}</button><button class="btn btn-quiet" type="button">{{t "Cancel"}}</button></div>
{{/* Where it does not fit */}}
<div class="btn-row" style="width: 210px"><button class="btn btn-primary" type="submit">{{n 1240 "Load earlier turns ({n} more)|Load earlier turns ({n} more)"}}</button><button class="btn btn-quiet" type="button">{{t "Cancel"}}</button></div>
```

### Link button

- **Use it:** For a small action that belongs to a sentence, or to open what is folded below it (a <summary>).
- **Also called:** text button, unfold
- **Not for:** The main action of a page or a form (button). Going to another page from a sentence (a plain <a>).
- **Keys:** Enter or Space presses it.
- **Heard:** Its words and “button”. On a <summary> also “collapsed” or “expanded”.

```html
{{/* At rest */}}
<a class="link-btn" href="#">{{t "Clear all"}}</a>
{{/* Unfolds what is below */}}
<details>
  <summary class="link-btn">{{t "Show by device"}}</summary>
  <p>marlow-laptop</p>
</details>
{{/* Beside the main menu */}}
<a class="top-link" href="#">{{t "Settings"}}</a>
```

### Segments

- **Use it:** For two to five short values that fit side by side and that people switch between. All of them stay in view.
- **Also called:** toggle, segmented control, radio group
- **Not for:** Long names or more than five values (dropdown), or moving to another view of a page (tabs).
- **Write it:** choices takes the name of the row and a []choice, whose links redraw the page. Keep saves the choice as a preference. Inside a form, pick-one sends the value under its name instead.
- **Keys:** Tab goes from one link to the next, or into the row of a form; Arrow keys move between the values of a form; Enter takes a link.
- **Heard:** The name of the row, then each value as a link, and “current” on the one that is on. In a form they are radio buttons.

```html
{{/* One of a few */}}
{{template "choices" (list (t "Time window") .)}}
{{/* With its name in front */}}
{{template "named-choices" (list (t "Sort by") .)}}
{{/* In a form */}}
{{template "pick-one" (list "window" (t "Default window") .)}}
```

### Tabs

- **Use it:** When each view has content of its own and an address. The swatch is for regions of the map.
- **Also called:** navigation
- **Not for:** Changing one value of what is shown (segments).
- **Keys:** Tab goes from one to the next, as they are links.
- **Heard:** The name of the row and “navigation”, then each view as a link, and “current page” on the open one.

```html
{{/* Three views */}}
{{template "tabs" (list (t "Insights") .)}}
{{/* With a color and a note */}}
{{template "tabs" (list (t "Regions") .)}}
```

### Tabs with an action

- **Use it:** Under the title of an area, when each of its pages leads to making the same thing.
- **Also called:** toolbar, area, sub navigation
- **Not for:** An action for one page only (page head).
- **Write it:** On a phone the tabs scroll and the action stays.
- **Heard:** The tabs, then the action.

```html
{{/* At rest */}}
<div class="tabs-line">{{template "tabs" (list (t "Settings") .)}}<a class="btn btn-primary is-short" href="#" data-dialog>{{template "i-plus"}}<span>{{t "New token"}}</span></a></div>
```

### Text field

- **Use it:** For a name, an address or a search. The label stands above it and stays.
- **Also called:** input, form, validation, error
- **Not for:** One of the values that prosa knows (dropdown or segments). A placeholder is no label.
- **Write it:** Wrap the input in .field with its label in a &lt;span&gt;. required, pattern and minlength work as in HTML, and fields.js says what is wrong below the field, in the language of the page. autocomplete="off" keeps the list of the browser away.
- **Keys:** Enter sends the form.
- **Heard:** The label, “edit text” and the value. When it is wrong, “invalid” and the text below it.

```html
{{/* At rest */}}
<label class="field"><span>{{t "Device name"}}</span><input class="input" name="device" value="{{.}}" autocomplete="off"></label>
{{/* Without a value */}}
<label class="field"><span>{{t "Name"}}</span><input class="input" name="name" placeholder="prosa-webp-widgets" autocomplete="off"></label>
{{/* Wrong */}}
<form>
  <label class="field"><span>{{t "Device name"}}</span><input class="input" name="friendly_name" autocomplete="off" required></label>
  <button class="btn" type="submit">{{t "Save"}}</button>
</form>
{{/* Disabled */}}
<label class="field"><span>{{t "Device name"}}</span><input class="input" name="device" value="marlow-laptop" disabled></label>
{{/* With a key that opens it */}}
<form class="has-key" style="max-width: 210px"><input class="input" type="search" name="q" placeholder="{{t "Search sessions"}}" aria-label="{{t "Search sessions"}}" autocomplete="off"><kbd aria-hidden="true">/</kbd></form>
```

### Long text field

- **Use it:** For a prompt, a note or a description.
- **Also called:** textarea, multiline
- **Not for:** A name or anything that fits one line (text field).
- **Write it:** It grows with the text up to 60% of the window, so it has no handle to pull. A browser without field-sizing shows the rows it asks for.
- **Keys:** Enter starts a line; Tab leaves the field.
- **Heard:** The label, “edit text, multi-line” and the text.

```html
{{/* At rest */}}
<label class="field"><span>{{t "Name"}}</span><textarea class="input" name="note" rows="3"></textarea></label>
{{/* Long text */}}
<label class="field"><span>{{t "Name"}}</span><textarea class="input" name="note" rows="3">{{.}}</textarea></label>
```

### Number field

- **Use it:** For something that is counted or paid and that people move up and down: hours, dollars, runs.
- **Also called:** stepper, spinner, amount
- **Not for:** A code, a year or an ID (text field with inputmode="numeric").
- **Write it:** Write a plain number input with min, max and step. fields.js puts the buttons for less and more on it, and the arrows of the browser are gone. data-by is what one press adds, where that is not the step.
- **Keys:** Up and Down one step more or less.
- **Heard:** The label, “spin button” and the value. The two buttons are left out, because the arrow keys do the same.

```html
{{/* At rest */}}
<label class="field"><span>{{t "Sessions"}}</span><input class="input" type="number" name="sessions" value="{{.}}" min="0" max="20"></label>
```

### Find box

- **Use it:** Above a list of more than about ten names that are already on the page.
- **Also called:** search, filter a list
- **Not for:** Searching what is on the server (the search in the top bar).
- **Write it:** data-find-in names the list. Each entry has its words in data-find, small letters, and a group that empties has data-find-group. A .find-empty after the list says that nothing matches.
- **Keys:** Enter opens the first match; Esc empties it.
- **Heard:** Its name and “search”. The list gets shorter without a word, so .find-empty is there for when nothing is left.

```html
{{/* At rest */}}
{{template "find-project" "#some-list"}}
{{/* With its list */}}
<input class="input input-find" type="search" placeholder="{{t "Find a project"}}" aria-label="{{t "Find a project"}}" data-find-in="#places" autocomplete="off">
<ul class="side-list" id="places">{{range .}}{{template "side-item" .}}{{end}}</ul>
<p class="find-empty empty" hidden>{{t "No project has that name in this window."}}</p>
```

### Dropdown

- **Use it:** For more than five values, or names too long to stand side by side.
- **Also called:** select, combobox, list, menu
- **Not for:** Two to five short values (segments), several values at once (menu), or anything with a list of the browser (<datalist> fails a test).
- **Write it:** Write a plain &lt;select class="input"&gt;. select.js puts a button over it and draws the list. The select keeps the value, so forms, required, hx-get and change work as usual. More than ten options get a find box.
- **Keys:** Up, Down, Enter or Space open it; Letters lead to an option; Enter or Tab takes it; Esc leaves the value as it was.
- **Heard:** The label, “combo box” and the value, then each option with its place in the list.

```html
{{/* At rest */}}
<label class="field"><span>{{t "Device"}}</span>
  <select class="input" name="device">{{range .}}<option value="{{.Value}}"{{if .Current}} selected{{end}}>{{.Label}}</option>{{end}}</select></label>
{{/* Nothing chosen */}}
<form>
  <label class="field"><span>{{t "Project"}}</span>
    <select class="input" name="project" required><option value="">{{t "Find a project"}}</option>{{range .}}<option>{{.}}</option>{{end}}</select></label>
  <button class="btn" type="submit">{{t "Save"}}</button>
</form>
{{/* In groups */}}
<label class="field"><span>{{t "Project"}}</span>
  <select class="input" name="project">{{range .}}<optgroup label="{{.Region}}"><option>{{.Name}}</option></optgroup>{{end}}</select></label>
{{/* Disabled */}}
<label class="field"><span>{{t "Device"}}</span><select class="input" disabled><option>marlow-laptop</option></select></label>
```

### Filter row

- **Use it:** On every page of data, under its title: the window of time, a menu per dimension and a chip per filter that is on.
- **Also called:** menu, search, window of time
- **Not for:** Settings, or a choice that is only about how the page looks (segments).
- **Write it:** Build it with newPageFilters and newFilterMenu. It is a plain GET form, so every filtered page is a link. A menu with one option is left out. An option of a menu that acts by itself is a &lt;button class="menu-option"&gt;.
- **Keys:** Enter or Space opens a menu, and ticks an option; Esc closes the menu.
- **Heard:** “Agent: All agents” and “collapsed” on a menu, then a group of checkboxes.

```html
{{/* Nothing chosen */}}
{{template "filters" .}}
{{/* With filters on */}}
<header class="head">{{template "filters" .}}</header>
{{/* A menu, open */}}
<div class="menus"><details class="menu" data-popup open>
  <summary><span class="menu-value">{{t "All agents"}}</span>{{template "i-chevron"}}</summary>
  <div class="pop menu-pop"><div class="menu-list" role="group" aria-label="{{t "Agent"}}">
    {{range .}}<label class="menu-option"><input type="checkbox" name="agent" value="{{.}}"><span>{{displayAgent .}}</span></label>{{end}}
  </div></div>
</details></div>
{{/* A menu with nothing in it */}}
<div class="menus"><details class="menu" data-popup open>
  <summary><span class="menu-value">{{t "All agents"}}</span>{{template "i-chevron"}}</summary>
  <div class="pop menu-pop"><p class="menu-empty">{{t "Nothing has that name."}}</p></div>
</details></div>
```

### Chip

- **Use it:** Under the filter row, one per filter that is on. The row draws them.
- **Also called:** pill, remove a filter
- **Not for:** A kind, a count or a state (tag). A chip can always be pressed.
- **Heard:** What it filters by, and “link”. The balloon says “Remove this filter”.

```html
{{/* At rest */}}
<a class="chip" href="#" title="{{t "Remove this filter"}}"><span class="chip-label">{{t "Agent"}}</span> <span class="chip-value">{{.}}</span>{{template "i-close"}}</a>
```

### Checkbox and radio

No screen has it yet.

- **Use it:** For a setting that goes with the rest of a form. Radio buttons when each choice needs a line that explains it.
- **Also called:** switch, toggle, option
- **Not for:** Short values that need no explanation (segments).
- **Write it:** A real input in a &lt;label class="tick"&gt;. Several stand in a &lt;fieldset class="ticks"&gt; with a &lt;legend&gt;. Checkboxes in the menus of the filter row have the same drawing.
- **Keys:** Space ticks it; Arrow keys move between radio buttons.
- **Heard:** The words with the explanation, “checkbox” and “checked” or “not checked”.

```html
{{/* At rest */}}
<label class="tick"><input type="checkbox" name="keep" checked><span>{{t "Time window"}} <small>{{t "What each page shows until you choose another window there."}}</small></span></label>
{{/* Disabled */}}
<label class="tick"><input type="checkbox" disabled><span>{{t "Subagents"}}</span></label>
{{/* One of several */}}
<fieldset class="ticks">
  <legend>{{t "Shape"}}</legend>
  <label class="tick"><input type="radio" name="shape" checked><span>{{t "Sharp // a shape"}} <small>{{t "Straight edges, tiles side by side"}}</small></span></label>
  <label class="tick"><input type="radio" name="shape"><span>{{t "Round // a shape"}} <small>{{t "Soft corners, tiles apart"}}</small></span></label>
</fieldset>
```

### File button

- **Use it:** For something that is on the device of the person. The page names what was chosen before it is sent.
- **Also called:** upload, attach, browse, import
- **Not for:** A text that people can paste (long text field).
- **Write it:** A &lt;label class="btn"&gt; around the real field, which has class sr-only. webkitdirectory takes a folder. Any other file field fails a test.
- **Keys:** Space opens the window of the system.
- **Heard:** The words of the button and how the browser says that it picks files.

```html
{{/* At rest */}}
<label class="btn"><input class="sr-only" type="file" name="files" multiple>{{t "Choose files"}}</label>
{{/* A folder */}}
<label class="btn"><input class="sr-only" type="file" name="files" webkitdirectory multiple>{{t "Choose a folder"}}</label>
```

### Fold

- **Use it:** For a block that some people want out of the way every day. The choice is saved as a preference.
- **Also called:** accordion, collapse, disclosure
- **Not for:** Something that is opened once (a <details> with a link button).
- **Write it:** Dot is (list label id preference folded). The part with that id has is-folded while it is folded.
- **Keys:** Enter or Space folds or opens it.
- **Heard:** The label, “button” and “expanded” or “collapsed”.

```html
{{/* Open */}}
{{template "fold" (list (t "Totals") "totals" "home.totals" false)}}
{{/* Folded */}}
{{template "fold" (list (t "Totals") "totals" "home.totals" true)}}
```

### Day picker

- **Use it:** To jump to a day in a long history.
- **Also called:** calendar, date picker
- **Not for:** A day everybody knows by heart, such as a birthday (three text fields).
- **Write it:** Dot is a dayPick. day.js draws the calendar, with the first day of the week and the order of a date from the language. A day can also be written, with or without the marks between the numbers, so nobody depends on the calendar.
- **Keys:** Arrow keys a day or a week; Page Up and Page Down a month, with Shift a year; Home and End the ends of the week; Enter goes there; Esc closes it.
- **Heard:** “Go to a day, dialog”, then each day whole, such as “Sunday, November 22, 2026”.

```html
{{/* At rest */}}
{{template "day-pick" .}}
```

### Steps

- **Use it:** Between neighbours of the same kind: weeks, subagents, matches.
- **Also called:** pagination, previous, next
- **Not for:** Pages of a list with a known end (Previous and Next as words).
- **Write it:** Icon buttons in a .steps. At an end, a &lt;span class="btn btn-icon is-off"&gt; keeps the place, so the other button does not move.
- **Heard:** The name of the row, then “Previous week, link” and “Next week, link”. The end that is off is left out.

```html
{{/* Both ways */}}
<nav class="steps" aria-label="{{t "Move through time"}}">
  <a class="btn btn-icon" href="#" aria-label="{{t "Previous week"}}" title="{{t "Previous week"}}">{{template "i-left"}}</a>
  <a class="btn btn-icon" href="#" aria-label="{{t "Next week"}}" title="{{t "Next week"}}">{{template "i-right"}}</a>
</nav>
{{/* At the end */}}
<nav class="steps" aria-label="{{t "Move through time"}}">
  <a class="btn btn-icon" href="#" aria-label="{{t "Previous week"}}" title="{{t "Previous week"}}">{{template "i-left"}}</a>
  <span class="btn btn-icon is-off" aria-hidden="true">{{template "i-right"}}</span>
</nav>
```

### Question

- **Use it:** Before an action that destroys something or cuts somebody off.
- **Also called:** dialog, modal, confirm, prompt, alert
- **Not for:** Anything that can be undone. Do it, and offer the way back.
- **Write it:** Put data-confirm on the form or on one of its buttons. The question names the thing and says what happens. The dialog repeats the words of the button. A script asks with window.ask(question, yes, danger). confirm(), alert() and prompt() fail a test.
- **Keys:** Tab stays inside the question; Enter presses the button with the focus, which is Cancel at first; Esc cancels.
- **Heard:** “Alert dialog” and the question, then “Cancel, button”.

```html
{{/* On a form */}}
<form method="post" data-confirm="{{t "Revoke {device}? Its token stops working and it can no longer send sessions." "device" .}}">
  <button class="btn btn-danger" type="submit">{{t "Revoke"}}</button>
</form>
```

### Text to copy

- **Use it:** For a token, a command or an address that belongs in another window.
- **Also called:** clipboard, code, command, token
- **Not for:** A text that people only read.
- **Keys:** Enter or Space copies it, or selects it where the browser does not let a page copy; Ctrl+C or ⌘C copies what is selected.
- **Heard:** The text, “Copy, button”, and then “Copied” or how to copy it by hand.

```html
{{/* At rest */}}
{{template "copy" .}}
{{/* The browser does not copy */}}
<div class="copy">
  <code>{{.}}</code><button class="btn" type="button" data-copy>{{t "Copy"}}</button>
  <p class="note">{{t "The browser did not let this page copy. The text is selected: press Ctrl+C."}}</p>
</div>
```

## Forms

| To | Use |
| --- | --- |
| make or change one thing | [Form in a dialog](#form-in-a-dialog) |
| ask for a value that the server checks | [Field of a form](#field-of-a-form) |
| do something in two to four steps | [Stages](#stages) |
| change one thing that stays | [Setting](#setting) |
| read what something is set to, and change one of it | [Values](#values) |
| find people, teams or agents by name | [Chooser](#chooser) |

### Form in a dialog

- **Use it:** For a few fields. A button on the page says what it makes and leads to the form. With its data-dialog the form comes over the page. Without scripts, and in a new tab, it is a page.
- **Also called:** modal, create, new, edit, rename, invite
- **Not for:** A yes or no (question). A form that is always open inside a list.
- **Write it:** The page of the form holds one .form with the title first. dialog.js fetches it, sends its form, and follows a redirect. An answer with a .form in it takes the place of the last one, so what went wrong has to be inside, which is how problems, a next step and a text to copy once arrive. Answer 422 with what was typed when a value is wrong. data-close closes it, and data-after is where to go then. is-wide gives it more room.
- **Keys:** Tab stays inside the dialog; Enter sends the form; Esc closes it, and the focus is back on the button.
- **Heard:** “Dialog” and its title, then the field with the focus.

```html
{{/* The button that opens it */}}
<a class="btn btn-primary" href="#" data-dialog>{{template "i-plus"}}{{t "New token"}}</a>
{{/* The form */}}
<section class="form">
  <h1>{{t "New token"}}</h1>
  <p>{{t "Let another program read your analytics. A token cannot change anything."}}</p>
  <form method="post" action="#">
    {{template "form-field" .}}
    <div class="btn-row"><button class="btn btn-primary" type="submit">{{t "Create token"}}</button><a class="btn btn-quiet" href="#" data-close>{{t "Cancel"}}</a></div>
  </form>
</section>
{{/* The answer comes in its place */}}
<section class="form" data-after="#">
  <h1>{{t "Copy your new token"}}</h1>
  <p>{{t "It is not shown again."}}</p>
  {{template "copy" .}}
  <div class="btn-row"><a class="btn btn-primary" href="#" data-close>{{t "Done"}}</a></div>
</section>
{{/* Wide */}}
<section class="form is-wide">
  <h1>{{t "Settings"}}</h1>
  {{template "stages" (list (t "Settings") .)}}
</section>
```

### Field of a form

- **Use it:** In every form that can come back with a problem. It ties the hint and the problem to the field.
- **Also called:** input, select, label, hint, server error
- **Not for:** A row of filters (filter row).
- **Write it:** Dot is a formField. Choices make it a dropdown, Kind is the type of the input or "long". Fields are required unless Optional.
- **Heard:** The label, the hint, and “invalid” with the problem.

```html
{{/* With a hint */}}
{{template "form-field" .}}
```

### Stages

No screen has it yet.

- **Use it:** At the top of a form that is too long for one screen, or where a step takes time.
- **Also called:** wizard, stepper, onboarding, progress
- **Not for:** One screen that fits. Going to the previous or next of many (steps).
- **Write it:** Takes (list name []stage). newStages(1, …) opens the second. A URL on a stage that is done leads back to it. Where it is narrow only the open one keeps its words.
- **Heard:** A list with its name, “done” before what is done, and “current step”.

```html
{{/* At the start */}}
{{template "stages" (list (t "Settings") .)}}
{{/* On a phone */}}
<div style="width: 320px">{{template "stages" (list (t "Settings") .)}}</div>
```

### Setting

- **Use it:** In Settings: what it is on the left, its control on the right, several on one sheet. A choice saves at once.
- **Also called:** preference, row, option
- **Not for:** Making something new (form in a dialog).
- **Write it:** The &lt;p&gt; is one line, and only where the name does not say it. Alpine's setting() saves a choice and says so in the role="status".
- **Heard:** The control with its aria-label, and “Saved” after a change.

```html
{{/* Several on a sheet */}}
<section class="sheet">
  <div class="setting">
    <div class="setting-about"><h3>{{t "Time window"}}</h3><p>{{t "What each page shows until you choose another window there."}}</p></div>
    {{template "pick-one" (list "window" (t "Default window") .)}}
  </div>
  <form class="setting" method="post" action="#">
    <div class="setting-about"><h3>{{t "Reset preferences"}}</h3></div>
    <button class="btn btn-danger" type="submit">{{t "Reset"}}</button>
  </form>
</section>
```

### Values

No screen has it yet.

- **Use it:** For values that seldom change and are each changed in a dialog: the name of an organization, the place of a store.
- **Also called:** details, properties, name and value, edit
- **Not for:** A choice that saves at once (setting). Values that nobody changes (facts).
- **Write it:** Dot is a valueRow, in a &lt;dl class="values"&gt; on a sheet. Value is a text, or template.HTML for a tag or an avatar.
- **Heard:** The name, the value, and the action with the name.

```html
{{/* On a sheet */}}
<section class="sheet"><dl class="values">{{range .}}{{template "value-row" .}}{{end}}</dl></section>
```

### Chooser

- **Use it:** To assign or to hand over. It has the face and the name, and a search over names and notes.
- **Also called:** combobox, people picker, assign, assignee, search, popover
- **Not for:** A few words without faces (dropdown).
- **Write it:** Dot is a chooser. With Post it sends the choice at once, without it is a field of the form around it. OnlyFace leaves the name out, for a card. For nobody, give an option with an empty Value and avatar("icon", "person"). With Many it takes several in an order: a link with data-chooser opens it from its page, each press is sent alone with “on”, and the answer is the chooser again. Foot is what comes after choosing, and the focus never goes there by itself.
- **Keys:** Enter, arrow keys or a letter open it; Letters search; Arrow keys move through what was found; Enter takes it. Of several, it takes it or gives it back, and the list stays open; Tab of several, goes to what comes after the list; Esc closes it, and the focus is back on the button.
- **Heard:** “Combo box”, its label and who is chosen, then each option. Of several, also who comes in which order, after each press.

```html
{{/* At rest */}}
{{template "chooser" .}}
{{/* Several, in an order */}}
<a class="btn" href="#several" data-chooser>{{t "Assign agents"}}</a>
<template id="several">{{template "chooser" .}}</template>
```

## People and things

| To | Use |
| --- | --- |
| recognize somebody at a glance | [Avatar](#avatar) |
| show who is in it without a list | [Stack of avatars](#stack-of-avatars) |
| see who or what there is, and act on one | [Table of things](#table-of-things) |
| keep the rare actions of a row out of sight | [Row menu](#row-menu) |
| begin where nothing was made yet | [Blank page](#blank-page) |

### Avatar

- **Use it:** Before the name of a person, a team, an organization or an agent. The color comes from the name, so it is the same everywhere.
- **Also called:** profile picture, initials, face, team, organization
- **Not for:** Without the name nearby, except in a stack or in the top bar.
- **Write it:** avatar takes the kind and the name, then is-small, is-large or the agent that runs behind an agent with a name of its own. In Go it is avatar("person", name). "icon" draws a thing without a face.
- **Heard:** Nothing. The name beside it is read.

```html
{{/* A person */}}
{{avatar "person" .}} {{.}}
{{/* A team */}}
{{avatar "team" .}} {{.}}
{{/* An organization */}}
{{avatar "org" .}} {{.}}
{{/* An agent */}}
{{avatar "agent" .}} {{displayAgent .}}
{{/* An agent with a name */}}
{{avatar "agent" . "codex"}} {{.}}
{{/* A thing */}}
{{avatar "icon" "key"}} {{t "App tokens"}}
{{/* Small */}}
{{avatar "person" . "is-small"}} {{.}}
{{/* Large */}}
{{avatar "person" . "is-large"}}
{{/* The eight colors */}}
{{range .}}{{avatar "person" .}} {{end}}
```

### Stack of avatars

No screen has it yet.

- **Use it:** In a row or on a card, where the names are one step away.
- **Also called:** avatar group, assignees, members
- **Not for:** Where people need the names (table of things).
- **Write it:** Dot is a faces. newFaces(label, all, 3) shows three and counts the rest, and never writes “+1”.
- **Heard:** The label and every name.

```html
{{/* Three */}}
{{template "faces" .}}
{{/* On a sheet */}}
<div class="sheet">{{template "faces" .}}</div>
```

### Table of things

- **Use it:** For people, teams, tokens, agents. The name leads to the page of the thing, if it has one, and the whole row with it. Two or three short columns, then the menu.
- **Also called:** members, teams, tokens, list, rows, admin
- **Not for:** Numbers to compare (table). Sessions and projects, which have lists of their own.
- **Write it:** A thing has a Face, a Name, and maybe a URL, a Note below it, and a Tag that says what is not usual. On a narrow screen the columns become a second line, with data-name before the value. With more than ten rows, put a find box above the table. One single action is a button in .things-end instead of a menu.
- **Heard:** A table with its heads. Each row starts with the name.

```html
{{/* Rows with a menu */}}
<div class="sheet things">
  <table>
    <thead><tr><th>{{t "Name"}}</th><th>{{t "Sessions"}}</th><th>{{t "Last used"}}</th><th><span class="sr-only">{{t "Actions"}}</span></th></tr></thead>
    <tbody>{{range .}}<tr>
      <th scope="row">{{template "thing" .Row}}</th>
      <td data-name="{{t "Sessions"}}">{{.Sessions}}</td>
      <td data-name="{{t "Last used"}}">{{.Used}}</td>
      <td class="things-end">{{template "row-menu" .Menu}}</td>
    </tr>{{end}}</tbody>
  </table>
</div>
{{/* To find one */}}
<div class="sheet things">
  <input class="input input-find" type="search" data-find-in="#members tbody" placeholder="{{t "Find a project"}}" aria-label="{{t "Find a project"}}" autocomplete="off">
  <table id="members"><tbody>{{range .}}<tr data-find="{{.Row.Name}}"><th scope="row">{{template "thing" .Row}}</th><td>{{.Used}}</td></tr>{{end}}</tbody></table>
</div>
```

### Row menu

No screen has it yet.

- **Use it:** At the end of a row, and beside the title of the page of that thing, for two actions or more.
- **Also called:** actions, kebab, overflow, more, dots
- **Not for:** The main action of a page (button). One single action, which can be a button.
- **Write it:** Dot is a rowMenu. An item leads to a URL, in a dialog with Dialog, or sends Fields to Post after the question in Confirm. What cannot be undone is Danger and comes last.
- **Keys:** Enter or Space opens it; Esc closes it.
- **Heard:** “Actions for” and the name, then each action.

```html
{{/* Closed */}}
{{template "row-menu" .}}
```

### Blank page

- **Use it:** In place of a table of things that has no rows. The main action of the page moves here from the title.
- **Also called:** empty state, zero state, first use, onboarding
- **Not for:** A search or a filter without results (empty).
- **Write it:** Dot is a blank. The title says what is missing, one sentence says what it is good for, and the button makes the first one.
- **Heard:** “Heading level 2”, the sentence and the button.

```html
{{/* With its first step */}}
{{template "blank" .}}
```

## Page

| To | Use |
| --- | --- |
| say what a page is about | [Page head](#page-head) |
| hold a chart, a table or a list | [Sheet](#sheet) |
| say why there is nothing, and what to do next | [Empty](#empty) |
| say how something ended | [Notice](#notice) |
| mark a kind, a count or a state | [Tag](#tag) |
| list what is known about one thing | [Facts](#facts) |

### Page head

- **Use it:** At the top of every page: one h1 that is a sentence or a name, the main action of the page at its end, then the filter row or the tabs.
- **Also called:** title, header
- **Not for:** A part of a page (sheet head).
- **Write it:** Give the title room for two lines. A .head-line puts something small on the same line, and .head-action at its end. A .head-note is one short line, only where the title does not say it.
- **Heard:** “Heading level 1”. The skip link lands just before it.

```html
{{/* A title */}}
<header class="head"><h1>{{t "Settings"}}</h1></header>
{{/* With its main action */}}
<header class="head">
  <div class="head-line"><h1>{{t "App tokens"}}</h1><a class="btn btn-primary head-action" href="#" data-dialog>{{template "i-plus"}}{{t "New token"}}</a></div>
  <p class="head-note">{{t "Let another program read your analytics. A token cannot change anything."}}</p>
</header>
{{/* The page of one thing, with tabs */}}
<header class="head">
  <div class="head-line">{{avatar "person" .Name "is-large"}}<h1>{{.Name}}</h1><a class="btn head-action" href="#">{{template "i-pencil"}}{{t "Rename"}}</a>{{template "row-menu" .Menu}}</div>
  {{template "tabs" (list .Name .Views)}}
</header>
{{/* With a choice beside it */}}
<header class="head">
  <div class="head-line"><h1>{{n .Count "{n} session|{n} sessions"}}</h1>{{template "choices" (list (t "Show the work as") .Views)}}</div>
</header>
{{/* The names of the layouts */}}
<div class="stack">
  <div class="pair pair-wide-left"><section class="sheet">{{template "sheet-head" (list (t "Projects"))}}</section><section class="sheet">{{template "sheet-head" (list (t "Models"))}}</section></div>
  <div class="with-aside"><section class="sheet">{{template "sheet-head" (list (t "Activity"))}}</section><aside class="aside"><section><h2>{{t "Tools"}}</h2><p class="note">{{t "No tool calls recorded."}}</p></section></aside></div>
</div>
{{/* One sheet where two would stand */}}
<div class="pair is-alone"><section class="sheet">{{template "sheet-head" (list (t "Projects"))}}</section></div>
```

### Sheet

- **Use it:** Around everything that is not a title or a control. Its head says what it shows and what that counts.
- **Also called:** card, box, surface, panel
- **Not for:** A sheet inside a sheet. A card that is pressed as a whole.
- **Write it:** sheet-head takes (list title note). A sheet sets the colors of the controls on it.
- **Heard:** “Heading level 3”, then the note.

```html
{{/* With its head */}}
<section class="sheet">{{template "sheet-head" (list (t "Latest sessions") (t "Without subagents."))}}{{template "sessions-list" .}}</section>
{{/* Empty */}}
<p class="sheet empty">{{t "No sessions from this device in this window."}}</p>
```

### Empty

- **Use it:** Whenever a list, a sheet or a page has nothing to show. A page always offers the next step.
- **Also called:** empty state, no results
- **Not for:** Something that did not load (notice).
- **Write it:** nothing takes (list sentence pageFilters) and offers to clear the filters only when some are on. none-started is for a window in which only earlier sessions ran.
- **Heard:** The sentence and its link.

```html
{{/* A page without filters */}}
{{template "nothing" (list (t "No projects match.") .)}}
{{/* Only earlier sessions ran */}}
{{template "none-started" (t "No session started here in this window.")}}
{{/* A small part of a page */}}
<p class="empty">{{t "Nothing in this window."}}</p>
{{/* A note under a list */}}
<p class="note">{{t "No tool calls recorded."}}</p>
```

### Notice

- **Use it:** After an action, or where a part did not load. It says what happened and what to do. What a program answered is folded below it.
- **Also called:** alert, message, error, warning, toast, banner
- **Not for:** Advice that is always there (note), or a problem with one field (text field).
- **Write it:** role="status" for good news, role="alert" for bad. reason takes the text that the server answered. When a part of a page does not load, feedback.js shows its own notice with Try again.
- **Heard:** The text at once, because of its role.

```html
{{/* It worked */}}
<p class="notice" role="status">{{t "Device updated."}}</p>
{{/* It did not */}}
<p class="notice is-bad" role="alert">{{t "Your preferences did not load."}} <a href="#">{{t "Try again"}}</a></p>
{{/* In a form */}}
{{template "went-wrong" .}}
{{/* With what the server answered */}}
<div class="notice is-bad" role="alert"><p>{{t "The app tokens did not load."}} <a href="#">{{t "Try again"}}</a></p>{{template "reason" .}}</div>
```

### Tag

- **Use it:** Beside a name, one or two words. kindBadge draws the kinds of a session with their explanation in a balloon.
- **Also called:** badge, label, pill
- **Not for:** Something to press (chip or button).
- **Heard:** Its words, as part of the sentence it stands in.

```html
{{/* A kind */}}
{{kindBadge "goal"}}
{{/* Something is wrong */}}
<span class="tag is-bad">{{t "Revoked // a token or a device"}}</span>
{{/* A count that is new */}}
<span class="tag is-on">3</span>
{{/* The four kinds */}}
{{range .}}{{kindBadge .}} {{end}}
```

### Facts

- **Use it:** For names and values that are read and not compared: a device, a session, a request.
- **Also called:** description list, details, metadata
- **Not for:** Numbers that matter (figures), or the same facts about several things (table).
- **Heard:** Each name with its value, as a description list.

```html
{{/* At rest */}}
<dl class="facts"><dt>{{t "Hostname"}}</dt><dd>{{.Host}}</dd><dt>{{t "Device ID"}}</dt><dd class="mono">{{.ID}}</dd></dl>
```

## Lists and figures

| To | Use |
| --- | --- |
| show the numbers that matter | [Figures](#figures) |
| rank names by one number | [Bars](#bars) |
| compare several numbers per name | [Table](#table) |
| list sessions | [List of sessions](#list-of-sessions) |
| tell what was done on a day | [Day](#day) |
| list projects | [List of projects](#list-of-projects) |
| pick one of many things and see it beside the list | [Side list](#side-list) |

### Figures

- **Use it:** Up to four per row, under the filter row. As figure-choices, pressing one redraws the page by it.
- **Also called:** stats, metrics, numbers, KPI
- **Not for:** More than eight numbers (table), or a number that needs its history (chart).
- **Write it:** figures takes a []figure. (figure label value note) builds one inside a template. A figure without a value is left out.
- **Heard:** Each name, its value, the change and the note. As choices they are links, and “current” on the one that is on.

```html
{{/* To read */}}
{{template "figures" .}}
{{/* To choose by */}}
{{template "figure-choices" .}}
```

### Bars

- **Use it:** For up to about ten names in order of size. .strip is one bar cut into its parts.
- **Also called:** bar chart, progress, ranking
- **Not for:** Change over time (chart), or more than two numbers per name (table).
- **Write it:** Dot is a []barRow, with Percent of the largest. A longer list is &lt;ul class="bars" data-more="8"&gt; around bar-row. .is-danger colors bars of something bad.
- **Heard:** A list with each name and its number. The bar itself is not read.

```html
{{/* At rest */}}
{{template "bars" .}}
{{/* Something bad */}}
<div class="is-danger">{{template "bars" .}}</div>
{{/* Very many */}}
<ul class="bars" data-more="5">{{range .}}{{template "bar-row" .}}{{end}}</ul>
{{/* One bar in parts */}}
<div class="strip" role="img" aria-label="{{range .}}{{.Title}}. {{end}}">{{range .}}<span class="{{.Land}}" style="flex-grow: {{.Percent}}" data-tip aria-label="{{.Title}}"></span>{{end}}</div>
```

### Table

- **Use it:** For rows with the same three or more columns.
- **Also called:** grid, columns, sort
- **Not for:** Sessions and projects, which have lists of their own.
- **Write it:** Numbers have class n. data-sort lets the names of the columns sort it, by data-worth where the text does not. A wide table stands in a .table-scroll. A bar and its number share a .bar-cell.
- **Keys:** Enter or Space on the name of a column sorts by it, and again turns the order.
- **Heard:** A table with its heads, and “sorted descending” on the column it goes by.

```html
{{/* To sort */}}
<div class="sheet table-scroll"><table class="table" data-sort>
  <thead><tr><th>{{t "Project"}}</th><th>{{t "Tokens"}}</th><th class="n">{{t "Sessions"}}</th><th class="n">{{t "Spend"}}</th></tr></thead>
  <tbody>{{range .}}<tr><th><span class="swatch {{.Land}}"></span>{{.Name}}</th><td class="bar-cell" data-worth="{{.Percent}}"><i class="bar" style="width: {{.Percent}}%"></i><span>{{.Tokens}}</span></td><td class="n">{{.Sessions}}</td><td class="n">{{.Spend}}</td></tr>{{end}}</tbody>
</table></div>
```

### List of sessions

- **Use it:** Everywhere sessions are listed, so that they have the same columns. dated-sessions adds the date and the project, for lists that mix them.
- **Also called:** feed, history, rows
- **Not for:** Anything that is not a session.
- **Write it:** Build the rows with newSessionLine, and inPlace for the dated ones. session-cells are the cells alone, for a row that is another element. The columns fold by the width of the list, not of the window.
- **Keys:** Enter opens the session.
- **Heard:** One link per session, with its time, title, agent, length, tokens and spend.

```html
{{/* Of one day and project */}}
<div class="sheet">{{template "sessions-list" .}}</div>
{{/* Mixed */}}
<div class="sheet">{{template "dated-sessions" .}}</div>
{{/* In a narrow place */}}
<div class="sheet" style="max-width: 360px">{{template "sessions-list" .}}</div>
```

### Day

- **Use it:** On Home and on the page of a project: the name of the day, its figures and its sessions.
- **Also called:** timeline, log
- **Write it:** An entry of &lt;ol class="days"&gt;. The link after a list says how many sessions are left, in a .day-rest.
- **Heard:** The day as a heading, its figures, then the list.

```html
{{/* At rest */}}
<ol class="days"><li class="day">
  <header class="day-head">
    <h2><a href="{{.URL}}">{{.Label}}</a> <span>{{.Full}}</span></h2>
    <p class="day-figures">{{range .Figures}}<span><b>{{.Value}}</b> {{.Unit}}</span>{{end}}</p>
  </header>
  {{template "sessions-list" (index .Places 0).Works}}
  <p class="day-rest"><a href="{{.URL}}">{{n 4 "{n} more|{n} more"}}</a></p>
</li></ol>
<p class="days-more"><a class="btn" href="#">{{t "Show earlier days"}}</a></p>
```

### List of projects

- **Use it:** Everywhere projects are listed with their figures. project-sorts is a head whose names sort the list.
- **Also called:** rows
- **Not for:** A few names to go to (plate or side list).
- **Write it:** projects-list goes by sessions. A list by another measure has its own .project-list with role="table" and a name, and data-by says which figure is set strong.
- **Keys:** Enter on the name opens the project, on the number of sessions its sessions.
- **Heard:** A table with its heads, and each project as a row that begins with its name.

```html
{{/* At rest */}}
{{template "projects-list" .}}
{{/* One item, by hours */}}
<div class="project-list" data-by="hours" role="table" aria-label="{{t "Projects"}}">{{template "project-head"}}{{range .}}{{template "project-row" .}}{{end}}</div>
{{/* A head that sorts */}}
<div class="project-list" role="table" aria-label="{{t "Projects"}}">{{template "project-sorts" .}}</div>
```

### Side list

- **Use it:** Beside the content, for profiles, devices or projects. .is-quiet sets those apart that were not used.
- **Also called:** master and detail, sidebar
- **Not for:** Views of the same thing (tabs).
- **Write it:** Dot is a sideItem. Mark is the logo of an agent, Land the color of a project, Note a second line.
- **Heard:** A list of links with name and number, and “current” on the open one.

```html
{{/* At rest */}}
<ul class="side-list" style="max-width: 300px">{{range .}}{{template "side-item" .}}{{end}}</ul>
{{/* Set apart */}}
<ul class="side-list is-quiet" style="max-width: 300px">{{range .}}{{template "side-item" .}}{{end}}</ul>
```

## Data and color

| To | Use |
| --- | --- |
| show change over time | [Chart](#chart) |
| say which project something belongs to | [Colors of projects](#colors-of-projects) |
| show where a project lies among the others | [Small map](#small-map) |
| show counts by day or by hour | [Relief](#relief) |
| say what a color, a figure or an icon stands for | [Balloon](#balloon) |
| name an agent | [Agents](#agents) |
| fill the ground of a page without a session | [Sign-in map](#sign-in-map) |
| say what a tool of an agent does | [Tools](#tools) |

### Chart

- **Use it:** For one measure over hours, days or weeks, whole or split into up to about seven series.
- **Also called:** graph, plot, line, area
- **Not for:** A ranking (bars), or a single number (figures).
- **Write it:** A handler builds a charts.Spec and the template takes (list plot name id). Series are colored by s1 to s8, or by the classes of a region. The legend stands above it and picks a series out. legend-names is for a card that is a link as a whole.
- **Keys:** Left and Right move the line from point to point; Home and End the first and the last point; Esc closes the balloon.
- **Heard:** The name of the chart, then each point with its values. “Show as table” has the same data as a table.

```html
{{/* Several series */}}
<section class="sheet">
  {{template "sheet-head" (list (t "Regions over time") .Bucket)}}
  {{template "legend" .Legend}}
  {{template "chart" (list .Chart.Plot (t "Work over time by region") "regions")}}
</section>
{{/* One series */}}
{{template "chart" (list .Plot (t "Sessions over time") "one")}}
{{/* Few points */}}
{{template "chart" (list .Plot (t "Sessions over time") "few")}}
{{/* Empty */}}
{{template "chart" (list .Plot (t "Sessions over time") "none")}}
{{/* Names without swatches to press */}}
{{template "legend-names" .}}
```

### Colors of projects

- **Use it:** Wherever a project is named or drawn. A region has a family of tints and each project a tone in it, the same on every page.
- **Also called:** swatch, plate, region
- **Not for:** Anything that is not a project or a region. A kind or a state has a tag.
- **Write it:** families.land(place) returns the classes, such as f3 t2. plate is a name on its color, swatch a small square before a name.
- **Heard:** The name. A color says nothing by itself.

```html
{{/* Plates */}}
{{range .}}<a class="plate {{.Land}}" href="#">{{.Name}}</a> {{end}}
{{/* Pointed at */}}
<a class="plate {{.Land}}" href="#">{{.Name}}</a>
{{/* Swatches */}}
{{range .}}<span class="swatch {{.Land}}"></span> {{.Name}} {{end}}
```

### Small map

- **Use it:** In the head of a project. The large map is the page of projects.
- **Also called:** treemap
- **Not for:** Reading amounts, because it has no text.
- **Heard:** Each area with its name and amount.

```html
{{/* At rest */}}
<div style="max-width: 300px">{{template "minimap" .}}</div>
```

### Relief

- **Use it:** For a grid of days or hours. Six tints above zero, each from a round number, so one huge day leaves the others readable.
- **Also called:** heatmap, legend, calendar of the year
- **Not for:** Naming a project (colors of projects).
- **Write it:** newRelief(peak) makes the scale, level(n) the tint. The grid takes one Tab stop, and arrow keys move between its cells.
- **Keys:** Arrow keys move between cells; Home and End its ends.
- **Heard:** The name of the grid, then each cell with its date and count.

```html
{{/* The scale */}}
{{template "relief-key" (list (t "Sessions from // before a scale: 1, 3, 10") .)}}
```

### Balloon

- **Use it:** Where something has no words of its own, or its words are cut.
- **Also called:** tooltip, hint, title, popover
- **Not for:** Something people need to know in order to go on. Not everybody sees a balloon.
- **Write it:** title is all it needs. data-tip with an aria-label opens it at once, and the text in data-tip is set in bold. tips.js draws it, so the browser never shows its own.
- **Keys:** Tab opens it on a block, an icon or anything with data-tip; Esc closes it.
- **Heard:** The aria-label or the title. The balloon itself is not read twice.

```html
{{/* On an icon */}}
<button class="btn btn-icon" type="button" aria-label="{{t "Open repository"}}" title="{{t "Open repository"}}">{{template "icon-github"}}</button>
{{/* On a color */}}
<div class="strip" style="width: 200px"><span class="{{.Land}}" data-tip="{{.Name}}" aria-label="{{.Name}} {{.Value}}"></span></div>
{{/* On a text */}}
<span title="{{t "Sessions left open for 12 hours or more"}}">{{t "Hours"}}</span>
```

### Agents

- **Use it:** The logo stands wherever the name of an agent stands.
- **Also called:** logo, brand, Claude Code, Codex
- **Write it:** agentMark in Go or in a template. The page carries the drawings once, in agent-marks. An agent without a logo gets its first letter.
- **Heard:** The name. The logo is hidden from it.

```html
{{/* Every logo */}}
{{range .}}<p>{{agentMark .}} {{displayAgent .}}</p>{{end}}
```

### Sign-in map

- **Use it:** Behind the box of the pages for signing in and for a new device.
- **Also called:** login, background
- **Not for:** Any page with work on it.
- **Heard:** Nothing. It is an ornament.

```html
{{/* At rest */}}
{{template "gate-map"}}
```

### Tools

- **Use it:** Before the name of a tool in a transcript. The eleven kinds are in tool_calls.go.
- **Also called:** tool calls, icons
- **Write it:** Dot is the kind of a render.ToolCall.
- **Heard:** Nothing. The name of the tool follows.

```html
{{/* Every kind */}}
{{range .}}<p>{{template "tool-icon" .}} {{.}}</p>{{end}}
```

## Running agents

| To | Use |
| --- | --- |
| list what agents were asked to do | [Run](#run) |
| see from every page that an agent waits | [What needs you](#what-needs-you) |
| answer an agent, or look at what it changed | [Something that needs you](#something-that-needs-you) |
| choose where, who and how an agent works | [Settings of a run](#settings-of-a-run) |

### Run

- **Use it:** For runs one under the other, in the columns that sessions have.
- **Also called:** task, job, state
- **Not for:** Sessions (list of sessions).
- **Write it:** Dot is a runLine. Its state is a tag: filled when the run waits for its owner, red when it went wrong. A run that is just done has none.
- **Keys:** Enter opens the run.
- **Heard:** One link per run, with its time, project, title, state, agent, machine, length and spend.

```html
{{/* At rest */}}
<ol class="lines is-dated">{{range .}}{{template "run-line" .}}{{end}}</ol>
{{/* Only the state */}}
{{template "run-status" .}}
```

### What needs you

- **Use it:** In the bar at the top, once.
- **Also called:** inbox, notifications, badge
- **Write it:** Dot is a barNote, and barNote in bar.go fills it. Without anything there is no link. agents.js keeps it up to date.
- **Heard:** A link: “3 need you”.

```html
{{/* At rest */}}
{{template "bar-note" .}}
```

### Something that needs you

- **Use it:** In the inbox, and at the top of what it is about.
- **Also called:** question, permission, approve, allow, answer, review
- **Not for:** A question of the panel before something that cannot be undone (question).
- **Write it:** Dot is a need. One press answers a single question, and Enter sends only what somebody wrote. agents.js sends the form and keeps a draft while the page changes. The page of what it is about leaves On out.
- **Heard:** Who asks and about what, the question, then the answers as buttons.

```html
{{/* A question */}}
{{template "need" .}}
```

### Settings of a run

- **Use it:** In the form that starts a run. freedoms, how much the agent may do, stands alone too.
- **Also called:** composer, model, effort, permissions
- **Write it:** Dot is a composer. agents.js draws it again when a choice changes what else can be chosen. options fills a select from a []option. no-enter comes first in a form that only its own buttons send, so that Enter in a field does nothing.
- **Heard:** Each field with its label, then “Access” and three radio buttons with what they mean.

```html
{{/* At rest */}}
<form class="sheet">
  {{template "no-enter"}}
  {{template "run-settings" .}}
</form>
{{/* Access */}}
{{template "freedoms" .}}
```

## Boards

| To | Use |
| --- | --- |
| show a task on a board | [Card](#card) |
| read a task and decide about it | [Open card](#open-card) |
| show what agents changed, and take it or leave it | [Changes to decide about](#changes-to-decide-about) |
| make an agent, and say what it does | [Agents that people make](#agents-that-people-make) |
| turn one thing on or off at once | [Switch](#switch) |
| say that a form is behind | [Saved by somebody else](#saved-by-somebody-else) |

### Card

- **Use it:** In a column of a board.
- **Also called:** task, ticket, issue, kanban
- **Write it:** Dot is a cardLine. It has one line for what the card needs or who works on it. boards.js moves the cards of a .board.
- **Keys:** Enter opens the card; Space picks it up and puts it down; Arrow keys move it.
- **Heard:** The title as a link, what it needs as a link, then a button with those who are assigned.

```html
{{/* It waits for an answer */}}
<ol class="board-cards" style="max-width: 280px">{{template "board-card" .}}</ol>
```

### Open card

- **Use it:** Over its board, or alone on a phone.
- **Also called:** task, detail, comments, assign
- **Write it:** Dot is a cardPage. Each part of it is drawn again by itself when something changes.
- **Heard:** The title as a heading, what waits for an answer, the changes, what happened and a field to write, then who works on it.

```html
{{/* It waits for an answer */}}
{{template "card" .}}
```

### Changes to decide about

- **Use it:** On a run and on a card.
- **Also called:** diff, patch, review, merge
- **Write it:** Dot is a changesView. Can shows the buttons, otherwise Settled says what became of the changes. Lines have a number and a sign, so color is never alone.
- **Keys:** Enter or Space folds or opens a file.
- **Heard:** How many files and lines, each file with a table of its lines, then the buttons. The first one names the branch.

```html
{{/* To decide */}}
{{template "changes" .}}
```

### Agents that people make

- **Use it:** On the pages of agents.
- **Also called:** bot, persona, roster
- **Write it:** crew-starters takes a []starterView, crew-who an agentForm, crew-how a crewHow and work-word a workLine. HTMX draws crew-how again when the program changes.
- **Heard:** Links with names and what each is for. The settings are fields with labels, then three radio buttons.

```html
{{/* To begin with */}}
{{template "crew-starters" .}}
{{/* Face, name and role */}}
<form class="crew-form">{{template "crew-who" .}}</form>
{{/* What it runs on */}}
{{template "crew-how" .}}
{{/* At work */}}
{{template "work-word" .}}
```

### Switch

- **Use it:** Where the change holds as soon as it is pressed, such as the skills of an agent.
- **Also called:** toggle, on, off
- **Not for:** A field of a form with a Save button (checkbox).
- **Write it:** A checkbox with role=switch and .switch in a form with data-send and data-now. When it cannot be saved it goes back, and a message says why.
- **Keys:** Space turns it on or off.
- **Heard:** Its name, “switch”, and on or off. After it is saved, that too.

```html
{{/* On and off */}}
<div class="btn-row"><input class="switch" type="checkbox" role="switch" aria-label="small-steps" checked> <input class="switch" type="checkbox" role="switch" aria-label="release-notes"></div>
```

### Saved by somebody else

- **Use it:** Above a form, when somebody else saved the same thing in the meantime.
- **Also called:** conflict, version
- **Write it:** Dot is a theirs, from newTheirs. The form keeps what was written.
- **Heard:** An alert with who saved what, then a button that shows their text.

```html
{{/* At rest */}}
{{template "crew-theirs" .}}
```
