# Screens: prosa-panel

What each screen shows and how it behaves. For the shared pieces see
[components.md](components.md). For the overall direction see the
[design brief](design-brief.md).

---

## Global structure

Every signed-in page has a bar on top and one column of content below it.

```
+--------------------------------------------------------------------+
| prosa  Home Sessions Projects Insights Profiles Devices            |
|                       [Search sessions]  0 new  Settings  Log out  |
+--------------------------------------------------------------------+
| Headline                                                           |
| 12h 7d 30d 1y all   [Projects v] [Agents v] [Devices v] ...        |
|                                                                    |
| (content)                                                          |
+--------------------------------------------------------------------+
```

- The search box opens Sessions with the query. It folds away up to
  1280 px wide, and Sessions has its own.
- **new** counts the sessions that arrived or changed while the page was open,
  each one once, and links to the last 12 hours. It catches up after a lost
  connection.
- On narrow screens Insights, Profiles, Devices, Settings and Log out move
  into a **More** menu.

Data pages share a [filter row](components.md#filter-row). The time window
is remembered per page, and `?last=` sets it from the URL.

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

![Home: the last year and each day's work](screenshots/home-overview.png)

**Log** and **Calendar**, at the top right, show the same work in two ways: by
day and project, or at the time it happened. The choice is remembered, and the
headline, measures, year, filters and side lists are the same in both.

- **Measures**: sessions, hours, tokens and spend for the window, each with
  its change from the window before. Choosing one (`?by=`) redraws the whole
  page by it.
- **The year**: 53 weeks over the full width, one square per day, tinted by the
  chosen measure. A line marks the window or period in view. A square moves the
  log or the calendar to that day, and so does **Go to a day** below, which
  opens the browser's date picker. The busiest day and the days in a row with
  sessions stand beside it. The strip loads after the page when the year is not
  in memory yet.
- **The log**: the latest seven days with work. A day has its figures, a bar
  split by project, and up to four projects with the sessions that used the
  most tokens. The tokens and cost of a session include the subagents of that
  project and day. Smaller projects are named below. A project's name tells its
  part of the bar in a balloon. **Show earlier days** appends seven more.
- **Side lists**: top projects, agents and models. Projects link to the map
  and models to Insights.

### Calendar

Answers "when did I work on it". `?view=` is `day`, `week`, `month` or `year`,
and `?date=` picks the period. The last one is remembered. The period takes the
place of the window: every figure on the page is of that period, against the one
before, cut at the same point while it is still running. `/calendar` leads here
with its query.

![Calendar: a week of work](screenshots/calendar-week.png)

- **Day and week**: a grid of hours. A block is a stretch of work on one
  project, with its length and what was asked. Small neighbours merge into
  one block. A block with several sessions opens a list beside it, with those
  that ran on that day, and counts the sessions and subagents that worked in it.
  Stretches with no work fold into a thin labelled row. A week is the seven days
  that end on the chosen date.
- **Left open**: sessions that lasted 12 hours or more sit in a row above
  the grid and add no hours.
- **Month**: each date lists its projects by hours and opens the day.
- **Year**: twelve small months in place of the strip. A day takes the color of
  the project with the most hours, and fills in as the hours grow.
- Pointing at a project in the side list marks its blocks.

On phones the grid becomes a list in time order.

---

## Sessions `/sessions`

Three columns that scroll on their own: where, what, and the open session.

![Sessions: search and filters](screenshots/sessions-search.png)

- **Where**: a small map and the projects in the list, with a count each.
  Choosing one narrows the feed (`?place=`). It hides while a session is
  open.
- **Feed**: sessions grouped by day. A row has the time, project, title,
  session kind, number of subagents, agent, device, tokens and cost. The
  title is the first prompt with its boilerplate removed. Tokens and cost
  include the subagents that match the filters. Narrow columns drop the device
  first and then stack.
- **Search** is full text over prompts and transcripts, sorted by
  **Relevance** until another order is chosen. Results are not grouped by
  parent, so a match inside a subagent shows up.
- **Subagents** are left out. The page says how many the filters match and
  links to the list with them (`?group_subagents=off`), where each session
  shows its own tokens and cost.
- **Filters**: agent, project, device, profile and session kind
  (goal, workflow, ralph-loop, orchestrator).
- **Sort** by time, project, agent, device, tokens or cost. Choosing the
  current one reverses it. Days divide the feed when it is sorted by time.
- **Pages** of 25, 50, 100 or 200.

## Open session

A feed row opens the session on the right without leaving the list, and
`?session=<id>` makes it linkable. It takes the full screen on phones.

![An open session with its subagents](screenshots/sessions-detail.png)

- **Header**, in the project's color: project, title, agent and model, start,
  duration, turns, tool calls, tokens and cost. A subagent also has a link
  back to its parent and arrows to its siblings.
- **Transcript**: a chat with your turns on the right and the agent's on the
  left. The last 200 turns load first, and a button on top brings the 200
  before them. A run of tool calls is a line of counts, and subagents are a card
  that opens each of them. See [the transcript pieces](components.md#transcript).
- **Search in transcript** steps through matches with `Enter` and
  `Shift+Enter`, and says when earlier turns are still to load.
- **Subagents**: each one on a shared time axis, so it is clear which ran at
  the same time. A click opens it in place.
- **Tools** with the number of calls, and **Details** with dates, project,
  folder, profile, device, tokens, estimated cost, ID and raw hash.
- **Raw transcript** loads in pieces of up to 64 KB.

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
- **List**: every project by region with sessions, hours, tokens, spend,
  last activity and agents. It can be sorted and searched by name.
- **Regions over time**: the chosen measure per hour in windows of up to 24
  hours, then per day, and per week when it shows more than 120 days. The
  legend adds up what the chart draws.

### Project page `/projects/<slug>`

The slug of a repository is `owner/repo`, with the host in front outside
GitHub. A folder in your home is its path, and any other folder has a dash in
front: `/projects/-/tmp/build`. A page for a folder includes the folders below
it. A page for a repository has only its own sessions.

The header has the repository link, the project's rank and where it sits on
the map, by sessions, or by hours when none of its own started. Below are the
figures against the window before, activity over time, the sessions by day, and
side lists of agents, models, tools, folders, profiles and devices. Other
projects of the region close the page.

---

## Insights `/insights`

The summary has one panel per topic: a sentence with the finding and a small
picture of it. Each topic has a page, and the filters follow from one to the
next.

![Insights: one finding per topic](screenshots/insights-summary.png)

| Topic | Path | Shows |
| --- | --- | --- |
| Time | `/insights/time` | punch card, hour of day, the last 53 weeks, streaks, session duration |
| Spend and tokens | `/insights/spend` | spend and tokens over time, share read from cache, usage by agent |
| Models | `/insights/models` | share of sessions over time, every model with tokens and spend, use across the day |
| Agents and tools | `/insights/tools` | sessions by agent over time, most used tools, session kinds |
| Delegation | `/insights/delegation` | share of tokens used by subagents, fan-out, parent agents, top delegating sessions |
| Issues | `/insights/issues` | flagged sessions by model, error rate, recent flagged sessions |

- Issues are a guess from the text, and the page says so: a session is
  flagged when an answer of the agent mentions error, exception, panic and
  similar words.
- Delegation counts a session with all the subagents under it. Subagents whose
  session is outside the selection are counted apart.
- A legend adds up what its chart draws. Agents past the first few share one
  color, **Other**.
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
with the ones not used in the window apart.

![Profiles: every profile side by side](screenshots/profiles.png)

- **All profiles**: figures, sessions per profile over time, tokens and
  spend per profile, and a table by device whose names open the sessions,
  with the page's filters and those of the row. When only earlier sessions were
  running, it has the hours per profile.
- **One profile** (`?agent=` and `?profile=`): figures, sessions by project
  over time, projects, models, devices and latest sessions.

## Devices `/devices`

One block per device, and a list on the left that jumps to it.

- Name with **Rename**, last sync, date added, hostname, ID and sessions of
  all time.
- For the window: figures, sessions by agent over time, projects, profiles
  and latest sessions.
- Two devices with one name show the start of their ID after it, also in the
  question before revoking.
- **Revoke** asks first. The device loses access and the sessions it sent
  stay.

---

## Settings `/settings`

![Settings: two shapes and twelve themes](screenshots/settings.png)

- **Account**: the signed-in email and Log out.
- **Shape**: Sharp or Round.
- **Theme**: twelve, each previewed in its own colors.
- **Time window**: the default for pages without one of their own.
- **App tokens**: create and revoke tokens that let another program read the
  analytics.
- **Reset** clears the saved shape, theme, view of Home, calendar period and time windows.

Shape and theme apply at once and are saved for the owner, so every browser
gets them.

![Insights in the Night map theme with round shapes](screenshots/insights-round.png)

---

## Login `/login` and CLI approval `/cli/authorize`

Login offers GitHub, and a development form when `PROSA_PANEL_DEV_LOGIN` is
set. CLI approval names the device that asks for access and has one button to
approve it.

---

## Empty and error states

- An empty page says what is missing and links to the way out: clear the
  filters, use a longer window, or go to the last day with work.
- A value that does not exist reads `n/a`. A cost with unpriced tokens reads
  `(partial)`, and an estimate starts with `~`.
- When `prosa-server` cannot be reached, a page whose window is in memory shows
  it for up to five minutes. A window that is not, a search, a topic of Insights
  whose report is not kept, and Devices answer with the error and status 502. So
  do the parts that load on a click: a session opened from the list, its earlier
  turns and its raw transcript. A link to an open session shows the list without
  it, a project says that its tool report did not load, and Settings says why the
  app tokens are missing.
