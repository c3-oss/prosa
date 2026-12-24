# Architecture: panel

How `prosa-panel` is built internally. For the user-facing screens and
visual design see [`../panel/`](../panel/). For deployment see
[`../self-hosting.md`](../self-hosting.md).

## What the panel is

A small server-rendered web app:

- **Go** + `html/template` (stdlib), no templ.
- **`embed.FS`** — every HTML, CSS, JS, and image asset ships inside the
  binary. There is no build step, no `node_modules`, no bundler.
- **HTMX** for partial swaps: the open session, transcript pages, earlier
  days on Home.
- **Alpine.js** (~44 KB) for the few parts with local UI state: transcript
  search and the Settings pickers.
- **Charts, map and calendar laid out in Go.** `internal/panel/charts` turns
  a chart spec into SVG paths, and the map and the calendar are positioned
  HTML. `assets/charts.js` adds the tooltip. Everything is colored by CSS
  classes, so a theme change needs no redraw.
- **SSE** for the count of new and changed sessions, and for runs at work.
- **Connect-Go client** to talk to `prosa-server`. The panel does not touch
  Postgres or S3 directly.

The panel is single-binary distributable. `go build ./cmd/prosa-panel`
produces a runnable artifact with all assets embedded.

## Entry point

`cmd/prosa-panel/main.go` is thin. It calls `panel.New(cfg)` and
`Serve(ctx)`, both defined in `internal/panel/`.

```
cmd/prosa-panel/main.go                 thin entrypoint
└─ internal/panel/server.go             http mux, route registration, view parsing
   ├─ internal/panel/handlers_*.go      one file per page or feature
   ├─ internal/panel/session_index.go   sessions kept in memory
   ├─ internal/panel/charts/            chart specs and their SVG layout
   ├─ internal/panel/render/            markdown and turn grouping
   ├─ internal/panel/rpc/client.go      Connect clients for the server's services
   ├─ internal/panel/session/           cookie signing
   ├─ internal/panel/language.go        the language of a request
   ├─ internal/i18n/                    words, numbers and dates of each language
   ├─ internal/panel/templates/         HTML templates via embed.FS
   ├─ internal/panel/assets/            JS, CSS, fonts via embed.FS
   └─ internal/panel/config.go          env-driven configuration
```

## Configuration

Env-driven, no CLI flags. The full list is in
[`../self-hosting.md`](../self-hosting.md). Highlights:

- `PROSA_PANEL_LISTEN_ADDR` (default `:8080`)
- `PROSA_PANEL_SERVER_URL` (default `http://localhost:7070`)
- `PROSA_ADMIN_TOKEN` — used to talk to the server as the owner
- `PROSA_PANEL_OAUTH_GH_CLIENT_ID`, `PROSA_PANEL_OAUTH_GH_SECRET`
- `PROSA_PANEL_PUBLIC_URL` — for OAuth callback construction
- `PROSA_PANEL_COOKIE_KEY` — HMAC key, ≥ 32 bytes hex
- `PROSA_PANEL_COOKIE_SECURE` — `true` behind HTTPS
- `PROSA_OWNER_EMAILS` — CSV whitelist
- `PROSA_PANEL_DEV_LOGIN` — dev bypass; loud warning on boot

## HTTP shape

Stdlib `net/http` and `http.ServeMux`. There is no third-party router
(chi, gorilla, gin). Connect-Go RPC is used only on the **client** side to
talk to `prosa-server`.

Routes (current MVP cut), all served from the same mux:

**Public:**
- `GET /healthz`
- `GET /login` — `?lang=` picks the language before there is an owner
- `GET /oauth/github/callback`
- `POST /dev-login` (only when `PROSA_PANEL_DEV_LOGIN` is set)
- `GET /assets/*` — embedded static assets

**Gated by session cookie:**
- `GET /` — Home: measures, the last year and the work, as a log or on a
  calendar (`?view=`)
- `GET /calendar` — redirects to the calendar on Home
- `GET /sessions` — the session list with search, filters, sort and pages
- `GET /sessions/<id>` — the open session (HTMX partial). A browser that
  navigates to it is sent to `/sessions?session=<id>`;
  `/sessions/<id>/turns?before=N` returns earlier turns
