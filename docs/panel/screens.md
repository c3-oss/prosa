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
|                               [Search sessions  /] 3 new Settings  |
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
  It folds away up to 960 px wide, or 1290 px with an organization's name in the
  bar, and Sessions has its own.
- **new** counts the sessions that arrived or changed while the page was open,
  each one once, and links to the last 12 hours. It shows when there is one, and
  catches up after a lost connection or a way back to the page. On phones it is
  at the top, too.
- With other people in the organization, **People** is the last tab. In two
  organizations, or with an invitation waiting, the name of the current one
  stands beside **prosa** and opens a menu to go to another. A number there counts
  the invitations.
- On narrow screens Insights, Profiles, Devices, Settings and Log out move
  into a **More** menu. With **People**, the tabs after Projects are under
  **More** on a tablet too.

Data pages share a [filter row](components.md#filter-row). The time window
is remembered per page, and `?last=` sets it from the URL.

In an organization the first menu of the filter row says whose sessions the page
is about: **You**, **Everyone you see**, a team or a person. A page starts with
You. `?who=` sets it, and the texts name the person or the team. When some of them
show only figures, a note says of how many, and if a filter or a search leaves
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
- **People**: when the list is about others, a row has the name of its person. One
  whose figures alone are visible reads **Figures only** in place of the title,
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
  turns. One of the viewer says who can read it, with **Only you** to stop that. One
  that is Only you says who could read it after **Share it again**. Subagents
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

## People `/people`

For an organization with more than one person. Alone, **Settings** leads here to
invite the first other one or start another organization. The page has only that, and
a way to share what was marked as Only you, when there is any.

- **People**: who is here, with role and teams, and who was invited. Owners and
  admins invite, change and remove. An invitation has the address of the panel to
  pass on, since prosa sends no mail. Someone who left stays in the list while
  their sessions do, and an owner can delete those.
- **Teams and access** `/people/access`: the rules as sentences, "Platform can see
  the sessions of Orders". A new one is a sentence with three choices. Everyone
  reads this page, and owners and admins change it. The teams and their people are
  below. A team and a rule name who left while their sessions are still seen.
- **Who sees you** `/people/you`: the people who read the viewer's sessions, those
  who see figures, and why. **Keep everything until now to yourself** marks all
  as Only you, and **Share them all again** undoes that, also for those marked one
  by one, unless what started them stays Only you: it says how many. The way to leave is here too.
- **Activity** `/people/activity`: every change of people, teams and rules, with
  who made it. Everyone reads it.

**Who sees you has changed** stands above every page when somebody can see more of
the viewer than before: a line for each level, who gave it and when. Up to five
lines, then how many more. **See who sees you** opens the tab, and **Put away** goes
back to the same page without it.

When someone else was faster, a form is refused, says so, and the page shows how
things are now. For any other reason it keeps what was chosen.

---

## Settings `/settings`

![Settings: two shapes and twelve themes](screenshots/settings.png)

- **Language**: the same as the browser, or English, Portuguese or Spanish. Each
  one is written in itself. [`languages.md`](languages.md) says what follows it.
- **Theme**: twelve, each previewed in its own colors.
- **Shape**: Sharp or Round.
- **Time window**: the default for pages without one of their own.
- **App tokens**: create and revoke tokens that let another program read the
  analytics. A new one shows once, with a button to copy it. Where the browser does
  not let the page copy, as on an address without https, the button selects the token
  and says how to copy it.
- **Account**: the signed-in email and **Log out**.
- **Other people**, or **Organization** when there are some: the way to People. An
  owner also starts another organization here, or deletes one that has nobody
  else, by typing its name. One without a name gets it in People first.
- **Reset** clears the saved language, theme, shape, view of Home and what is folded there,
  calendar period and time windows.

Language, theme and shape apply at once and are saved for the person, so every browser
of theirs gets them. A new language loads the page again in its place, so the arrow keys
only move through the languages and Enter chooses one. When the page shows a new
app token, the language changes on the next page.

![Insights in the Night map theme with round shapes](screenshots/insights-round.png)

---

## Login `/login` and CLI approval `/cli/authorize`

Login offers GitHub, and a development form when `PROSA_PANEL_DEV_LOGIN` is
set. That form has a button for each person when there are several, by
organization, and **Become someone else** in the bar comes back to it.

CLI approval names the device that asks for access and the account it would belong
to, and has one button to approve it. **Use another account** logs out and comes back
to the same request. In a shared organization it says where the sessions go. Someone in two organizations chooses where its sessions go. In a shared one
they also choose if what is on the device already is only for them, which is
marked at first. It says why it cannot approve: the request expired, was already
answered, or the server did not answer. A request that is still open can be tried
again. After the approval the browser points back to the terminal, which says how
the login ended.

Both follow the language of the browser. The login page has a link for each
language, and the one picked there is saved with the login.

## Join `/join` and no access

An invitation says who invited, with which role and teams, and who would read the
sessions of the person and who would see figures, and what those are. They accept,
decline, or log out. Someone new who came to approve a computer gets back to that
after they accept.

Someone without an organization or an invitation gets a page that says that this
address has no access, and names nothing.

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
  the place of the language, the theme, the shape and the window.
