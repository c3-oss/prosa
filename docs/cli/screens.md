# CLI Screen Mocks

These mocks show what commands print before exiting. They are structure mocks:
color is described in the rendering contract and is not encoded in these
blocks. The [screenshots](screenshots/) show the same screens in color, with made-up
sessions.

![The timeline, a search, a part of a session, usage and the heatmap](screenshots/tour.gif)

## 1. `prosa` With Auto-Detected Project

Human TTY output prints scope context to `stderr` and timeline data to
`stdout`. The context line is intentionally compact.

```text
prosa · local · scoped to c3-oss/prosa · last 2d · device vm

Today  Wednesday, December 30          3 sessions · 2h 39m running · 2.7M tokens
────────────────────────────────────────────────────────────────────────────────

14:44 ● Speed up the first sync of a large Codex history              24m   1.5M
        claude · Bash, Read, Glob           892f902b-d23f-4824-928b-2f330c5c7fd0

11:58   Add a SQLite index for the timeline query and measure it      40m   692K
        claude · Bash, Read                 7c1f0a52-3d1e-4b8a-9a55-0e6f2b9d4c10

10:23   Speed up the first sync of a large Codex history           1h 35m   499K
        claude · Read, Bash, Edit           81f98b52-1905-4591-85b2-e75a0acd8be1


Yesterday  Tuesday, December 29            1 session · 32m running · 446K tokens
────────────────────────────────────────────────────────────────────────────────

18:38   Add a SQLite index for the timeline query and measure it      32m   446K
        codex · shell, apply_patch          9088ec8a-d3f1-4f19-95d4-e7c20e9bac31


Last 2 days                            4 sessions · 3h 11m running · 3.1M tokens

prosa show <id> opens a session · --all shows every project
```

One empty line separates two sessions and two separate the days, so that the two lines of
a session stay together and a day reads as one block.

Scope-aware suppression drops `device` (cardinality 1) and `project`
(already named in the context line) from each row. The id is whole, so
`prosa show <id>` is a copy/paste away. It is muted, because it is there to be
copied and not to be read.

The context line's tail segment reflects whichever window flag was
active. Three shapes, mutually exclusive:

```text
prosa · local · scoped to c3-oss/prosa · last 7d
prosa · local · scoped to c3-oss/prosa · since 2026-01-01
prosa · local · scoped to c3-oss/prosa · between 2026-01-01 and 2026-03-15
```

Plain output omits human context and uses one stable row per session.

```text
2026-05-30T14:24:00Z	laptop	claude-code	/Users/upsetbit/Projects/c3/c3-oss/prosa	32min	refactor sync logic	6ffc5138-41a0-426d-8058-111229e49d11
2026-05-30T12:02:00Z	laptop	codex	/Users/upsetbit/Projects/c3/c3-oss/prosa	18min	setup importer tests	57f476a0-8e11-4f6d-83a0-5b1e4df16337
2026-05-29T02:55:00Z	laptop	claude-code	/Users/upsetbit/Projects/c3/c3-oss/prosa	1h12	intent doc	1be7f3cf-4b80-4828-a3ab-6283c2ae35d2
```

## 2. `prosa --all` With Many Sessions

The global view uses the same row grammar, but project identity becomes the
primary scanning anchor after time. The bar below each day divides it between the
projects, in the colors of their names.

![Timeline of every project](screenshots/timeline.png)

The same colors on a light background:

![Timeline of every project on a light background](screenshots/timeline-light.png)

```text
prosa · local · all projects · last 7d · device vm

Today  Wednesday, December 30          5 sessions · 4h 06m running · 4.3M tokens
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━ ━━━━━━━━━━━━━━━━ ━━━━━━━━━━━━━━━━

14:44   prosa       Speed up the first sync of a large Codex hist…    24m   1.5M
        claude      Bash, Read, Glob        892f902b-d23f-4824-928b-2f330c5c7fd0

11:58   prosa       Add a SQLite index for the timeline query and…    40m   692K
        claude      Bash, Read              7c1f0a52-3d1e-4b8a-9a55-0e6f2b9d4c10

10:40   atlas-api   Why does the orders endpoint return 500 when … 2h 20m   1.1M
        claude      Bash, Edit, TodoWrite   56d2a68c-02f4-4342-b42a-80631f2642aa


Yesterday  Tuesday, December 29        2 sessions · 1h 23m running · 1.9M tokens
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━ ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━

11:25   harbor      Add keyboard navigation to the command palette    18m   933K
        claude      Bash, Read, Grep        1be7f3cf-4b80-4828-a3ab-6283c2ae35d2

09:43   infra-live  Terraform wants to recreate the load balancer… 1h 05m     1M
        codex                               cae5a871-a3a6-40a9-841f-8d71831ef5c3


Last 7 days                            7 sessions · 5h 29m running · 6.2M tokens
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━ ━━━━━━━━━━━━━━━ ━━━━━━━━━━━━━━━ ━━━━━━━━━━━━━━
■ c3-oss/prosa 2   ■ northwind/atlas-api 1   ■ northwind/harbor 1
■ northwind/infra-live 1

prosa show <id> opens a session
```

