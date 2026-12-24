# Components and tokens: prosa-panel

The shared pieces of the panel. A screen is built from them and adds only
what no other screen has.

| Piece | Markup | Style | View type |
| --- | --- | --- | --- |
| [Controls](#controls) | plain HTML with a shared class | `css/controls.css` | `choice`, `pageFilters` |
| [Page and content](#page-and-content) | `templates/components.html` | `css/components.css` | `components.go` |
| [Charts](#charts) | `templates/charts.html` | `css/charts.css` | `charts.Plot` |

[parts.md](parts.md) has each of them with its states and the markup to copy, and a
panel with the dev login draws them at `/design`. This page has the rules behind them.
[design-system.md](design-system.md) says how the two stay true.

`cohesion_test.go` fails when a control has none of the shared looks, when a style
has no user, when the browser would draw a field, and on a color that is no token.

---

## Tokens

`assets/css/tokens.css` holds every color, size and duration. Component
styles use the tokens and never literal colors.

### Themes

`<html data-theme>` picks the palette. The catalog is `Themes` in
`theme.go`:

| Id | Name | Light or dark |
| --- | --- | --- |
| `atlas` | Atlas (default) | light |
| `atlas-night` | Night map | dark |
| `almanac` | Almanac | dark |
| `colorblind` | Colorblind | dark |
| `light` | Light | light |
| `nord` | Nord | dark |
| `solarized-dark` | Solarized Dark | dark |
| `solarized-light` | Solarized Light | light |
| `dracula` | Dracula | dark |
| `gruvbox` | Gruvbox | dark |
| `high-contrast` | High Contrast | dark |
| `system` | System | follows the OS |

Each theme sets four groups of color:

| Tokens | Used for |
| --- | --- |
| `--bg`, `--bg-elev-*`, `--text-*`, `--divider`, `--accent`, `--ok`, `--warn`, `--danger` | page, text and controls |
| `--chart-1` to `--chart-8` | chart series |
| `--fam-0` to `--fam-8`, `--land-warm`, `--land-cool` | [regions and projects](#region-and-project-colors) |
| `--relief-0` to `--relief-6` | [counts by day or hour](#relief) |

Atlas and Night map set all of them by hand. The other themes mix the last
two groups from their own chart palette.

### Shapes

`<html data-shape>` sets corners, gaps and the typeface, apart from the
theme. Every theme works with both.

| | Sharp (default) | Round |
| --- | --- | --- |
| Typeface | Overpass | Nunito |
| Control radius | 3 px | 17 px |
| Map tile radius | 0 | 13 px |
| Gap between tiles | 2 px | 5 px |
| Bubble radius | 3 px | 20 px |

### Type and space

- Text: 13, 14, 15 (body), 17, 20, 27 and 34 px, as `--text-xs` to
  `--text-2xl`.
- Overpass Mono for IDs, code and the raw transcript.
- Weights come from `--w-regular`, `--w-medium` and `--w-bold`, because the
  two typefaces need different values for the same emphasis.
- Space: 4, 8, 12, 16, 24, 32, 48 and 72 px, as `--space-1` to `--space-8`.
- Columns of a list: `--w-clock`, `--w-stamp`, `--w-length`, `--w-amount`,
  `--w-money` and `--w-ago` fit the longest time, length, amount or price of a
  language. They start wide and are narrower where a language needs less. The clock
  is measured in both shapes, because the typeface of Round is wider in English.
- Motion: 90 ms and 160 ms. `prefers-reduced-motion` turns it off.
- Controls are `--control` tall: 34 px, and 40 px on phones.

### Surfaces

A control takes its color from the surface under it. A container that paints a
surface sets `--btn`, `--btn-hover` and `--hover`, and controls only read
them. The same button is light on the page and a step darker on a sheet.

### Contrast

Text reaches 4.5:1 on everything it is set on, in every theme: surfaces, tags,
notices, and the plates, tiles and blocks of all region colors, at rest and
pointed at. `--link`, `--good` and `--bad` are the accent, `--ok` and `--danger`
mixed with the text color until they do. A region turns paler when pointed at
(`--land-hover`), because its name is set on it. `tokens_test.go` reads the
style sheets and measures all of them.

Fonts are self-hosted `woff2` files with their licenses beside them in
`assets/fonts/`.

---

## Controls

Every control has the same height, type size and corner. Pick one by what it
does:

| To | Use | Class or template |
| --- | --- | --- |
| do something | button | `.btn` |
| do the one main thing of a page | primary button | `.btn .btn-primary` |
| do something that cannot be undone | danger button | `.btn .btn-danger` |
| do something small beside a title | quiet button | `.btn .btn-quiet` |
| step back and forward | icon buttons side by side | `.steps` with `.btn .btn-icon` |
| act or unfold inside running text | link button | `.link-btn` |
| pick one of a few values | segments | `choices`, or `named-choices` with its name in front. `pick-one` in a form |
| move between views of a page | tabs | `tabs` |
| pick one of many values | dropdown | `<select class="input">`, whose list [`select.js`](#dropdowns) draws |
| pick several values | menu | `.menu`, drawn by [`filters`](#filter-row) |
| type | input | `.input`, inside `.field` when it has a label |
| narrow a list by name | find box | `find-project`, or `.input .input-find` |
| remove a filter | chip | `.chip` |
| put a table in the order of a column | the name of the column | `<table data-sort>` |
| fold a part of a page and remember it | button with an arrow | `fold` |
| go to a date | day picker, whose calendar `day.js` draws | `day-pick` |
| ask before something that cannot be undone | a question | `data-confirm` on the form or the button |
| say yes or no, or choose with an explanation | checkbox or radio button | `.tick`, several in `.ticks` |
| pick files or a folder | file button | `<label class="btn">` around an `.sr-only` file field |
| write an amount | number field | `<input class="input" type="number">` |
| take a text elsewhere | text to copy | `copy` |
| offer two or three actions together | button row | `.btn-row` |
| pick the language on the login page | links with the name of each in itself | `.gate-languages` |
| make or change one thing | a form in a dialog | `.form` on a page of its own, opened by a link with `data-dialog` |
| ask for a value that the server checks | field of a form | `form-field` |
| change one thing that stays | setting | `.setting` on a sheet |
| keep the rare actions of a row out of sight | row menu | `row-menu` |

Three states look the same everywhere: the pointer darkens the surface, the
current segment is filled with the text color, and focus is a 2 px ring in the
accent. A button that cannot be used now is faded with no surface.

A control answers at once. A press moves it by a pixel in Sharp and shrinks it in
Round. While the server works on it, it pulses (`.is-used`) and a line runs along
the top of the page (`is-waiting`). When a part of a page does not load,
`feedback.js` shows a notice with **Try again**. Small links have 6 px of room
around them that take the click too. The first Tab of a page shows **Skip to the
content**.

Every text a control shows goes through `t`, `n` or `rich`, as
[`languages.md`](languages.md#writing-a-text) says. Leave room for words a third
longer than in English.

A form says what is wrong below the field, and the message goes once the value is
right. A question names the thing and what happens to it, repeats the words of the
button, and starts on **Cancel**.

A form in a dialog is a page first. `dialog.js` fetches that page, shows its `.form`
over the one that is open, and sends it. The server answers as it does without
scripts: a redirect when it is done, status 422 with the same form when a value is
wrong, or another `.form` for the next step. What was typed stays, and the problem
stands by its field.

`.tag` marks a kind, a count or a state, and is not a control. `.notice` says
how an action ended.

### Controls with a look of their own

| Control | Why |
| --- | --- |
| Message header and "Processed" line in a [transcript](#transcript) | they belong to the bubbles, whose look is settled |
| Tool call in a [transcript](#tool-calls) | a line of the conversation, one of hundreds |
| [Calendar blocks](#calendar-blocks) and dates | their size and color are the data |
| Map tiles and bands | the same |
| Swatch in a [legend](#charts) | it keeps the series that it colors picked out |
| Face of an agent over a board | it is the agent, and it shows only its cards or is dragged onto one |
| Settings of a new agent in one line | the line is a sentence, and the button at its end opens it |
| Tab bar at the bottom on phones | it is reached by thumb, so it is taller and always in view |

---

## Page and content

A page is a title, its controls and then blocks. The title starts at the same
height on every page. Blocks are 16 px apart, and sections 32 px.

| Class | Lays out |
| --- | --- |
| `.page` | the column of content and its margins |
| `.head` | the title with the filter row or the tabs below. `.head-action` is the main action at its end, and `.head-note` one short line |
| `.stack` | sheets one under the other |
| `.pair` | two sheets side by side |
| `.with-aside` | content with short lists on the right |
| `.sheet` | the surface under every chart and table |
| `.day` | a day and what was done on it |

These templates fill it:

| Template | Draws |
| --- | --- |
| `sheet-head` | the title of a sheet and what it counts |
| `figures` | numbers to read, each with its change and a note |
| `figure-choices` | the same numbers when choosing one redraws the page |
| `delta` | the change from the window before |
| `bars` | a ranked list with a bar and a value per row |
| `legend` | the names and totals of a chart's series |
| `side-item` | an entry of a list beside the content |
| `avatar` | a person, a team, an organization or an agent, in a color made from the name |
| `faces` | a stack of avatars |
| `thing` | the name of a row in `.things`, the table for people, teams and tokens |
| `blank` | what a page is for before the first thing is made, with the button that makes it |
| `stages` | the two to four steps of something |
| `went-wrong` | that something was not done, inside the form or above the page |
| `sessions-list`, `dated-sessions` | sessions, one per line. The second adds the date and the project |
| `projects-list` | projects, one per line, by their sessions. It is made of `project-head` and `project-row`, and `project-sorts` is a head whose names sort them |
| `repo` | the link to a repository |
| `nothing` | why a page is empty and how to widen it |
| `reason` | what a program answered, folded below a notice |

An avatar takes one of the eight chart colors, mixed like the land of a theme
(`--land-mix`) so that its letters stay readable. People are round in Round
(`--radius-face`). Region colors stay with projects.

Two headers stand apart. A project's page and an open session are about one
place, so their header is filled with the project's color.

A session has the same columns in every list: time, title, agent, length,
tokens and spend. Narrow lists fold them into one line under the title, with the
marks beside the title. A list without room for a title beside its columns takes
the width where they fold. Where the agent's name has no room, its icon stands
alone. In the list of Sessions the project's color fills the cell that names it,
because that list is read by project.

---

## Region and project colors

A project has the same color on every screen. The color says where the work
happened, so nothing else uses these tokens.

- A **region** gets one of eight families. A new region takes the least used
  one. Sessions with no project are neutral.
- A **project** gets a tone inside its region's family.
- Both are saved under the `atlas.families` preference and stay as assigned.

`families.land(place)` returns the classes, such as `f3 t2`, and `--land`
carries the color inside the element. Three marks use it:

- **plate**: the project's name on its color;
- **swatch**: a small square before a name;
- **tile**, **band** and **block**: areas on the map and the calendar.

---

## Relief

Tints for counts: the year on Home and the punch card on Insights. There are six tints above zero. Each one starts at a round number
about the same factor above the last, so one huge day leaves the others
readable. `relief-key` names the measure and prints where each tint starts.

A relief takes one tab stop. The arrow keys move between its cells, `Home` and
`End` go to its ends, and each cell reads out its date and count.

---

## Balloons

`tips.js` says in a balloon what a block, a figure or an icon stands for. It
reads the `title` of any element, or the `aria-label` of one with `data-tip`,
so markup needs nothing else. While the pointer is on an element its `title`
is empty, also when the focus comes to it, so the browser shows neither that one
nor the one of a parent.

- On a block of color (the maps, reliefs, the strip of a day, the calendar)
  and on an icon it opens at once. On text it waits for 120 ms, and on a row
  of a list for 400 ms, so a passing pointer opens nothing.
- It stays closed when the element already shows the same text whole.
- A balloon of a project has the project's color. Its tail touches the block,
  or follows the pointer over a block larger than 130 px.
- `data-tip` holds the part of the text to set in bold. What comes after goes
  to a second paragraph, which shows whole. A text without one ends after eight
  lines. In a window lower than its text, a balloon is as wide as it needs.
- Blocks, icons and everything with `data-tip` open it when the focus arrives
  by key. The first `Esc` closes that balloon, or the one of a chart, and the
  next one what is behind it.
- It follows its element: new words replace the old ones, and it goes when the
  element does.

---

## Measures

Sessions, hours, tokens and spend, in this order on every page that has them.
Home and Projects draw them with `figure-choices` (`?by=`), and the other pages
with `figures`.

**Sessions**, **tokens** and **spend** belong to the moment a session started.

**Hours** are the time covered by sessions, cut at the edges of the window, the
day or the hour they are shown for. A session that was already running counts
from the edge. Two sessions that run at once count once. When hours are split
by project or region, time that several share is divided between them, so the
parts add up to the whole. A session that lasts 12 hours or more was left open
and adds none. A page whose window has only hours of earlier sessions says so,
and its lists show hours in the place of sessions.

**Change** reads "about the same" below half a percent. Above ten times it is
left out, because the history starts there. Tone follows meaning: more flagged
sessions is bad, more spend is neutral.

---

## Dropdowns

Every dropdown is a plain `<select class="input">` in the template, inside `.field`
or with an `aria-label`. `select.js` puts a button over it and draws the list as a
menu of the site, in every browser and on phones. The select keeps the value, so
forms, `required`, `hx-get` and scripts that listen for `change` work as usual.

- **Two to four short values that fit side by side** are segments, which show every
  choice at once.
- **Groups** come from `<optgroup>`. A list of more than ten has a find box.
- **Keys**: the arrows, `Enter` or `Space` open it, letters lead to an option,
  `Enter` or `Tab` takes it, and `Esc` leaves the value as it was.
- **Phones** show the list at the bottom of the screen, under the name of the field.
- **A missing choice** opens its list when the form is sent.
- **A browser without the Popover API** shows its own list, and the form works the same.
- A first option with an empty value is the hint of a `required` select, such as
  "Choose a team", and is left out of the list.
- A script that sets `value` itself needs nothing more. The select shows it.

`<datalist>` is not used, because the browser draws its list.

---

## Filter row

`filters.html` draws it for every data page from a `pageFilters`.

- **Window**: `12h`, `7d`, `30d`, `1y` and `all`, as links.
- **Menus**: one per dimension, with checkboxes, **Apply** and **Clear**. They
  list what ran in the window. Device has every device, and Kind every kind. A
  menu with one option is left out. The button names the current choice, and only
  the dimension on phones while nothing is chosen. Long menus have a search box.
- **Chips**: one per active filter. Each removes itself, and **Clear all**
  removes the rest.

It is a plain GET form, so every filtered page is a link.

---

## Charts

A handler builds a `charts.Spec`, `Spec.Plot()` lays it out, and the `chart`
template draws it as inline SVG:

```go
charts.Spec{
    Type: "line", RegionFill: true, Height: 280,
    Labels:   days,
    Datasets: []charts.Dataset{{Name: "tokens", Values: perDay, Class: "s1"}},
}
```

```html
{{template "chart" (list .Tokens.Plot "Tokens over time" "tokens")}}
```

- Two forms: stacked areas and stacked columns. Fewer than three points are
  always columns.
- In Sharp, areas join their values with straight lines and columns are
  square. In Round, areas curve and columns have round tops. A curve goes
  through every value and stays between each two neighbours, and so do the
  thickness of a layer and the total of a stack.
- `Class` colors a series: `s1` to `s8` for chart colors, or region classes.
- Text is HTML over the SVG, so it keeps its size at any width.
- An agent has the same color on every page (`agentColors`). A model has the
  same one across the Models page.
- Steps of the scale have as many digits as it takes to tell them apart.
- `charts.js` adds a line that follows the pointer or the arrow keys, and a
  tooltip with every series at that point.
- Pointing at a name in the legend picks its series out, and pressing its swatch
  keeps it. A card that is a link as a whole has `legend-names` with no swatch to
  press.
- **Show as table** opens the same data as a table.

`charts.html` also has `relief-key`, the scale of a relief, and `minimap`, the
map with no text, for orientation.

---

## Map

`buildMap` lays projects out as a treemap, grouped by region, and the
template places the tiles by percentage.

- Tiles too small to read join a tile for the rest of the region. Regions
  too small for a frame share one.
- A name is set at the largest size that fits without cutting a word.
  `fitLabel` measures it with Overpass's own widths.
- Areas are compressed: ten times the measure is drawn four times larger.
  The note below says so and links to true areas.

---

## Calendar blocks

`calendar_blocks.go` turns sessions into blocks: stretches of work on one
project. Overlapping blocks share the column in lanes, and small neighbours
merge. A block with one session is a link. One with more is a button that
opens its list as a native popover.

---

## Lists

- **Long lists** (`data-more="8"`) show the first rows and a button for the
  rest.
- **Find as you type** (`data-find-in`) filters a list by name and says when
  nothing matches.
- **Session row**: time, title, kinds, subagents, agent with its mark, length,
  tokens and cost, in the same columns wherever sessions are listed.
- **Session title**: the first prompt with commands, tags and boilerplate
  removed. A title with nothing written by a person is set quieter
  (`is-tool`).

---

## Fleet

The layout of Profiles and Devices: a list of `side-item` on the left that
picks one and stays in view, and the detail beside it. With one entry there is no
list. Each agent has a mark, drawn in
`icons.html` and used wherever a session names its agent.

---

## Transcript

The open session's conversation. Turns are grouped on the server by
`render.GroupTurns`.

- **Your turns** sit on the right in the project's color, as plain text.
  Boilerplate that agents inject is taken out: a slash command becomes a
  chip, and the rest folds into named blocks below. A turn taller than
  560 px opens short, with **Show the whole message**.
- **The agent's turns** sit on the left, rendered as Markdown. Raw HTML in a
  model's answer never reaches the page as markup.
- **[Tool calls](#tool-calls)** in a row form a group, and
  [subagents](#subagents-in-the-transcript) a card.
- **Thinking** folds into a quiet "Processed" line.
- Between turns more than 30 seconds apart, a divider says how long the work
  took.
- The row above a message folds it, and **Collapse all** folds every one.

All of it runs on a fixed number of delegated listeners in `transcript.js`,
so a transcript with thousands of turns stays responsive.

### Tool calls

`tool_calls.go` reads each call from the name of the tool and what it returned,
which is what a transcript keeps of it. A tool belongs to one of eleven kinds
(command, read, edit, search, web and so on), whatever the agent calls it. The
kind gives the icon and its color.

- A call is one line: icon, tool, what it was about, length and time. That is
  the file and its folder for an edit, the query for a web search, and the first
  line of the output for the rest, in the mono face. It opens to all of the
  output that is kept.
- A call that failed carries a tag with the reason, such as `exit 1`.
- Up to three calls in a row stand open. A longer run folds into its counts,
  such as "11 edits, 5 commands, 1 read", with a tick per call in the color of
  its kind. A failed call has a taller red tick.

### Subagents in the transcript

Subagents started one after the other share a card in the project's color. Its
head has how many started, the model when all share one, the time from the first
start to the last end, and the tokens. Each row has the subagent's agent, name,
task, duration, tokens and cost, and a bar on the shared time axis. A row opens
that session in place.

- **Its report** opens to what the subagent answered, as formatted text.
- A subagent that the agent could not start says why, whole, tagged "not
  started". An answer of more than one line opens below the rows.
- Claude Code and Grok Build name the session of a subagent. Codex names only
  the task, so its session is the child that began within two seconds of the
  call. Each must be clearly the nearest to the other, and a session that another
  call at that moment names is not up for that. The launch of a subagent, which
  goes by the start of the session, and its report, which goes by the end, both
  open it. A row without a sure session has no link, and neither has a call in Grok
  Build without a name, because all calls there have the time of the session. For a
  call that goes by time, the calls up to 4.5 seconds around it decide that, and a
  page reads 40 turns more than it shows on either side for it. Where the transcript
  goes on after those and they do not reach further than 4.5 seconds, such a row has
  no link there.
- When some sessions are missing, the head says how many there are, such as
  "2 of 3 found", and names no model. Its totals are from those. With none there
  are no totals, and the rows are plain names.
- A Codex subagent, and a fork in Claude Code, starts with a copy of its parent's
  history. When all calls of a card are from there, its head says so. In a card with
  new calls too, each copied one has a tag. The rows are plain names. In Codex that
  is every call in the first two seconds. In Claude Code it is one that started a
  subagent, without a name or with the name of a session older than the open one,
  and a call that failed is only "not started".

---

## Runs

`runs.html` has the parts that the runs, a run and the inbox share.

- `run-line` is a run in a [list](#lists), in the columns of sessions. Its state
  is a `.tag`: filled when it works or needs you, red when it went wrong. A run that
  is just done has none.
- `bar-note` leads from the bar to what waits for the person, with how much there
  is.
- `need` is one thing that waits: who and about what, the question, and what settles
  it. `run-ask` is the form in it. The answers to a single question are `.answer`, a
  button with a number and a second line. Several questions are lists of options. A
  permission shows the whole command and says what **Always allow** covers. On the
  page of a run it has a background of `--accent`.
- `freedoms` is **Can read**, **Can edit** and **Full access** with what they mean
  here. In a reply it is `.seg`.
- `.run-file` folds the changes of a file. Lines have a number, a sign and a
  background of `--ok` or `--danger`, so color is never alone. A long line scrolls
  inside its file.
- `.run-pulse` is a dot that breathes while an agent works.

Pages with `data-live` keep up by themselves. `agents.js` asks for the page again
when `/events` has news, and replaces only the `[data-part]` that are different. A
part that somebody types in stays. A part with `data-grows` gets only what is new,
so the transcript does not jump. The
[other rules](../architecture/panel.md#pages-that-keep-up-by-themselves) are with the
scripts.

---

## Boards

`card.html` has the parts of a card, `board.html` the columns and `boards.css` their look.

- `.board-card` is a card in a column: title and number, then why it waits (`.tag`)
  or what an agent does now (`.run-pulse`), then the [faces](#faces) of its agents,
  comments and cost. A line without anything to say is left out. The whole card opens
  it, and the text on it is found by **Find a card**.
- `.board-grip` opens the columns to move it to. It shows on hover and on focus, and
  always on a touch screen, where a card is not dragged.
- While a card is moved, `.is-lifted` marks its place, and with the mouse `.is-ghost`
  follows the pointer. Every step is said in `#board-said` for screen readers.
- `.board-tile` is a board in a list, with a bar (`.board-bars`) of its columns.
- `card-needs` is a card in **Needs you** on the Agents page, with its question to
  answer right there.
- `.card-seat` is an agent on a card and what it does. `.card-choose` picks who works
  on it and in which order, as one menu for each agent.
- A comment is a `.bubble`, as in the [transcript](#transcript). Everything else that
  happened is a `.card-event`, one quiet line.

---

## Faces

`{{face .Face .RunsOn}}` draws an agent that somebody made: one of twelve drawings
on one of eight chart colors, with the mark of what it runs on in the corner. Without
the second value there is no mark. `--face` sets the size, from 20 to 96 px. The name
always stands beside it, so a face is hidden from screen readers.

- `.crew-draw` and `.crew-colors` choose one. They are radio buttons, so the arrow
  keys move through them.
- `.skill-bring` takes a folder with a file button, or dropped on its sheet.

---

## Subagent axis

`branches.go` lays the parent and its subagents on one time axis. Each row
has the title, start, duration and a bar. The parent is on top, and the open
one is marked.

---

## Cost labels

| Label | Meaning |
| --- | --- |
| `$1.20` | calculated from every request |
| `~$1.20` | estimated from the session's total tokens |
| `$1.20 (partial)` | some tokens have no known price |
| `n/a` | no price at all |

A total keeps the weakest label of its parts.