- `GET /projects` — the map of projects and the list by region
- `GET /projects/<slug>` — one project or folder
- `GET /boards` — goes to the board that was open last, or shows how to begin
- `GET` and `POST /boards/new` and `/boards/<board>/settings` — the name of a board and where
  its agents work. `POST /boards/<board>/delete`
- `GET /boards/<board>` — a board. `?all=yes` shows more than the last 30 cards in
  Done
- `GET` and `POST /boards/<board>/new` — a new card, with its agents. `?column=` says where
- `GET /boards/<board>/<number>` — the board with a card over it. With HTMX or
  `?only=card`, the card alone
- `GET` and `POST /boards/<board>/<number>/assign` — the list of agents, and one of them on
  or off. The answer is the list again. It starts nobody
- `GET` and `POST /boards/<board>/<number>/edit` and `/limits`
- `POST /boards/<board>/<number>/<action>` — `start`, `stop`, `move`, `comment`, `keep`,
  `branch`, `discard` or `remove`
- `GET /inbox` — what waits for a person, of runs and cards. `/inbox/count` is the count in
  the bar
- `GET /agents` — the agents that people made
- `GET` and `POST /agents/new` — a new one. `?from=<starting point>` and `?copy=<id>` fill it
  in. `/agents/new/how` has models, efforts and profiles again, after the program changed
- `GET /agents/<id>` — its cards. `/instructions`, `/skills` and `/settings` show and save one
  part each, `/assign` gives it a card, and `POST /remove` deletes it. `?version=<n>` has
  earlier instructions
- `GET /agents/skills` and `/agents/skills/<name>`, also with `?version=<n>`
- `GET` and `POST /agents/skills/new` and `/agents/skills/<name>/edit` — the text of a skill.
  `/files` takes a folder, `/back` saves an earlier version again, and `/remove` deletes it
- `GET /agents/runs` — all runs, and `/agents/runs/<id>` one of them
- `GET` and `POST /agents/runs/new` — the form that starts a run. `?session=<id>` goes on with
  a session, `?again=<run>` fills in an earlier run and `?change=<run>` changes a saved one.
  The form sends along what the machine allowed when it was drawn, and nothing starts if
  that changed since. `/agents/runs/settings` has its choices again, after one changed
- `POST /agents/runs/<id>/<action>` — `reply`, `answer`, `start`, `stop`, `keep`, `branch`,
  `discard` or `delete`
- `GET /agents/machines`, `/agents/machines/new` and `POST /agents/machines/<id>/forget`
- `GET /insights` — one finding per topic
- `GET /insights/<topic>` — `time`, `spend`, `models`, `tools`,
  `delegation` or `issues`
- `GET /profiles` — every agent profile, or the one that `?agent=` and
  `?profile=` name
- `GET /devices` — one device with its activity (`?device=`) and the list of all
- `POST /devices/<id>/rename`
- `POST /devices/<id>/revoke`
- `GET /settings` — the list of Settings with its first page. `settingsGroups` holds the
  entries, and `settingsRoutes` serves each at `/settings/<id>` for whoever may see it
- `GET /settings/appearance`, `GET /settings/app-tokens` and `GET /settings/account`
- `GET /settings/app-tokens/new` and `POST` to the same address — the form for a token,
  and the answer that shows it once
- `POST /settings/app-tokens/revoke`
- `POST /settings/theme`, `POST /settings/shape` and `POST /settings/language` —
  save the look and the language
- `GET /settings/language` — a page that the back button brings back asks here
  whether its language changed
- `POST /settings/window` — save the owner default time-window preference
- `POST /settings/keep` — save how Home shows the work and what is folded there
- `POST /settings/reset` — reset panel UI preferences
- `GET /design`, `GET /design/<part>` and `GET /design/window/<part>` — the [gallery of
  parts](../panel/design-system.md), only with the dev login. The last is drawn in a
  frame of the gallery, so it is the one address that the panel itself may frame
- `GET /raw/<id>?offset=N` — raw transcript chunk (HTMX fragment)
- `GET /cli/authorize` — CLI login confirmation (session required)
- `POST /cli/authorize/approve` — approve CLI device, redirect to localhost callback
- `POST /logout` — clear the panel session and what the browser stored
- `GET /events` — SSE stream (proxied from the server)

