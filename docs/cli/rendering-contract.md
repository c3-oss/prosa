# CLI Rendering Contract

This document is the implementable rendering contract for Prosa CLI output.

## Modes

Every renderer supports:

- interactive TTY mode;
- plain/script mode.

Commands that support `--json` also support machine-readable mode. In
machine-readable mode, `stdout` must contain only JSON or NDJSON documented by
the command.

## Text From Sessions

Session text and the names of projects, models, tools and devices pass through
`render.Visible` before they are printed, in the terminal and in plain output. It
shows control characters as signs, such as `␛` for escape, so that they cannot
steer the terminal. Line breaks and tabs keep their meaning. `--json` and the raw
file (`--raw`, or `prosa show` in a pipe) stay exact.

## Semantic Tokens

TTY color is semantic, not decorative. Every token has a dark and a light value, and
Lipgloss picks one from the background of the terminal. The hues are those of the web
panel. `internal/cli/render/styles.go` holds them.

| Token | Meaning | On dark | On light | Treatment |
| --- | --- | --- | --- | --- |
| `foreground` | prompts, answers, numbers that matter | terminal default | terminal default | normal |
| `header` | day, title, name of an agent that speaks | terminal default | terminal default | bold |
| `soft` | names that support the text: agents in a table, scope | `#aabdc0` | `#39585e` | normal |
| `muted` | time, duration, ids, paths, hints | `#8fa5a8` | `#4b676d` | normal |
| `rail` | rules, rails and empty tracks | `#3d555d` | `#b4c6ca` | normal |
| `accent` | commands to type, the person's turns, bars | `#82cdcd` | `#005e66` | normal |
| `active` | a session that still runs | `#8ac596` | `#2e663c` | bold |
| `match` | search match | `#e0b771` | `#8d5d1c` | bold and underline |
| `success` | completed step or imported count | `#8ac596` | `#2e663c` | normal |
| `warning` | what a person should know before going on | `#e0b771` | `#8d5d1c` | normal |
| `error` | something failed | `#ec8d7a` | `#a63a2d` | normal, bold for fatal |

Two palettes stand beside the tokens:

- **Project hues.** The six largest projects of a view get one hue each. The name of a
  project picks its hue, not its rank, so a filter does not repaint the others. Smaller
  projects share a gray.
- **Heat ramp.** Four steps of one hue show how much happened on a day.

Both were checked for contrast and for color blindness on dark and light backgrounds.

### Palette Rules

- Readable content keeps the default foreground of the terminal.
- Color marks what a person looks for: the project, the match, the failure, the command
  to type next. An id is muted, because it is there to be copied.
- The color of a project always stands beside its name.
- Red is for what failed. A count of zero errors is not written at all.
- The UI must remain understandable with color disabled. Commands in hints then stand
  between backticks, and the heatmap uses shades of one glyph.
- If truecolor is unavailable, Lipgloss picks the nearest of the 256 colors.

Plain/script mode emits no ANSI sequences.

## Structural Symbols

Allowed symbols and meanings:

| Symbol | Meaning |
| --- | --- |
| `─` | rule below a heading, empty part of a track |
| `━` `╸` | bar; colored segments divide a day between projects |
| `│` | rail beside output, code and quotes |
| `■` | key of a legend, day of the heatmap |
| `▁` to `█` | columns of the hours report |
| `●` | active session |
| `✓` | completed step |
| `✗` | failed step |
| `·` | separator between facts, step that does not apply |
| `•` | item of a list in a transcript |
| `…` | truncation |

Do not use emoji.

## Output Channels

Use `stdout` for command data:

- timeline rows;
- search rows;
- analytics rows;
- raw JSONL;
- final summaries;
- JSON/NDJSON streams.

Use `stderr` for operational context:

- auto-scope notices;
- progress;
- warnings;
- importer errors;
- cancellation notices;
- logs.

Between the first and last frame of an in-place progress render, nothing
writes to `stdout` or `stderr` outside the renderer: the frame repaints by
moving the cursor over its own previous output, so an out-of-band line
desyncs that accounting. Warn-level diagnostics raised in that window are
counted and reported in the summary instead.

For non-interactive automation, progress may stream to `stderr` while the final
result remains pipeable on `stdout`.

## Timeline

Interactive timeline output groups sessions by day. A day has a heading, a line that
divides it, and two lines per session:

```text
Today  Wednesday, December 30          5 sessions · 4h 06m running · 4.3M tokens
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━ ━━━━━━━━━━━━━━━━ ━━━━━━━━━━━━━━━━
HH:MM ● project     first prompt                                duration  tokens
        agent       device · tool, tool, tool                         session-id
```

