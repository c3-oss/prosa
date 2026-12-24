# Screens: prosa-panel

What each screen shows and how it behaves. For the shared pieces see
[components.md](components.md). For the overall direction see the
[design brief](design-brief.md).

---

## Global structure

Every signed-in page has a bar on top and one column of content below it.

```
+--------------------------------------------------------------------+
| prosa  Home Sessions Projects Boards Agents Insights Profiles ...  |
|                 [2 need you]  [Search sessions  /] 3 new  (MR)     |
+--------------------------------------------------------------------+
| Headline                                                           |
| 12h 7d 30d 1y all   [Projects v] [Agents v] [Devices v] ...        |
|                                                                    |
| (content)                                                          |
+--------------------------------------------------------------------+
```

- The bar scrolls with the page. On phones the tabs stand at the bottom, always
  in view.
- The search box opens Sessions with the query and shows the key that opens it.
  Where the bar has no room for it, it is a button, which opens the field like the
  key does. Sessions has its own, and phones have only that one.
- When the bar is full, the search gives way first, then the word after the number of
  **new**, then a long name of the menu beside the brand, and last the words after what
  waits. The pages stay whole.
- **new** counts the sessions that arrived or changed while the page was open,
  each one once, and links to the last 12 hours. It shows when there is one, and
  catches up after a lost connection.
- The avatar opens a menu with who is logged in, **Settings** and **Log out**.
- Before the search there is room for a short link with a number, for what waits for
  whoever is logged in. `barNote` in `bar.go` fills it, and without a number nothing
  shows. On phones it stands at the right end of the top line.
- `barItems` in `bar.go` lists the pages of the bar. A phone shows up to four of them
  and **More**, which also has what the avatar holds. An item marked `Later` is under
  **More** on phones, and up to 1240 px wide when the bar has more than six. An item
  marked `Desk` is under **More** on phones only.