Note: `/sessions` (exact) and `/sessions/<id>` (subtree prefix) coexist
on the stdlib `http.ServeMux` — list vs. detail are independent
patterns, longest-match first. Don't tighten the registration without
keeping both alive.

Each handler:

1. Validates the session cookie (when gated).
2. Reads sessions from the index and reports from the cache, which talk to
   the server via Connect.
3. Renders one of the pre-parsed templates.
4. Writes the result to `http.ResponseWriter`.

## Data

### Session index

`session_index.go` keeps the session list in memory. The server reports
offer no hours, and no tokens or spend by project, so the pages add those up
from the index. Every page uses the same sums, so their figures agree.

- It loads the sessions of a window on the first request that needs them. A
  page waits only until its own window is in.
- A list longer than a page is cut into stretches of time that are read side by
  side. In a stretch each page begins after the last session of the one before
  (`after_id`). A session pushed meanwhile may be missing, and no other one can
  be, so a load ends with a look for what was pushed since it began.
- Then every page asks the server what was pushed since the last look
  (`synced_since`) and puts it in place, whenever the session started. Pages
  within one second share a look. The times are the server's (`as_of`).
- One page of changes is from one moment, and several may not be: a session
  pushed between them can be missing. Such a look is followed by one for what was
  pushed since it began, until that fits in a page, or three times at most. A look
  goes back a minute and brings the parents too, so it takes several pages when
  more than a thousand of both come together in a minute. A session may then show
  as it was until the next look.
- A server that does not know `after_id` repeats a page when all thousand
  sessions of it started at the same moment and more follow. The load then fails
  and says so.
- A session dated ahead of the clock is in memory and shows when its time comes.
- When the server fails, memory stands in for up to 5 minutes.
- Every 6 hours it loads the full list again in the background.
- `warm` fills it when the panel starts: the last 65 days first, then all there
  is. It tries again every 30 seconds while the server fails. The server dates a
  session that came without a time to the year 1, and that one is in memory for
  its family.

What is in memory is a `sessionList`: the sessions and which one started which.
The parent that a session names decides its family. Whether a session is an
orchestrator follows from that and not from what the server says of it, so a
family fits together also when its members were read at different moments. A
search and an open session are read when they are asked for, and show the parent
and the kinds that the server has. Sessions that name each other in a loop stand
alone in the lists, and link to each other when they are open.

A change makes a new list, and an old one stays as it is. A page takes one list
and adds everything up from it, so its rows, figures and totals fit together
also while sessions are pushed. Home asks for its window and the year, or an
older day, in one read.

`fact` is one session. A window is a `selection`: the sessions that started in
it, and the part inside it of those already running. `tally` adds up sessions,
tokens, spend and hours. Sessions, tokens and spend come from the first group,
and hours from both. Hours are the union of the time covered. A session that
lasts 12 hours or more adds none, so a page loads 12 hours before its window.
When nothing started in the window and work went on, the page measures by hours.

`places.go` maps a session to its **place**: the repository of its remote,
or the folder it ran in. A place belongs to a **region**: the repository
owner or a home folder. Its slug is its address and never names two places:
`owner/repo`, `host/owner/repo` outside GitHub, a path below home, or a path
after `-/` for any other folder. The port of a host is left out, because a
forge serves one repository over SSH and over HTTPS on different ports.

`local_time.go` has the first moment of a date, the next day and the next hour
in the local zone. Every moment belongs to one day, which lasts until the next
one starts. Every page takes days and hours from there, so they stay right where
the clock changes, also when it repeats or skips midnight.

Lists, charts, the punch card and the calendar name the day of a moment with
`localDay`, so a session is on the same day everywhere. A date in full, in a
tooltip, is the one the clock showed. A time that the clock shows twice is
written with its zone (`wall`). The calendar has 24 hours a day, and work that
ends in a repeated hour is drawn as long as it ran. A date that a zone skipped
leaves its square empty, and a week has seven days that exist.

`device_names.go` maps device IDs to names. Links and filters carry the ID. A
device without a given name goes by its hostname. A link with a name means every
device of that name, unless it is the ID of one: `withDevices` puts their IDs in
the request before a page reads it, so the menu, the list, the reports and every
link of the page mean the same devices. The Sessions list also redirects to the
address with the IDs. A session opened there builds its links from the address
of the page, so they mean the devices of the list, whatever is renamed
meanwhile.