When sessions come from more than one device, its `friendly_name` (settable via
`prosa devices rename`) stands before the tools.

Plain output remains one row per session.

```text
2026-05-30T19:31:00Z	laptop	codex	/Users/upsetbit/Projects/c3/c3-oss/prosa	41min	design CLI output docs	9973cf5c-09c9-4592-8142-05c6fff7ba0d
2026-05-30T17:08:00Z	mbp	claude-code	/Users/upsetbit/Projects/_me/dotfiles	22min	fix zsh completion path	fe9eb4ad-f7d5-4124-81b1-c025d1e4d0a3
2026-05-30T14:56:00Z	remote-1	codex	/srv/infra-prod	1h04	debug deploy health check	019e240b-0ac2-7ee9-92cf-50d689faaa53
```

## 3. Timeline In A Narrow Terminal

The mocks above have 80 columns, the baseline. Below 72, tokens go away. The
project column shrinks to leave room for the prompt. At 60 columns:

```text
Today  Wednesday, December 30    5 sessions · 4h 06m running
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━ ━━━━━━━━━━━━ ━━━━━━━━━━━━

14:44   prosa      Speed up the first sync of a larg…    24m
        claude          892f902b-d23f-4824-928b-2f330c5c7fd0

11:58   prosa      Add a SQLite index for the timeli…    40m
        claude          7c1f0a52-3d1e-4b8a-9a55-0e6f2b9d4c10
```

Wider terminals show the owner of each project and longer prompts, up to 120 columns.

## 4. `prosa search "sqlite"`

Human TTY search output is an evidence list. It should make the match location
and role obvious without using a full table.

The `«sqlite»` markers below indicate where TTY highlighting is applied.

```text
search · local · scoped to c3-oss/prosa · "sqlite"

Today 13:42      Add a local «sqlite» store for session metadata and FTS
                 codex · --around 72        57f476a0-8e11-4f6d-83a0-5b1e4df16337

Yesterday 21:18  Debug the migration of the devices table
                 claude  the «sqlite» migration needs the devices seed row…
                 claude · turn 12 · --around 53
                 6ffc5138-41a0-426d-8058-111229e49d11

Dec 23 10:04     Rank search results by recency
                 Bash  «sqlite»3 store.db "EXPLAIN QUERY PLAN SELECT …"
                 codex · turn 5 · --around 16
                 019e240b-0ac2-7ee9-92cf-50d689faaa53

3 matches · prosa show <id> opens one · add --around <turn-id> for context
```

In the first hit the match is the first prompt itself, so it is written once.

Scope-aware suppression at work: project is dropped because the
context line already says "scoped to c3-oss/prosa", and device is dropped
because every hit shares the same device. When either dimension
varies across hits, it comes back as a `·`-separated segment beside the agent.

![Search hits with the matched words, the turn and the id](screenshots/search.png)

Copy the session id into `prosa show <id>` to read the transcript. For the
second hit, `--turns 12` selects just the twelfth turn. `--around 53` uses
its id to show the match with up to five turns on each side. Remote results
include `--remote` in the suggested command. Use `--raw` on its own for the
original file.

Plain output strips highlight markers and uses tab-separated rows.

```text
codex-2026-05-30-1342	codex	/Users/upsetbit/Projects/c3/c3-oss/prosa	2026-05-30 13:42	user	add a local sqlite store for session metadata and FTS	1
claude-2026-05-29-2118	claude-code	/Users/upsetbit/Projects/c3/c3-oss/prosa	2026-05-29 21:18	assistant	the sqlite migration needs the devices seed row before sessions	12
codex-2026-05-28-1004	codex	/Users/upsetbit/Projects/c3/c3-oss/prosa	2026-05-28 10:04	user	can FTS5 rank sqlite snippets by recency too?	3
```

## 5. `prosa sync` Interactive Progress

The interactive surface is bounded and updates in place. These are successive
frames, not separate appended outputs. One blank line separates the shell
prompt from the header.

![A sync of two agents with a server](screenshots/sync.gif)

