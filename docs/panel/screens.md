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
|                               [Search sessions  /] 3 new  (MR)     |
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
- On a server with organizations the name of the current one stands beside **prosa**
  and opens a menu: the organizations of the person with their role, invitations that
  wait, **Organization settings** and **New organization**. A number there counts the
  invitations.
- The avatar opens a menu with who is logged in, **Settings** and **Log out**, and
  with the development login **Become someone else**.
- Before the search there is room for a short link with a number, for what waits for
  whoever is logged in. `barNote` in `bar.go` fills it, and without a number nothing
  shows. On phones it stands at the right end of the top line.
- `barItems` in `bar.go` lists the pages of the bar. A phone shows up to four of them
  and **More**, which also has what the avatar holds. An item marked `Later` is under
  **More** on phones, and up to 1240 px wide when the bar has more than six. An item
  marked `Desk` is under **More** on phones only.

Data pages share a [filter row](components.md#filter-row). The time window
is remembered per page, and `?last=` sets it from the URL.

In an organization the first menu of the filter row says whose sessions the page
is about: **You**, **Everyone you see**, a team or a person. A page starts with
You. `?who=` sets it, and the texts name the person or the team. When some of them
show only their usage, a note says of how many, and if a filter or a search leaves
them out. What is read from the text, like errors and tools, is then said to be of
the sessions that can be read, or not shown at all.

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

- **Raw files**: when the storage does not answer or is almost full, or files are missing or
  damaged, a line above the measures says so and leads to
  [Storage](#storage-settingsstorage). It loads after the page, and only the owner of the
  server gets it.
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
- **Whose**: when the list is about others, a row has the name of its person. One
  whose usage alone is visible reads **Usage only** in place of the title,
  and does not open.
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
- **Whose**: a session of someone else has their name in the header and on their
  turns. One of the viewer says who can read it, with **Make private** to stop that. A
  private one says who could read it after **Share it again**. Subagents
  follow their session.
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
page.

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
- **Privacy** `/settings/privacy`, with other people around: who sees the sessions of
  the viewer, with what and why. **Make all private** marks everything until now, and
  **Share them all** undoes that, also for those marked one by one. One whose starting
  session stays private stays private too, and the page says how many.
- **App tokens** `/settings/app-tokens`: tokens that let another program read the
  analytics, with the revoked ones at the end. **New token** asks for a name in a
  dialog and then shows the token once, with a button to copy it. Where the browser
  does not let the page copy, as on an address without https, the button selects the
  token and says how to copy it.
- **Account** `/settings/account`: who is logged in, **Change name** and **Log out**.

Under the name of the organization, on a server with organizations. Alone in one, there
are only the first two.

- **General** `/settings/general`: rename, leave or delete the organization. What
  cannot be done says why. Deleting asks for the name.
- **Members** `/settings/members`: a table of who is here, with role, teams and the day
  they joined. **Invite people** takes several addresses at once, a role and teams, and
  answers with a link for each, since prosa sends no email. Invitations that wait stand
  first, with **Copy link** and a way to cancel; three of them, and the rest behind a
  link. The menu of a row leads to what the viewer sees of the person, and to role,
  teams and removal. Those who left are on a page of their own, where an owner can
  delete their sessions.
- **Teams** `/settings/teams`: each team with its people and what they see of each
  other. **New team** asks for a name, people and that level, and opens the page of the
  team: its people, and beside them what it sees of every other team and they of it.
- **Access** `/settings/access`: a grid. The teams that look are on the left and those
  that are seen on top. A cell is **None** (a dash), **Usage only** or **Full
  sessions**, and changes in place. The line above it says what changed, with **Undo**.
  A narrow cell has its mark alone, which the legend explains. More than six teams
  scroll sideways, and the names on the left stay.
- **Activity** `/settings/activity`: every change of people, teams and access, by
  month, with who made it.

![Access: who sees whose sessions, team by team](screenshots/access.png)

Everyone in the organization reads these pages. Owners and admins change them. When
someone else was faster, a form says so and shows how things are now. For any other
refusal it keeps what was chosen.

**Who sees you has changed** stands above every page when somebody can see more of
the viewer than before: a line for each level, who gave it and when. Up to five
lines, then how many more. **See who sees you** opens Privacy, and **Put away** goes
back to the same page without it.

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

### Storage `/settings/storage`

![Storage: whether the raw files are safe, and where they are](screenshots/storage.png)

Answers whether the raw files are safe, and where they are. It is for the
[owner of the server](../architecture/access.md#the-server-itself): for everybody else the
entry is not in the list and its addresses answer 404.

- **On top** the one thing to know now: the storage does not answer, some files are missing or
  damaged, files are moving, it is almost full, or all is well. When there is something to do,
  it follows with the command to copy or the button.
- **Below**: the location, the space it takes and for how long there is room, the automatic
  checks, and the old copies while there are any, with **Delete old copies**.
- **Files that are not well** are listed by their session. Those that no device sends again can
  be given up with **Accept the loss**, which asks first and names the sessions. A session that
  the owner of the server may not read is listed as **A session of somebody else**, without a link.
- The page loads again when something on it changes.

**Change storage** `/settings/storage/change` has three steps:

1. **Choose** one that the server knows, or a kind to set up. A kind shows the lines for the
   settings of the server and waits for the server to know it. No key passes through the browser.
2. **Review** (`?to=`) shows from where to where, tests the new storage, and says about how long
   it takes. **Send only new files there** is folded below.
3. **Move** is the Storage page itself, with progress, time left, **Pause** and **Stop**. It can
   be closed.

**Checks** `/settings/storage/checks`: how often they begin by themselves, whether they read the
files in a cloud too, **Check now**, and the results of the last ones.

A session whose raw file is damaged, missing or lost says so below its transcript, which stays
readable.

---

## The front door

These pages stand alone: the task on the left, and a map of made-up projects on the
right, or above it on a phone. Each is a `door_<view>.html` in the layout of
`door.html`. Before the login they follow the language of the browser. The login page
has a link for each language, and the one picked there is saved with the login.

![Login: what prosa is, and one way in](screenshots/login.png)

- **Login** `/login`: what prosa is, the agents it knows and **Continue with GitHub**.
  Below it stands whether the first time makes an account or takes an invitation, as
  [`PROSA_SIGN_UP`](../self-hosting.md#who-can-sign-up) says. Someone who comes by the
  link of an invitation reads who invited them, to what and with which address.
- With `PROSA_PANEL_DEV_LOGIN` that button leads to a page to choose a person of the
  server, by organization, or **someone new** with a name and an address. **Become
  someone else** in the menu of the avatar opens it too.
- **Invitation** `/join/<secret>`: who invited, with which role and teams, and who would
  see the sessions of the person and with what. They join or decline. Another person
  who is signed in learns only which address it is for. A link that was used, cancelled
  or made up says that it does not work any more.
- **First steps** `/welcome`, for someone in no organization: the first invitation that
  waits, or a name for an organization of their own. Whoever makes one goes on to invite
  people, which can be skipped, and to connect a computer. That page notices by itself
  when the computer is there. **Do this later** goes to Home, and the page does not come
  up again.
- **Connecting a computer** `/cli/authorize`: names the device that asks for access and
  the account it would belong to, and has one button to approve it. **Use another
  account** logs out and comes back to the same request. Someone in several
  organizations chooses where its sessions go. With other people around they also choose
  if what is on the device already is private, which is marked at first. When it cannot
  approve, it says why: the request expired, was already answered, or the server did
  not answer. A request that is still open can be tried again. After the approval the
  browser points back to the terminal, which says how the login ended.
- **No access**: this address has no access, or the invitation is for another one. It
  names nothing else.

Whoever was on the way to a page, such as the approval of a computer, gets back to it
after the login, the invitation or the name of the organization.

---

## Empty and error states

- An address that leads nowhere says so and links to Home.
- Someone with no device yet reads on Home and Devices how to connect a computer,
  with the command to run there.
- An empty page says what is missing and links to the way out: clear the
  filters, use a longer window, or go to the last day with work.
- A value that does not exist reads `n/a`. A cost with unpriced tokens reads
  `(partial)`, and an estimate starts with `~`.
- When `prosa-server` cannot be reached, a page whose window is in memory shows
  it for up to five minutes, unless the viewer sees other people. A window that is not, a search, a topic of Insights
  whose report is not kept, and Devices answer with status 502 and a page that
  says so, offers **Try again** and has the error folded. The parts that load on a
  click leave the page as it is and show the notice: a session opened from the
  list, its earlier turns and its raw transcript. A link to an open session shows
  the list without it and says that the session did not load or was not found. When
  the viewer can read it in their other organization, it offers to go there. A
  project says that its tool report did not load, and Settings says why the
  app tokens are missing. Without the saved preferences, Settings has a notice in
  the place of Appearance.