### Report cache

`report_cache.go` keeps the analytics reports that Insights and the project
pages read. One request for a report runs at a time, and everyone who needs it
waits for that one. A report is fresh for one minute. After that it is shown
while a new one loads, for up to 15 minutes in short windows and 12 hours in
the longest.

A report can be older than the index, so a rate takes both of its numbers from
the report: `error_rates` has the flagged sessions of a model, how many of
its sessions were checked, how many were checked in all, also when none is
flagged, and the latest flagged ones for the list. Which sessions that list has,
their order and their times are the report's too. The rest of a row comes from the
index while its session still matches the filters. The report brings the window
before it too (`compare_since`), counted at the same moment. The length of sessions and the figures of Delegation come from
the index alone. The tools of a project come from one report with its exact
remotes and folders (`projects` in the request), where an empty name stands for
the sessions without a project.

The panel keeps the last 256 reports. A selection without sessions loads none
ahead of the click.

`error_rates`, `projects`, `compare_since`, `synced_since` and `after_id` belong
to the server's API, so the server is updated before the panel, or together with
it.

### Order of a list

The Sessions feed comes from the index in every order, so each order lists the
same sessions. `sortFacts` orders all of them before the page is cut. Sessions
without a value come last, and equal ones go from the newest to the oldest and
then by ID, so pages neither repeat nor skip a session.

A search runs on the server, which puts the best matches first. It runs once per
page. All matches come in one answer, so a push cannot move one while they are
read. The filter menus wait up to two seconds for the index and then list what is in memory.

### Figures of a session

A row stands for a session and the subagents under it, at any depth
(`foldSubagents`). It shows their number, and its tokens and cost include them.
The subagents are those that match the page's filters, so rows add up to the
figures above them, and one that started on a later day still counts in the row
of its session. The session kind picks which sessions are listed, not which
subagents count.

`lineage` knows the parent of every subagent in memory. A subagent counts for
the nearest session above it that is in the list, also when the one between them
is filtered out. Sessions that name each other as parent stand alone: in memory
they have no parent, so every list takes them for the owner's. The list keeps the
parent each named, and works the families out again after every change.

The day log on Home splits work by project and day, and its rows add up to
both. A row there has only the subagents that started in the same project on the
same day, and the others are rows of their own.

`standing` keeps a list to one row for each piece of work: a subagent is a row
only where no session in the list stands for it. A block of the calendar names
the sessions that ran on its day, so a subagent that worked past midnight without
its session is named itself. `ranks` answers the same for every block of a
calendar after one walk over its sessions.

A block counts the sessions and subagents that worked in it, on that project and
that day. Its rows have the figures of whole sessions, so a row may count
subagents that the block does not.

In lists where each subagent is a row too, a session shows its own figures: the
feed with subagents, a search, and the flagged sessions. An open session shows
its own as well.

## Templates

`internal/panel/templates/` contains the HTML files. Static assets
(JS, CSS, fonts) live in `internal/panel/assets/` and are embedded
separately:

```go
// internal/panel/assets/embed.go
//go:embed *.js *.css css fonts
var FS embed.FS
```

`server.loadViews()` parses each page as its own template tree on top of the
shared files, so the `content` and `side` blocks of two pages never collide.
There is one set of views for each shape and language, parsed when it is first
used, because the functions that write words belong to a language. Handlers
execute a view by name.

Shared by every page:

- `base.html` — the bar, the main area and the slot of the open session.
- `components.html` — the parts every screen is built from. Their view types
  are in `components.go`.
- `filters.html` — the filter row and its chips.
- `charts.html` — charts, the scale of a relief and the small map.
- `calendar.html` — the calendar on Home.
- `side_panel.html`, `raw_chunk.html` — the open session and its raw
  transcript.
- `icons.html` — icons and the marks of the agents.
- `runs.html` — what the Agents page and a run share.
- `card.html` — a card in a column, and open with all that happened to it.
- `crew_parts.html` — the forms and the lines of the pages about agents.

`trouble.html` is the page for an address that leads nowhere and for a server
that does not answer.