```text

prosa sync                                             401 of 561 · 2s · 1s left
────────────────────────────────────────────────────────────────────────────────
✓ claude-code  ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━      357  357 new
⠹ codex        ━━━━────────────────                 44/204  43 new · 1 error
· server       waiting

  codex · …/rollout-2026-04-02T22-32-00-f0e47a9b.jsonl

errors
  codex        …/2026/04/02/rollout-2026-04-02T18-03-11-1b0c3a5d.jsonl
               parse message: missing timestamp
```

The last frame stays, and the result follows:

```text
prosa sync                                                                    4s
────────────────────────────────────────────────────────────────────────────────
✓ claude-code  ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━      357  357 new
✓ codex        ━━━━━━━━━━━━━━━━━━━━                    204  204 new
✓ server       up to date

✓ complete
  local       561 imported
  server      561 sent · 561 here, 561 there
```

A sync that finds nothing new:

```text
✓ complete
  local       561 skipped
  server      561 here, 561 there
```

When the local import succeeds but the configured server is unavailable,
`sync` stays local-first and ends with a single friendly remote status:

```text
· saved here, not sent
  local       27 imported · 1800 skipped
  server      server unavailable at http://localhost:7070; local import is saved.
              Run prosa sync again when it is back.
```

When the server answers and cannot store raw files, the line says why, for example
that its disk is full.

## 6. `prosa sync` Plain/Script Mode

Plain mode uses structured log lines and a stable summary on
`stderr`. It has no spinner, cursor movement, alternate screen, or ANSI escapes.

```text
time=2026-05-30T16:31:22-03:00 level=INFO msg=imported agent=codex session=codex-2026-05-30-1342 status=done legacy=false dur=41ms
time=2026-05-30T16:31:22-03:00 level=INFO msg=imported agent=claude-code session=claude-2026-05-29-2118 status=skipped legacy=false dur=12ms
time=2026-05-30T16:31:23-03:00 level=ERROR msg="import failed" agent=cursor path=/Users/upsetbit/.cursor/chats/session-c.jsonl legacy=false err="parse message: missing timestamp"
prosa sync · done with errors

Live:     imported 44 · skipped 51 · errors 1
Push:     sent 44 · skipped 0 · errors 0
Catch-up: sent 0 · skipped 0 · errors 0  (local 2815 · remote 2815)
Denoise:  cleaned 12 prompts
```

`Push` and `Catch-up` only appear when the device is logged in to a
prosa-server; `Denoise` only appears when at least one session's
`first_prompt` got rewritten in place.

With a legacy bundle:

```text
Live:     imported 12 · skipped 38 · errors 0
Legacy:   imported 204 · skipped 6810 · errors 3 (of 7017 catalog rows)

Legacy bundle partially mirrored in the prosa store: /Users/upsetbit/.prosa
```

## 7. `prosa setup` / `prosa login`

`setup` takes a fresh machine from zero to a self-syncing install. Without a
server, sessions stay on this computer:

```text
prosa setup

✓ store       ~/.local/share/prosa/store.db
✓ agents      claude-code · codex
              not found: cursor, gemini, antigravity, hermes, grok-build, opencode
· server      none, sessions stay on this computer
✓ scheduler   LaunchAgent, every 15m

prosa sync                                                                    1s
────────────────────────────────────────────────────────────────────────────────
✓ claude-code  ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━      357  357 new
✓ codex        ━━━━━━━━━━━━━━━━━━━━                    204  204 new

✓ complete
  local       561 imported

ready · next sync in 15m
prosa lists the sessions of the project you are in
to connect a server, run prosa login --server <URL>
```

With `--server`, `PROSA_SERVER_URL` or a saved login, setup connects that server.
Completed steps stay on screen as `✓` after the command exits:

![Setup with a server, and the first sync](screenshots/setup.gif)

```text
✓ server      https://prosa.example.com
· notice      sessions are sent to this server unredacted, secrets included

Open this URL if the browser did not start:
https://panel.example.com/cli/authorize?request_id=abc123

⠹ auth        waiting for browser approval · ctrl+c cancels
```

After approval the last line becomes `✓ auth        approved`, and the scheduler and
first sync continue from there. A login that is already saved shows
`✓ auth        already approved` and no notice.

`prosa setup --skip-scan` exits right after the scheduler row,
leaving sync for later (e.g. when the user is ready to wait).

`login` uses the auth subset:

```text
prosa login

✓ device      laptop
✓ server      https://prosa.example.com
· notice      sessions are sent to this server unredacted, secrets included

Open this URL if the browser did not start:
https://panel.example.com/cli/authorize?request_id=abc123

✓ auth        approved
✓ token       ~/.config/prosa/auth.json

prosa sync sends the sessions of this computer
```