Day headings:

- today and yesterday: `Today`, `Yesterday`, with the date beside it;
- 2 to 6 days old: `N days ago`, with the date;
- 7 to 30 days old: the weekday, with the date;
- older: the date, with the weekday, and the year when it is not this one.

The totals of a day count its sessions, those that still run, the time in which at least
one session ran, and tokens. Count a session and its tokens on the local day it started.
Split running time at local midnight and count overlapping intervals once. A day with
only activity carried over from yesterday shows `continued` and the running time.
A session left open for twelve hours or more adds no time. Totals that do not fit are
dropped from the right.

The line below the heading divides the day between its projects, in their colors. In a
view of one project it is a plain rule, and the project column goes away.

Rules for rows:

- The first line says what the session was about. The second says how to find it again.
- The session id is always whole, so that it can be pasted into `prosa show <id>`. It
  moves to a line of its own when the terminal is too narrow.
- A session is active when `last_activity` is less than 10 minutes old.
- Show up to three top tools, comma-separated.
- The first prompt is truncated with `…`. The project column shrinks, down to 12 columns, to
  leave the prompt 40.
- A project label that overflows its column drops the owner segment first
  (`mz-codes/mz-operator-1` → `mz-operator-1`), unless two projects would then share a
  name; anything still too long truncates from the left (`…rator-1`).
- The view is at most 120 columns wide, so that the numbers stay near their row.

A view of several days closes with its own totals, the same bar and a legend, because the
end of the output is what a person sees first. The last line says which command comes next.

Plain timeline rows are tab-separated:

```text
started_at_utc	device	agent	project	duration	first_prompt	id
```

Do not print day headings, bars, totals or hints in plain mode.

## Scope-Aware Suppression

When the set of rows about to render share the same value for a
column, that column is dropped from every row and the value lives in
the context line instead. Applies to:

- `device`: dropped when there's only one distinct device id in the
  rendered set.
- `project`: shown in the global row order for distinct projects, including
  multiple matches for a `--project` substring. Path-only projects with the
  same basename include parent directories. The column collapses for a
  single project or an auto-detected scope.

A dropped column's value is not lost: the context line grows a
trailing `project <label>` / `device <label>` segment naming the
uniform value, e.g.

```text
prosa · local · all projects · last 1d · project mz-codes/mz-operator-1 · device tbox
```

For a single substring match, the context line names the project when
its label differs from the filter. An auto-detected scope names the
project once. The `(unscoped)` placeholder stays out of the context line.

`agent` is never dropped, even when it's uniform — agent identity is
central enough that repetition is preferable to absence.

In plain mode (pipes / `--json`), the suppression rule does not apply:
every column is always emitted so downstream scripts have a stable
column shape.

### First-prompt boilerplate

`first_prompt` rows often carry agent-injected meta-messages
(`# AGENTS.md instructions for …`, `<command-name>…</command-name>`,
`<system-reminder>…</system-reminder>`, `<environment_context>…`,
`<local-command-caveat>…</local-command-caveat>`, "You are Codex,
a coding agent", "Knowledge cutoff: …"). When the value matches one
of those known prefixes — or wraps a real prompt inside a known tag —
the renderer substitutes the muted placeholder `(no prompt)` so the row
is honest about the absence of real user content. The classifier
lives in `internal/sessiontext` and is shared by importers, the
renderer, and the SQL denoise sweep so the pattern list never
drifts. `prosa sync` runs a one-shot denoise pass that rewrites the
row in place by reopening the raw JSONL and extracting the first
non-boilerplate user message.

### Device label

`device_id` is the stable per-machine fingerprint hex. The renderer
substitutes the device's `friendly_name` (from
`prosa devices rename`) before display, trimmed to its first dot
segment so FQDN-style hostnames read like `hostname -s`
(`ip-10-0-0-1.ec2.internal` → `ip-10-0-0-1`); when no friendly_name
is known, falls back to the first 7 hex chars + `…`. Plain mode keeps
the raw fingerprint hex for script stability.

## Auto Scope Notices

When the command auto-detects a project from the current working directory,
human output prints a short notice to `stderr`. The scope label is the
normalized project identity: git remotes collapse to `owner/repo`,
paths under `$HOME` abbreviate to `~/…`.

Timeline:

```text
prosa · local · scoped to c3-oss/prosa · last 7d
```

The tail segment after scope reflects whichever window flag is active.
Exactly one of three shapes:

- `last <duration>` — rolling window from `--last` (default `7d`).
- `since <YYYY-MM-DD>` — anchored lower bound from `--since`.
- `between <YYYY-MM-DD> and <YYYY-MM-DD>` — closed range from `--between`.

Search:

```text
search · local · scoped to c3-oss/prosa · "sqlite"
```

Do not print scope notices in JSON/NDJSON mode, except when nothing was found: see
[Empty States](#empty-states).

## Width And Density

The 80-column layout is the baseline.

Preservation order:

1. command meaning;
2. time and active marker;
3. session id;
4. project;
5. prompt or search snippet;
6. duration;
7. agent;
8. tokens;
9. tools and device;
10. absolute paths.

Compression rules:

- Truncate prompt and snippet text before structural metadata.
- Drop a fact whole rather than cut it. Totals and hints lose their last parts first.
- Truncate paths from the left.
- Use `…` as the only truncation marker.
- Avoid wrapping rows. Transcripts, checklists and help wrap at spaces and keep their
  indentation.

## Search

Interactive search renders one evidence block per hit:

```text
Today 11:58      Add a SQLite index for the timeline query and measure it
                 claude  The migration is 0014_started_index.sql, and the write path…
                 prosa · codex · turn 5 · --around 42
                 7c1f0a52-3d1e-4b8a-9a55-0e6f2b9d4c10
```

Rules:

- the date stands in a column of its own, and the title of the session beside it in bold;
- the second line says who wrote the match: `you`, the agent, a tool by its name, or
  `parent` for the agent that started a subagent;
- when the match is the first prompt itself, the title carries the highlight and there is
  no second line;
- the last line shows project, agent, device and, for local hits after the first
  turn, the turn number. A match with a turn id also shows `--around <turn-id>`.
  Remote hits add `--remote` so the id stays with its source. Reserve room for
  the match details before fitting the project name.
- show the full session id for copying into `prosa show`. Move it to a line
  of its own when it does not fit.
- highlight only matched text;
- snippet truncation keeps the first match visible (the window shifts
  left with `…` on the cut sides) and never strips the highlight;
- keep snippets single-line by default;
- end with a compact match count and a hint about opening a result in context.
  Remote results use `prosa show <id> --remote`. A count such as `20+ matches`
  indicates more results on the server.

Plain search rows are tab-separated:

```text
session_id	agent	project	date	role	snippet	turn
```

`turn` is the one-based position within the session for `show --turns`.
With `--remote` this column contains `-`. For `show --around`, use the
`turn_id` from `search --json` in either store. New columns of a plain
listing go at the end, where they do not move the others.

Plain snippets contain no highlight markers unless a future flag explicitly
requests them.

## Sync

Interactive sync shows one row per agent and one for the server. [Motion](motion.md)
describes how the rows move.

```text

prosa sync                                             401 of 561 · 2s · 1s left
────────────────────────────────────────────────────────────────────────────────
✓ claude-code  ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━      357  357 new
⠹ codex        ━━━━────────────────                 44/204  43 new · 1 error
· server       waiting

  codex · …/rollout-2026-04-02T22-32-00-f0e47a9b.jsonl
```

The track of an agent is as long as its number of sessions next to the others. Once the
import ends, the rows are a chart of the sessions per agent. The last frame stays on
screen, and a short result follows:

```text
✓ complete
  local       561 imported
  server      561 sent · 561 here, 561 there
```

The TTY result leaves out what is zero. Plain output always has the same rows:

```text
prosa sync · complete

Live:     imported N · skipped N · errors N
Legacy:   imported N · skipped N · errors N (of N catalog rows)
Push:     sent N · skipped N · errors N
Catch-up: sent N · skipped N · errors N  (local L · remote R)
Prune:    N sessions (X GiB) already on the server — run `prosa prune` to reclaim disk
Remote:   server unavailable at <server>; local import is saved. Run `prosa sync` again when it is back.
```

The rows of the TTY have other names: `Live` is `local`, `Push`, `Catch-up` and `Remote` are
`server`, and `Denoise` is `prompts`. The others are the same in lowercase.

The title is `prosa sync · saved here, not sent` when `Remote` appears.
`warnings` appears in the TTY result when the run raised warn-level
diagnostics — from the importers or from the catch-up phase — that the
in-place frame could not display. `Legacy` only appears when
`--legacy-bundle` was passed. `Push` and
`Catch-up` only appear when the device is logged in to a prosa-server
(i.e. when `~/.config/prosa/auth.json` exists). `Catch-up` is the
manifest-driven reconcile that makes the remote converge to the local
set; `Catch-up: sent 0` on a re-run is the new idempotency criterion.
`Prune` appears only when prunable sessions exist (pushed over a week
ago, inactive beyond 30 days); it is advisory-only, muted in TTY, and
never prompts. The `--json` summary always carries the matching
`prunable_sessions` / `prunable_bytes` fields, zero included.
`Remote` appears only when that auth file exists but the server cannot
be reached; it replaces raw transport warnings and does not make the
local import fail. The first unreachable-server error trips a
circuit breaker: every remaining push in the run is skipped instantly
instead of paying one connection timeout per session, and connection
attempts themselves are bounded (5s dial) so an offline server delays
a sync by seconds, not hours.

Plain sync uses structured logs plus the same factual summary. It must not use
spinners, cursor movement, alternate screen, or ANSI escapes.

## Setup And Login

Setup, login, schedule and the result of sync use one checklist grammar:

```text
prosa setup

✓ store       ~/.local/share/prosa/store.db
✓ agents      claude-code · codex
              not found: cursor, gemini
✓ server      https://prosa.example.com
· notice      sessions are sent to this server unredacted, secrets included

Open this URL if the browser did not start:
https://prosa.example.com/cli/authorize?request_id=abc123

⠹ auth        waiting for browser approval · ctrl+c cancels
```

Without a server, setup has no `notice` and `auth` rows, and its last line says how
to connect one.

Rules:

- Use `✓` for completed steps, `✗` for failed ones, and a spinner for the active step.
- Use `·` for a step that does not apply or for a note.
- Use short nouns for labels.
- Print a URL once, without indentation, and never redraw it: a terminal wraps a long one,
  and a person has to be able to copy it.
- Text that does not fit wraps below itself, not below the label.
- In plain mode, print stable key/value rows.

## Show

`prosa show <session-id>` has four output shapes. Flags and TTY context determine
which one the renderer uses.

1. **Rendered (default in a TTY)** — a transcript to read. The title comes first, then
   project, agent and device, a block of facts (`started`, `duration`, `model`, `tokens`
   when usage was measured, `tools`, `parent`, `profile`, `id`, `raw`), and the turns:
   - `you` opens a turn of a person, in `accent` and with a rule, so that it is easy to
     find while scrolling. In a subagent this is `parent`. The agent has its name in bold.
   - A heading appears when the speaker changes, with the time of the turn.
   - Answers are Markdown: headings, lists, tables, quotes, code beside a rail. Text wraps
     at spaces. When a table cannot fit across the terminal, show each row as a list
     of values with their column headings.
   - What tools print and what the agent thinks stand behind a rail, below the name of the
     tool. Longer output folds after 8 lines into `… N more lines`, and lines are cut at the width.
     The last line then names the flag that shows everything.
   - What programs add to a prompt is told apart from what the person wrote: `/review`
     for a slash command, `interrupted` for an interruption, and a count for reminders.
2. **JSON (`--json`)** — a single object with `session`, `tools`,
   and `turns`. Stdout carries the JSON only; nothing else.
3. **Text (`--text`, also the default for `--turns` and `--around` in a pipe)** — the transcript for agents and
   scripts, the same in a terminal and in a pipe: `key: value` lines, and every turn below
   `[number] role`, with the kind, the tool and the time in UTC where there are any. No
   color, no wrapping, no automatic folding.
4. **Raw (`--raw`, `--remote --raw`, or non-TTY without flags)** —
   preserved raw JSONL bytes, byte-identical to the source. Stdout
   carries only the raw; no preface. Pipeable:
   `prosa show <id> --raw | jq`.

`--around <turn-id>` selects the matching turn and up to five earlier and
five later turns. The terminal prints `→ match (--around 42)` above a match
with id 42. Text adds `[match]` at the end of that turn's heading. JSON includes
`turn_id` on each turn in the window. Both `--text` and `--json` keep the
turn numbers within the session. Use the same source for `search` and `show`,
adding `--remote` to both for a server result. `--around` cannot be combined
with `--turns` or `--raw`.

`--max-output-lines N` limits each turn body in rendered, text and JSON output. The
truncation marker follows the last allowed line. `0` disables both the cap and automatic
folding. `--turns` selects turns by number in every shape except raw. An empty selection
is an error and leaves stdout empty.

The start of an id stands for the whole id when
only one session of this computer has it; otherwise the error lists the candidates. `--remote` fetches the same payload from
prosa-server; when combined with `--raw`, raw bytes stream through
`GetRaw`.

For a pruned session the rendered metadata block suffixes the `raw`
row with a muted `(pruned · raw on server)`, and the raw shape streams
the identical bytes through `GetRaw` — output stays byte-identical and
pipeable. Without a login, the raw shape fails with an actionable
`prosa login` error instead of a file-not-found.

## Analytics

Analytics output is a dense table with a bar beside the number it is about.

```text
agent        sessions      tokens                                           cost
────────────────────────────────────────────────────────────────────────────────
claude-code        19  23,921,937  ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━  ~$11.74
codex              13  10,935,585  ━━━━━━━━━━━━━━━━╸                      ~$7.44
────────────────────────────────────────────────────────────────────────────────
total              32  34,857,522                                        ~$19.18
```

Rules:

- headers are muted and lowercase in TTY, above one rule;
- numeric columns are right-aligned and thousands-separated;
- bars start at zero and share one scale. They go away when fewer than 8 columns are left;
- names shrink before numbers do;
- `usage` and `usage_by_model` have a row with the sum, and a line per row with input,
  output and cached tokens. `measured` appears only when it differs from `sessions`.
  A session can use several models, so `usage_by_model` leaves the total sessions cell
  blank. Mark the combined cost as partial when it covers only some tokens, or as
  estimated when all tokens have prices and any amount is an estimate;
- `projects` uses the hues of the projects;
- `PROJECT` values collapse git remotes to `owner/repo` and
  abbreviate `$HOME` paths to `~/…`; `STARTED` renders as local
  wall-clock time; `EST_COST_USD` renders as `$1,234.56`, with `~` for
  estimates and `(partial)` when some tokens are unpriced. Plain and JSON
  output retain numeric costs plus `COST_STATUS`, `PRICED_TOKENS` and
  `UNPRICED_TOKENS`;
- `heatmap` draws one column per week below the names of the months, and a legend with the
  counts of each step. A narrow terminal gets the newest weeks that fit;
- `hours` draws 24 columns with their counts on top, or a table when they do not fit;
- align columns by display width, not byte length.

Plain analytics output is tab-separated with a header row and keeps
raw values (full remotes, RFC3339 timestamps, undecorated numbers) so
scripts never see the TTY humanizations.

## Command Tables

`prosa devices list`, `prosa profiles list` and `prosa prune` share the analytics
table shape: muted headers above a rule, columns aligned by display width
(styling never shifts alignment), numeric columns right-aligned. Device `LAST SYNC` renders
as local wall-clock time in TTY and RFC3339 in plain mode; device state
uses the `success` / `error` tokens. Paths abbreviate `$HOME` to `~` in a TTY. Plain output
is tab-separated, same as analytics.

## Help

`--help` in a TTY groups the commands and sorts the flags by the question they answer:
when, which sessions, output. Descriptions wrap in a column of their own. A command lists
only the global flags that it accepts. Everywhere else, help stays as Cobra writes it.

`prosa`, `search`, `show` and `analytics` have examples. `prosa help agents` is a topic, not a command: one page
that says how to find and read sessions without a terminal.

## Empty States

Empty states are short and diagnostic.

Timeline:

```text
no sessions found
run `prosa sync` to import local agent history
```

Scoped timeline:

```text
no sessions found for prosa
use `prosa --all` to show every project
```

Search:

```text
no matches
try `--all`, widen the window, or search a broader term
```

When `--all` is already set, the hint drops the `--all` suggestion:

```text
no matches
widen the window (e.g. --last 30d) or search a broader term
```

Analytics:

```text
no rows
```

Without a terminal or with `--json` there is no context line, so one line on `stderr` says
where the command looked and how to look further:

```text
no matches for "lock" in the last 7d in c3-oss/prosa (9 sessions); `--all` looks in every project, `--last 90d` looks further back
```

It never suggests what the command did already or a flag that conflicts with one in use. A `--project` that matches no session at all
is named as such, because it is probably a typo. A search that stops at its default limit
says so on `stderr` too.

## Errors

Fatal errors use the root command format, with `error:` in bold `error` in a TTY:

```text
error: session abc123 not found
```

An error about the command line is one line too, and names what would work:

```text
error: unknown command "usage"; did you mean `prosa analytics usage`?
error: there is no report "cost"; use one of sessions, tools, models, …
```

Prefer object-first errors:

```text
error: raw file missing: /path/to/session.jsonl
```

Importer errors inside `sync` can be per-item errors and do not need to abort
the whole run if remaining items can still be processed.

Never print stack traces by default.