One per page: `home.html`, `sessions.html`, `projects.html`,
 `place.html` (one project), `insights.html` (the summary
and every topic), `profiles.html`, `devices.html`,
`login.html`, `cli_authorize.html`, `inbox.html`, `board.html`, `agent_runs.html`, `run.html`,
`machines.html`, `crew.html` (all agents), `crew_member.html` (one of them), `skills.html` and
`skill.html`. The forms have pages of their own: `board_form.html`, `run_new.html`,
`crew_new.html`, `crew_give.html`, `skill_form.html` and `machine_new.html`. `settings.html` is the frame of Settings, and each
`settings_<view>.html` a page in it. `transcript_page.html` is the
fragment with earlier turns.

## Static assets

In `internal/panel/assets/` (embedded via `assets.FS`):

- `htmx.min.js` (~50 KB) — vendored HTMX.
- `alpine.min.js` (~44 KB) and `alpine-collapse.min.js` (~1.5 KB) —
  vendored Alpine.js 3.14.9.
- `keyboard.js` — `/` focuses the search, `j`/`k` move through the session
  feed, `Esc` closes the open session and returns the focus to its row. It keeps
  the row in its place when a session opens or closes beside the list. On phones the open session covers the page, which becomes inert.
- `widgets.js` — menus, find as you type, long lists, tables that sort, the arrow
  keys of reliefs, what is folded, and the rename form.
- `select.js` — the list of every `<select>`, as a menu of the site. Its parts are
  in `select.html`.
- `fields.js` — the question before something that cannot be undone, what is wrong
  with a field, the buttons of a number, and copying a text.
- `dialog.js` — a link with `data-dialog` opens the form of its page over this one, and
  sends it from there.
- `day.js` — the calendar of **Go to a day**. Loaded on Home and in the gallery only.
- `gallery.js` and `css/gallery.css` — the [gallery of parts](../panel/design-system.md),
  loaded there only.
- `feedback.js` — the line on top while the server works, the pulse of the control
  that was used, and the notice when a part of a page does not load.
- `words.js` — `t` and `tn`, which give the other scripts their texts. The page
  carries the messages as JSON. It also reloads a page that comes back in an old
  language.
- `tips.js` — the balloon that opens on everything with a `title`, on blocks
  of color and on charts.
- `charts.js` — the line and tooltip of a chart, by pointer or arrow keys, and the
  series that a legend picks out.
- `calendar.js` — places the calendar's session lists. Loaded on Home only.
- `transcript.js` — folding, search and long messages in the transcript.
- `sse.js` — listens on `/events` and counts the sessions that arrive or
  change, each one once. It passes the news on to `agents.js`. It closes the
  stream when the page is left, since a browser allows only a few open
  connections to one host.
- `agents.js` — keeps the pages of boards, runs and the inbox up to date, sends
  their forms, and counts what needs you.
- `boards.js` — moves cards by mouse and keys, drops an agent on a card, shows the cards of one
  agent, and shows one column at a time on a phone. A card is where it was put at
  once, and goes back when the server refuses.
- `crew.js` — shows a face while it is chosen, says when a switch was saved, and reads a
  folder that becomes a skill. Loaded below Agents only.
- `style.css` — imports the files of `css/` in order: fonts, tokens and base,
  then `controls.css`, `components.css`, `charts.css` and `map.css`, then one
  file per screen.
- `css/tokens.css` — every color, size and duration, by theme and shape.
- `fonts/` — Overpass, Overpass Mono and Nunito as `woff2` in latin and
  latin-ext subsets, each with its license. No page requests a font or a
  script from another host.

[`../panel/components.md`](../panel/components.md) describes the pieces these
files draw.

### Boards

`handlers_boards.go` has the board and `handlers_card.go` a card. `board_view.go` and
`card_view.go` turn what the server says into what the templates show: columns, what a
card waits for, who is on it, and what happened. An open card uses the slot of the open
session and lies over the board.

Agents are `handlers_crew.go` with `crew_view.go`, and skills `handlers_skills.go` with
`skill_view.go`. Each page of an agent saves only its part. The version that was open goes
along, and when somebody else changed that part since, the page shows both texts.

A `card` in `prosa:news` draws the board and its open card again. Every form also
works as an ordinary request. A refusal is a `409` with a sentence in the reader's
language.