Plain/script mode (either piped or `--non-interactive`) replaces
the ANSI redraw with stable key=value rows on `stdout`:

```text
step=cwd	value=/Users/upsetbit/Projects/c3/c3-oss/prosa
step=store	value=/Users/upsetbit/.local/share/prosa
step=agents	value=claude-code,codex,cursor,gemini
step=server	status=none
step=scheduler	status=installed	kind=LaunchAgent	interval=15m0s
step=first_scan	status=skipped
status	ready
```

With a server, that row is `step=server	value=<URL>` and a `step=auth` row
follows. The notice and the hint about a server go to `stderr`.

The browser ends on a page that says the device is approved, in the language of
the browser. The terminal says whether the login worked. What the CLI prints is
always in English.

`prosa login` plain mode keeps the auth handshake intermediate
states explicit:

```text
device	laptop
server	https://prosa.example.com
auth_url	https://panel.example.com/cli/authorize?request_id=abc123
status	waiting_for_approval
status	approved
```

## 8. Empty States And Errors

No sessions:

```text
prosa · local · last 7d

no sessions found
run `prosa sync` to import local agent history
```

No sessions with auto-scope:

```text
prosa · local · scoped to c3-oss/prosa · last 7d

no sessions found for prosa
use `prosa --all` to show every project
```

No search results:

```text
search · local · scoped to c3-oss/prosa · "sqlite"

no matches
try `--all`, widen the window, or search a broader term
```

An importer failure in a TTY sync leaves its agent with `✗`, and the command exits with
status 1:

```text
✓ claude-code  ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━      357
✗ cursor       ━                                         7  6 new · 1 error

errors
  cursor       …/chats/2026-05-29/session-c.jsonl
               parse message: missing timestamp

✗ done with errors
  local       6 imported · 357 skipped · 1 error
error: sync left something out: 1 not imported, 0 not sent; `prosa sync --verbose` names them
```

Nothing found without a terminal, on `stderr`:

```text
no matches for "lock" in the last 7d in c3-oss/prosa (9 sessions); `--all` looks in every project, `--last 90d` looks further back
```

Fatal command error:

```text
error: raw file missing: /Users/upsetbit/.local/share/prosa/raw/codex/2026/05/session.jsonl
```

## 9. `prosa show <id>`

The transcript is there to be read. Answers are Markdown, and what tools print folds.

![A session as a transcript](screenshots/show.png)

```text
Add a SQLite index for the timeline query and measure it
c3-oss/prosa · claude · vm
────────────────────────────────────────────────────────────────────────────────
started   2026-12-30 11:58 · Wednesday
duration  40m
model     claude-opus
tokens    691,563 · input 682,969 · output 8,594
tools     Bash 2 · Read 1
id        7c1f0a52-3d1e-4b8a-9a55-0e6f2b9d4c10
raw       ~/.local/share/prosa/raw/claude-code/2026/12/7c1f0a52.jsonl
────────────────────────────────────────────────────────────────────────────────

you ────────────────────────────────────────────────────────────────────── 12:27
Good. Measure it before and after with 50k sessions.

claude                                                                     12:33
  Bash
  │ BenchmarkTimeline/before-8    31   38.2 ms/op
  │ BenchmarkTimeline/after-8   1920    0.6 ms/op
  │ … 14 more lines

From 38.2 ms to 0.6 ms with 50,000 sessions.

--max-output-lines 0 shows tool output in full
```

`--text` prints the same for agents and scripts, whole and with numbered turns. Here with
`--turns 6-7 --max-output-lines 2`:

```text
id: 7c1f0a52-3d1e-4b8a-9a55-0e6f2b9d4c10
agent: claude-code
project: c3-oss/prosa
…
turns: 8 (here 6-7)

[6] user 2026-12-30T15:27:34Z
Good. Measure it before and after with 50k sessions.

[7] tool Bash 2026-12-30T15:33:25Z
BenchmarkTimeline/before-8    31   38.2 ms/op
BenchmarkTimeline/after-8   1920    0.6 ms/op
… 15 more lines
```

If the sixth turn has id 42, `--around 42` prints `→ match (--around 42)`
above it in the terminal. In a pipe or with `--text`, the heading reads
`[6] user 2026-12-30T15:27:34Z [match]`. Use `--json` for the matching
window as one object.

## 10. `prosa analytics <report>`

Tables have a bar beside the number they are about. `heatmap` and `hours` are charts.

![Tokens and cost by agent](screenshots/usage.png)

![Sessions per day in the last 53 weeks](screenshots/heatmap.png)

![Sessions per hour of the day](screenshots/hours.png)

## 11. `prosa --help`

![The help of prosa in a terminal](screenshots/help.png)