Data pages share a [filter row](components.md#filter-row). The time window
is remembered per page, and `?last=` sets it from the URL.

While the server works, a line runs along the top and the control that was used
pulses. A part of a page that does not load leaves a notice with **Try again**.

### Keyboard

| Key | Action |
| --- | --- |
| `/` | focus the search, or open Sessions when the page has none |
| `j` / `k` | move through the session feed |
| `Enter` | open the focused session |
| `Esc` | close a menu, then the open session |
| `←` / `→` | move along a focused chart |
| arrows | move between the squares of the year or the punch card |

---

## Home `/`

Answers "what did I work on". The headline says it in one sentence.

![Home: each day's work beside a map of the year](screenshots/home-overview.png)

**Log** and **Calendar**, at the top right, show the same work in two ways: by
day and project, or at the time it happened. Both have the headline and the
filters. The choice is remembered when it is made there, and an address with
`?view=` leaves it as it is.

- **Measures**: sessions, hours, tokens and spend for the window, each with
  its change from the window before. Choosing one (`?by=`) redraws the whole
  page by it. **Totals** folds them to one line each.
- **The year** stands to the right of the log and runs the same way: 53 weeks,
  one per row, the latest on top. A square is a day, tinted by the chosen
  measure, and a line marks the window. It moves the log to that day, and so
  does **Go to a day** above, which opens a calendar and takes a written date too. Below are
  the scale, the busiest day, the days in a row with sessions and the longest
  run. **Last year** folds it, and the log takes the whole width. Up to 1000 px
  wide it lies above the log, a column per week. It loads after the page when
  the year is not in memory yet.
- **The log**: the latest seven days with work. A day has its figures, a bar
  split by project, and up to four projects with the sessions that used the
  most tokens. The tokens and cost of a session include the subagents of that
  project and day. Smaller projects are named below. A project's name tells its
  part of the bar in a balloon. **Show earlier days** appends seven more. On an
  earlier day, **Back to the latest** leads back.

What is folded is remembered.

### Calendar

Answers "when did I work on it". `?view=` is `day`, `week`, `month` or `year`,
and `?date=` picks the period. The last one chosen is remembered. The period
takes the place of the window, and the grid has the whole width. The arrows move
to the period before and after, and **Go to a day** to any other. The headline
names the projects with the most hours. An empty period links to the last one
with work. `/calendar` leads here with its query.

![Calendar: a week of work](screenshots/calendar-week.png)

- **Day and week**: a grid of hours. A block is a stretch of work on one
  project, with its length and what was asked. Small neighbours merge into
  one block. A block with several sessions opens a list beside it, with those
  that ran on that day, and counts the sessions and subagents that worked in it.
  Stretches with no work fold into a thin labelled row. A week is the seven days
  that end on the chosen date.
- **Left open**: sessions that lasted 12 hours or more sit in a row above
  the grid and add no hours.
- **Month**: each date lists its projects by hours and opens the day. On a phone
  the date has its hours in short ("8.3h") and a colored line for each project.
- **Year**: twelve small months. A day takes the color of the project with the
  most hours, and fills in as the hours grow.

On phones the grid becomes a list in time order.

---

## Sessions `/sessions`

The list has the whole width, and an open session stands beside it.

![Sessions: search and filters](screenshots/sessions-search.png)

- **List**: sessions grouped by day. A row has the time, project, title,
  session kind, number of subagents, agent, device, length, tokens and cost. The
  title is the first prompt with its boilerplate removed. Tokens and cost
  include the subagents that match the filters. The device shows when there are
  two or more. A narrow list drops it first and then stacks.
- **Columns**: their names stay on top while the list scrolls, and sort it.
  Choosing the current one reverses it. Days divide the list when it is sorted
  by time. **Sort by device** stands above a list too narrow for that column. A
  narrower one has every order under **Filter and sort**.
- **Search** is full text over prompts and transcripts, sorted by
  **Relevance** until another order is chosen. Results are not grouped by
  parent, so a match inside a subagent shows up.
- **Subagents** are left out. The page says how many the filters match and
  links to the list with them (`?group_subagents=off`), where each session
  shows its own tokens and cost.
- **Filters**: agent, project, device, profile and session kind
  (goal, workflow, ralph-loop, orchestrator). A link with `?place=` lists the
  sessions of one project or folder and leads to its page.
- **Pages** of 25, 50, 100 or 200, when there are more than 25 sessions.

## Open session

A row opens the session on the right without leaving the list, and
`?session=<id>` makes it linkable. The session has the full height of the window
and scrolls on its own. The row keeps its place when a session opens or closes.
On phones the session takes the full screen.

![An open session with its subagents](screenshots/sessions-detail.png)

- **Header**, in the project's color: project, title, agent and model, start,
  duration, turns, tool calls, tokens and cost, each when it has a value. A
  subagent also has a link back to its parent and arrows to its siblings.
- **Transcript**: a chat with your turns on the right and the agent's on the
  left. The last 200 turns load first, and a button on top brings the 200
  before them. A run of tool calls is a line of counts, and subagents are a card
  that opens each of them. See [the transcript pieces](components.md#transcript).
- **Search in transcript** steps through matches with `Enter` and
  `Shift+Enter`, and says when earlier turns are still to load. It and
  **Collapse all** show from the seventh turn on.
- **Subagents**: each one on a shared time axis, so it is clear which ran at
  the same time. A click opens it in place.
- **Tools** with the number of calls, and **Details** with dates, folder,
  profile, device, tokens, estimated cost and ID.
- **Raw transcript** has its size and hash, and loads in pieces of up to 64 KB.

When the session has less than 860 px, the side column folds behind a
**Details** button.

---

## Projects `/projects`

Answers "where did it go".

![Projects: the map by region](screenshots/projects-map.png)

- **Measures** as on Home. The chosen one sizes the map.
- **Map**: a tile per project, grouped by region. A region is a repository
  owner or a home folder. Choosing a region (`?region=`) zooms in. Areas are
  compressed so small projects stay visible, and a note below the map says
  so and links to true areas (`?scale=true`). Phones show it as bands.
- **Regions over time**: the chosen measure per hour in windows of up to 24
  hours, then per day, and per week when it shows more than 120 days. The
  legend adds up what the chart draws.
- **List**: every project by region with sessions, hours, tokens, spend,
  last activity and the marks of its agents. The names of the columns sort it. A
  measure sizes the map too. It can be searched by name, so the filters have no
  menu of projects.

### Project page `/projects/<slug>`

The slug of a repository is `owner/repo`, with the host in front outside
GitHub. A folder in your home is its path, and any other folder has a dash in
front: `/projects/-/tmp/build`. A page for a folder includes the folders below
it. A page for a repository has only its own sessions.

The header has the repository link, the project's rank and where it sits on
the map, by sessions, or by hours when none of its own started. Below are the
figures against the window before, activity over time, the sessions by day, and
side lists of agents, models, tools, folders, profiles and devices. A list needs
two entries. What every session has in common is one sentence, such as "Every
session here ran in Codex, on Laptop". Other projects of the region close the
page. **Make a board** or **Open its board** leads to its [board](#boards-boards).

---

## Boards `/boards`

Opens the board that was used last. Without a board, one sentence says what it is, with
**New board**. For what a board does, see [boards](../boards.md).

### Board `/boards/<board>`

![A board with cards in all columns](screenshots/board.png)

Five columns: Backlog, To do, In progress, Blocked and Done. The board fills the window
and each column scrolls by itself. On top are its name, which leads to the other boards, the
faces of your agents, **Find a card**, a menu and **New card**.

- **A card** has its title, what it waits for or who works on it since when, and its agents.
  In Backlog and To do it has **Start** when an agent is assigned. What waits for you is a
  button across the card that says what to do, such as "Review 3 files".
- **The face** on a card opens the [list of agents](parts.md) to assign. A dashed one is
  nobody.
- **The faces on top** show only the cards of one agent when pressed. With the mouse they
  can be dragged onto a card.
- **+** on Backlog and To do opens a field for a new card. Enter adds it and the field stays
  ready.
- **A card moves** by mouse or by keys. One that prosa moves does so in front of you, but
  never while you hold a card.
- **Done** shows the last 30, with a link to the others.
- **Phones** show one column, with the others as tabs. It begins with the first one that
  has cards: Blocked, In progress, To do, Backlog, Done.

| Key | On a card |
| --- | --- |
| arrows | go to another card, or move the one that is picked up |
| `Enter` | open it, or put it down |
| `Space` | pick it up, or put it down |
| `Esc` | put it back where it was |
| `n` | a new card, from anywhere on the board |

### Card `/boards/<board>/<number>`

Opens over the board, which stays in sight at the left. On phones it covers the page.

![A card whose changes wait for a review](screenshots/board-card.png)

- **Header**: board and number, title, and the pencil, the menu and the cross.
- **What waits for you** is on top: a question or a permission to answer, why the work
  stopped with **Try again** or **Allow more**, or the changed files with **Merge into**
  the branch that the project is on, **Keep on a branch** and **Discard**.
- **The conversation**: the description, comments, and everything else as quiet lines.
- **Comment** at the lower edge, with **Ask**. On phones it is one line until you write.
- **At the side**: the status, the assignees with what each does and a menu, **Start** or
  **Stop**, and what the card has used of its limits. On phones **Details** opens it.

---

## Needs you `/inbox`

What waits for you, the oldest first, from runs and cards: questions of agents, permissions,
changes to review, and work that stopped. The top of every page says how much there is and leads here. Without
anything it is not there.

![What waits for a decision, each with its buttons](screenshots/inbox.png)

- One press answers a question. There is a field for your own words, and **Let the
  agent decide**.
- A permission shows the whole command. **Always allow** says what it covers.
- **Review the changes** opens the card or the run. What becomes of them is decided there.
- **Try again** and **Leave it for now** are for a card whose work stopped.

---

## Agents `/agents`

**Agents**, **Skills**, **Runs** and **Machines**, with the action of each at the right.
For what a run is and what the words mean, see [running agents](../running-agents.md).

![Agents with what each does now](screenshots/agents.png)

Each agent with its face and role, what it does now, what it runs on and its skills.
Whoever waits for you is on top. Phones show the first two.

### Agent `/agents/<id>`

- **Overview**: what it is at, what is assigned and what it did lately, each with its card.
  At the side: what it runs on, its access, its skills and what it cost.
- **Instructions**: the text, and at the side every version with who saved it and what
  changed. An earlier one opens in the field, and saving it puts the text back.
- **Skills**: a switch for each. It saves at once, and goes back when that failed.
- **Settings**: name, face, role, what it runs on and its access.

**Assign a card** is on each of them. When somebody else saved the same part first, the
page says who, shows their text and keeps yours. Saving again replaces theirs.

**New agent** begins from scratch, or with a builder, a reviewer, a writer or a scout.
What it runs on, its access and its skills are one line until you change them.

### Skills `/agents/skills`

Each skill with what it is for, who uses it and when it changed. **New skill** is a form,
or takes a folder with a `SKILL.md`. Hidden files stay out.

The page of a skill has its instructions, files and versions. If it holds more than text,
the page says that each machine has to allow it first, and has the command.

### Runs `/agents/runs`

**Active**, **Saved for later** and **Finished**. A finished run that you have not
opened is bold. **New run** is a form in a dialog that knows what each machine
offers. It begins with the project, agent and model of the last run, and always with
**Can read**. A choice that a machine does not allow says so.

### Machines `/agents/machines`

Each machine: on or away, what it starts, the most access, limits and folders. One
that is away can be taken off the list. **Add a machine** has the commands.

### Run `/agents/runs/<id>`

Has the frame of an open session, in the color of the project.

![A run that is done, with its changes to decide about](screenshots/agents-run.png)

- **Header**: title, state, agent and model, machine, time, cost and changes, and
  **Stop**, **Run again** when it is over, or **Change** when it is saved.
- The [transcript](components.md#transcript) grows while the agent works, with
  the text it is writing and what it does now below. The page follows when you
  are at its end.
- **A question** stands below the conversation, and the page opens there.
- **What changed**: each file with its changed lines. They open when the agent is
  done, up to 400 lines, with **Merge into** the branch that the project is on, **Keep
  on a branch** and **Discard**.
- **Reply**, with the access of the agent.
- **Details**: access, folder, branch, model, limit, tokens, the session, the
  command to go on in a terminal, and who asked for each message.

An open session has **Continue**, which goes to the form or to the run that the
session belongs to.

---

## Insights `/insights`

The topics are tabs at the top. The summary has one panel per topic: a sentence
with the finding and a small picture of it. The page of a topic has its finding
as the title, and the filters follow from one to the next.

![Insights: one finding per topic](screenshots/insights-summary.png)

| Topic | Path | Shows |
| --- | --- | --- |
| Time | `/insights/time` | punch card, hour of day, active days, session duration |
| Spend and tokens | `/insights/spend` | spend and tokens over time, share read from cache, usage by agent |
| Models | `/insights/models` | share of sessions over time, every model with tokens and spend, use across the day |
| Agents and tools | `/insights/tools` | sessions by agent over time, most used tools, session kinds |
| Delegation | `/insights/delegation` | share of tokens used by subagents, fan-out, parent agents, top delegating sessions |
| Issues | `/insights/issues` | flagged sessions by model, recent flagged sessions |

- Issues are a guess from the text, and the page says so: a session is
  flagged when an answer of the agent mentions error, exception, panic and
  similar words.
- Delegation counts a session with all the subagents under it. Subagents whose
  session is outside the selection are counted apart.
- A legend adds up what its chart draws, and a name in it picks out its series.
  Agents past the first few share one color, **Other**.
- The names of the columns sort a table.
- A session counts once, for its main model. Tokens and spend count every model
  that ran in it.
- Series are drawn per hour in windows of up to 24 hours, then per day, and
  per week when they show more than 120 days. Windows longer than 90 days
  start at their first session, at most 365 days back.
- A session without a model is listed as **Unknown model**.
- Tokens from models with no known price are counted and left out of the
  spend.

---

## Profiles `/profiles`

A profile is one account of an agent. The list on the left has all of them,
with the ones not used in the window apart. It picks the profile, so the filters
have no menu for it, and the one picked is the title.

![Profiles: every profile side by side](screenshots/profiles.png)

- **All profiles**: figures, sessions per profile over time, and tokens and
  spend per profile. With two devices or more, **Show by device** opens a table
  whose names lead to the sessions, with the page's filters and those of the row.
  When only earlier sessions were running, it has the hours per profile.
- **One profile** (`?agent=` and `?profile=`): figures, sessions by project
  over time, projects, latest sessions, and models and devices when there are
  two or more.

## Devices `/devices`

One device at a time (`?device=`), starting with the last to sync. The list on
the left picks it, when there are two or more.

- Name with **Rename**, last sync and sessions of all time.
- For the window: figures, sessions by agent over time, projects, profiles when
  there are two or more, and latest sessions.
- **This device**: hostname, date added, ID and **Revoke**.
- Two devices with one name show the start of their ID after it, also in the
  question before revoking.
- **Revoke** asks first. The device loses access and the sessions it sent
  stay.

---

## Settings `/settings`

![Settings: two shapes and twelve themes](screenshots/settings.png)

A list on the left, and the page of one entry beside it. The first entry is open at
`/settings`. On phones the list stands alone there, and each page leads back to it.

- **Appearance** `/settings/appearance`
  - **Theme**: twelve, each previewed in its own colors.
  - **Shape**: Sharp or Round.
  - **Language**: the same as the browser, or English, Portuguese or Spanish. Each
    one is written in itself. [`languages.md`](languages.md) says what follows it.
  - **Time window**: the default for pages without one of their own.
  - **Reset** clears the saved language, theme, shape, view of Home and what is folded
    there, calendar period and time windows.
- **App tokens** `/settings/app-tokens`: tokens that let another program read the
  analytics, with the revoked ones at the end. **New token** asks for a name in a
  dialog and then shows the token once, with a button to copy it. Where the browser
  does not let the page copy, as on an address without https, the button selects the
  token and says how to copy it.
- **Account** `/settings/account`: who is logged in, and **Log out**.

Language, theme and shape apply at once and are saved for the owner, so every
browser gets them. A new language loads the page again in its place.

`settingsGroups` in `settings.go` is the whole list: the groups, and for each entry its
name, icon, address and who may see it. The names of the groups show when there is
more than one. An entry that somebody may not see answers 404 at its address too. To
add a page:

1. Write its template as `{{define "setting"}}` in `settings_<view>.html`.
2. Write its handler, which ends with `p.drawSettings(w, r, "<id>", "<view>", data)`.
   `Notice` in the data says that something was done, and `Wrong` that it was not.
3. Add the entry. Addresses below it, such as the form of a dialog, go into `Below`.

![Insights in the Night map theme with round shapes](screenshots/insights-round.png)

---

## Login `/login` and CLI approval `/cli/authorize`

Login offers GitHub, and a development form when `PROSA_PANEL_DEV_LOGIN` is
set. CLI approval names the device that asks for access and has one button to
approve it. It says why it cannot: the request expired, was already answered, or
the server did not answer. A request that is still open can be tried again.
After the approval the browser points back to the terminal, which says how the
login ended.

Both follow the language of the browser. The login page has a link for each
language, and the one picked there is saved with the login.

---

## Empty and error states

- An address that leads nowhere says so and links to Home.
- An empty page says what is missing and links to the way out: clear the
  filters, use a longer window, or go to the last day with work.
- A value that does not exist reads `n/a`. A cost with unpriced tokens reads
  `(partial)`, and an estimate starts with `~`.
- When `prosa-server` cannot be reached, a page whose window is in memory shows
  it for up to five minutes. A window that is not, a search, a topic of Insights
  whose report is not kept, and Devices answer with status 502 and a page that
  says so, offers **Try again** and has the error folded. The parts that load on a
  click leave the page as it is and show the notice: a session opened from the
  list, its earlier turns and its raw transcript. A link to an open session shows
  the list without it and says that the session did not load or was not found, a
  project says that its tool report did not load, and Settings says why the
  app tokens are missing. Without the saved preferences, Settings has a notice in
  the place of Appearance.