`card_parts.go` tells apart who wrote a message in the conversation of an agent on a
card. The server puts what another agent asked, answered or described into it, with
its name in front. The transcript shows that under the agent's name and not under
yours.

### Pages that keep up by themselves

`agents.js` draws every `[data-live]` again when `/events` has news, when the page
comes back into sight and every 15 seconds. It puts in only the `[data-part]` that are
different. A page can have several, such as a board and the card beside it. These rules
keep somebody's work safe meanwhile:

| Rule | Meaning |
| --- | --- |
| `data-draft="<name>"` | a form that somebody is filling in stays, while the part around it is drawn again |
| `data-grows` | the part only gets what is new at its end |
| `data-held` | somebody holds something in here, such as a card in the air. The whole `[data-live]` waits |
| `prosa:letgo` | an event on `document`: it was let go. What waited is drawn now |
| `prosa:stale` | an event on `document`: another script changed something, so the page asks again |

A form with `data-send` is sent without leaving the page. `data-send="clear"` also gives
it a name, so that sending it twice is asking once.

| Rule | Meaning |
| --- | --- |
| `data-stay` | the keyboard stays in the field after sending, for the next card |
| `data-folds` | the `<details>` around the form closes after sending |
| `data-now` | the form is sent when something in it is chosen, such as a switch. After a refusal it goes back to what holds |
| `prosa:sent` | an event on the form after it was sent, with what was sent in `detail` |
| `prosa:refused` | the same when it was refused, with the sentence in `detail`. Whoever shows it cancels the event |

### Markdown rendering

Assistant content is markdown on the wire (both Claude Code and Codex
emit it). `internal/panel/render/markdown.go` wraps
`github.com/yuin/goldmark` (GFM extension, hardwraps on, `WithUnsafe`
off) and exposes three helpers:

- `Markdown(s)` for assistant bodies — full markdown surface.
- `Report(s)` for the answer of a subagent, which a tool returns as markdown.
  Images are links, so opening a transcript asks nothing of other hosts.
- `PlainText(s)` for user bodies and all other tool output — HTML-escaped with
  `\n → <br>` so prompts and tool output keep their layout without
  enabling any markdown directives.

Goldmark either escapes or omits raw HTML blocks, so a literal
`<script>` in model output cannot reach the DOM as markup. The
dependency is justified because the alternative — rendering markdown
ourselves — would balloon to hundreds of lines for marginal value;
the assistant content *is* markdown and treating it as anything else
loses information.

## Language

`internal/i18n` has a `Locale` for each language: its words, with the English
text as the key, and its numbers, dates and lengths.
[`../panel/languages.md`](../panel/languages.md) describes how texts are written
and why the package exists.

`requireSession` finds the language of a request and puts it in the context:

1. the owner's `language` preference;
2. without one, `Accept-Language`.

Before the login, and while the preference cannot be read, the cookie
`prosa_panel_lang` comes first. It keeps the last choice made in this browser. A
`+` before the tag marks a choice from the login page, which the login saves as
the preference. The reset removes the cookie.

Answers carry `Content-Language`. HTMX sends the language of the open page in
`X-Prosa-Language`. When it is no longer the owner's, the answer is `HX-Refresh`,
so no page mixes two languages.

## Auth

Two flows, both single-user.

### OAuth (production)

GitHub OAuth. The flow lives in `internal/panel/handlers_auth.go`:

1. `GET /login` → render `login.html` with a `Continue with GitHub` button.
2. Button links to GitHub's `authorize` URL with `state` (random + cookie),
   redirect URI = `PROSA_PANEL_PUBLIC_URL/oauth/github/callback`.
3. `GET /oauth/github/callback` validates `state`, exchanges `code` for an
   access token, fetches verified emails.
4. The first email matching `PROSA_OWNER_EMAILS` succeeds; anything else
   returns 403.
5. The handler sets an HMAC-signed session cookie (`HttpOnly`, `Secure`,
   `SameSite=Lax`, TTL 30 days) and redirects to `/`.

### Dev-login (development)

`PROSA_PANEL_DEV_LOGIN=<email>` exposes `POST /dev-login`. The handler
requires the login page CSRF token, issues a session for the given email
with no OAuth roundtrip, and prints a loud warning at boot. Do not enable
in production. It also opens the [gallery of parts](../panel/design-system.md) at
`/design`, and the log says so at boot. No screen links to it.

### Session cookie

`internal/panel/session/cookie.go` HMACs the cookie value with
`PROSA_PANEL_COOKIE_KEY`. Cookie attributes: `HttpOnly`, `Secure` when
`PROSA_PANEL_COOKIE_SECURE=true`, `SameSite=Lax`, 30-day Max-Age. The
signed payload also carries the CSRF token rendered into state-changing
POST forms (`/logout`, `/cli/authorize/approve`, and device actions).

## Talking to the server

`internal/panel/rpc/client.go` builds Connect clients for
`SessionsService`, `DevicesService`, `AuthService`, `AnalyticsService`,
`PreferencesService`. Each call sends `Authorization: Admin
<PROSA_ADMIN_TOKEN>` so the server treats the panel as the owner.

`PreferencesService` stores panel UI preferences in the
`panel_preferences` Postgres table, keyed by owner email. Stored keys
cover the theme, the shape, the language, the view of Home, what is folded there, the calendar
period, the default time window, each page's saved time window, and the colors given to regions and
projects. The panel resolves the owner's theme, shape and language on every full-page render — cached
in-process, updated on write — and stamps them onto
`<html data-theme data-shape>` server-side, so the first paint is correct
with no flash. Window filters resolve from `?last=`, then the page preference,
then the Settings default, then `30d`; valid `?last=` values are saved
for that page.

The reset deletes every key except the region and project colors, so the
rendered defaults are `atlas`, `sharp` and `30d`.

The `/events` route is a proxy: the panel opens an SSE stream to the
server's `/sse/events` and re-emits the bytes to the browser. This
preserves origin (browser → panel only) and gives the panel a chance to
filter what it forwards. `Last-Event-ID` goes to the server, which first sends
what was pushed since. While the server is away the stream ends without an error
status, and the browser tries again every ten seconds.

## HTMX patterns in use

- **Open session**: each link in the `/sessions` feed has `hx-get` →
  `/sessions/<id>`, `hx-target` → `#side-panel` and `hx-push-url` → the list
  with `?session=<id>`. The session opens in place and a refresh keeps it.
- **Subagents**: the links to the parent, the siblings and the children swap
  the same panel and keep the list's query.
- **Earlier turns** and **raw transcript**: a button replaces itself with the
  next page and a new button while there is more.
- **Home**: **Show earlier days** appends days from the full page with
  `hx-select`, and the year loads after the page when it is not in memory.

## Why this stack

In short: it stays cheap to run, cheap to ship, and cheap to debug.

- No build step → `go build` produces a single binary.
- No SPA framework → no client-side router, no client-side store, no
  hydration weirdness.
- HTMX for the 10% of pages that need partial updates → the panel feels
  alive without being heavy.
- Alpine.js for the UI states that don't need a server roundtrip.
- Charts drawn in Go → one place decides how data looks, and tests can read
  the result.

Anything bigger than this would need to clear the INTENT bar.
[`../../INTENT.md`](../../INTENT.md) describes the posture; the panel
design brief at [`../panel/design-brief.md`](../panel/design-brief.md)
applies that posture to the panel's visual direction.

## When changing the panel

- New template → add to `internal/panel/templates/` and update
  `server.loadViews()` if it's a top-level view.
- New route → add to the mux in `server.go`, decide whether it's gated.
- New env var → document in [`../self-hosting.md`](../self-hosting.md) and
  `internal/panel/config.go`.
- New static asset → drop into `internal/panel/assets/`. `embed.FS` picks
  it up on rebuild. New font files also need a corresponding `@font-face`
  in `css/fonts.css`.
- New control or block → use one from
  [`../panel/components.md`](../panel/components.md). When none fits, add it to
  `components.html` with its style in `components.css` and describe it there.
- After either, its entry in `gallery_*.go` and `just parts`.
- New chart → build a `charts.Spec` and call the `chart` template.
- New text → write it with `t`, `n` or `rich` and translate it in
  `internal/i18n`. A test names what is missing.
- New panel-level decision → consider invoking `prosa-panel-ui-reviewer`.
