# CLI Screen Mocks

These mocks show what commands print before exiting. They are structure mocks:
color is described in the rendering contract and is not encoded in these
blocks.

## 1. `prosa` With Auto-Detected Project

Human TTY output prints scope context to `stderr` and timeline data to
`stdout`. The context line is intentionally compact.

```text
prosa · local · scoped to c3-oss/prosa · last 7d

Today
│ 11:24  claude-code  "refactor sync logic"
│        ├ id        claude-2026-05-30-1a2b3c4d
│        └ 32min · edit, bash
│
│ 09:02* codex        "setup importer tests"
│        ├ id        codex-2026-05-30-5e6f7g8h
│        └ 18min · write, grep

Yesterday
│ 23:55  claude-code  "intent doc"
│        ├ id        claude-2026-05-29-9i0j1k2l
│        └ 1h12 · edit, write, bash
```

Scope-aware suppression drops `device` (cardinality 1) and `project`
(already named in the context line) from each row. The `id` row
carries the full session id so `prosa show <id>` is a copy/paste away
— the id is rendered in `accent` and the label in `muted`, so it
reads as auxiliary metadata, not as the primary content.

The context line's tail segment reflects whichever window flag was
active. Three shapes, mutually exclusive:

```text
prosa · local · scoped to c3-oss/prosa · last 7d
prosa · local · scoped to c3-oss/prosa · since 2026-01-01
prosa · local · scoped to c3-oss/prosa · between 2026-01-01 and 2026-03-15
```

Plain output omits human context and uses one stable row per session.

```text
2026-05-30T14:24:00Z	laptop	claude-code	/Users/upsetbit/Projects/c3/c3-oss/prosa	32min	refactor sync logic
2026-05-30T12:02:00Z	laptop	codex	/Users/upsetbit/Projects/c3/c3-oss/prosa	18min	setup importer tests
2026-05-29T02:55:00Z	laptop	claude-code	/Users/upsetbit/Projects/c3/c3-oss/prosa	1h12	intent doc
```

## 2. `prosa --all` With Many Sessions

The global view uses the same row grammar, but project identity becomes the
primary scanning anchor after time.

```text
prosa · local · all projects · last 7d

Today
│ 16:31  prosa       Studio M4  codex        "design CLI output docs"
│        ├ id        codex-2026-05-30-a1b2c3d4
│        └ 41min · read, write, rg
│
│ 14:08  dotfiles    laptop     claude-code  "fix zsh completion path"
│        ├ id        claude-2026-05-30-e5f6g7h8
│        └ 22min · edit, bash
│
│ 11:56* infra-prod  remote-1   codex        "debug deploy health check"
│        ├ id        codex-2026-05-30-i9j0k1l2
│        └ 1h04 · read, bash, curl

Yesterday
│ 18:03  c3-api      remote-1   claude-code  "trace postgres migration failure"
│        ├ id        claude-2026-05-29-m3n4o5p6
│        └ 49min · bash, edit
```

The `device` column shows the device's `friendly_name` (settable via
`prosa devices rename`). When there's only one device known to the
store, the column is suppressed altogether — see `prosa` scoped (§1)
above for that case.

Plain output remains one row per session.

```text
2026-05-30T19:31:00Z	laptop	codex	/Users/upsetbit/Projects/c3/c3-oss/prosa	41min	design CLI output docs
2026-05-30T17:08:00Z	mbp	claude-code	/Users/upsetbit/Projects/_me/dotfiles	22min	fix zsh completion path
2026-05-30T14:56:00Z	remote-1	codex	/srv/infra-prod	1h04	debug deploy health check
```

## 3. Timeline In An 80-Column Terminal

At 80 columns, preserve time, active marker, project, agent, and prompt.
Shorten device before project, and truncate prompts before removing structure.

```text
prosa · local · all projects · last 7d

Today
│ 16:31  prosa       codex   laptop  "design CLI output docs"
│        ├ id        codex-2026-05-30-a1b2c3d4
│        └ 41min · read, write, rg
│
│ 11:56* infra-prod  codex   rem-1   "debug deploy health check for…"
│        ├ id        codex-2026-05-30-i9j0k1l2
│        └ 1h04 · read, bash, curl
```

Below 80 columns, the device column shrinks in place first (floor 8),
then project (floor 14); prompts absorb the rest. Keep the row
single-purpose and readable.

```text
Today
│ 16:31  prosa       codex   laptop  "design CLI…"
│        ├ id        codex-2026-05-30-a1b2c3d4
│        └ 41min · read, write, rg
│
│ 11:56* infra-prod  codex   rem-1   "debug deplo…"
│        ├ id        codex-2026-05-30-i9j0k1l2
│        └ 1h04 · read, bash, curl
```

## 4. `prosa search "sqlite"`

Human TTY search output is an evidence list. It should make the match location
and role obvious without using a full table.

The `«sqlite»` markers below indicate where TTY highlighting is applied.

```text
search · local · scoped to c3-oss/prosa · "sqlite"

│ 57f476a0-8e11-4f6d-83a0-5b1e4df16337  codex · Today 13:42
│   user       add a local «sqlite» store for session metadata and FTS
│   session    "index importer sessions"
│
│ 6ffc5138-41a0-426d-8058-111229e49d11  claude-code · Yesterday 21:18
│   assistant  the «sqlite» migration needs the devices seed row before sessions
│   session    "debug migration"
│
│ 019e240b-0ac2-7ee9-92cf-50d689faaa53  codex · Wednesday 10:04
│   user       can FTS5 rank «sqlite» snippets by recency too?
│   session    "search ranking"

3 matches · `prosa show <id>` · add `--raw` for the original file
```

Scope-aware suppression at work: project is dropped because the
context line already says "scoped to c3-oss/prosa", and device is dropped
because every hit shares the same device. When either dimension
varies across hits, that column comes back as a `·`-separated
segment in the header.

The header shows the complete session id. Copy it into `prosa show <id>`
to read the transcript or `prosa show <id> --raw` for the raw session.
Remote results include `--remote` in the suggested command.

Plain output strips highlight markers and uses tab-separated rows.

```text
codex-2026-05-30-1342	codex	/Users/upsetbit/Projects/c3/c3-oss/prosa	2026-05-30 13:42	user	add a local sqlite store for session metadata and FTS
claude-2026-05-29-2118	claude-code	/Users/upsetbit/Projects/c3/c3-oss/prosa	2026-05-29 21:18	assistant	the sqlite migration needs the devices seed row before sessions
codex-2026-05-28-1004	codex	/Users/upsetbit/Projects/c3/c3-oss/prosa	2026-05-28 10:04	user	can FTS5 rank sqlite snippets by recency too?
```

## 5. `prosa sync` Interactive Progress

The interactive surface is bounded and updates in place. These are successive
frames, not separate appended outputs. One blank line separates the shell
prompt from the header.

```text

prosa sync · local store
────────────────────────────────────────────────────────────────────────
found          codex 48 · claude-code 41 · cursor 7 · gemini 0

→ local        importing  17 / 96 · imported 12 · skipped 5 · errors 0 · 8s · eta 36s
· remote       pending
  current      codex · …/2026/05/30/session-a.jsonl
```

```text
prosa sync · local store
────────────────────────────────────────────────────────────────────────
found          codex 48 · claude-code 41 · cursor 7 · gemini 0

✓ local        24s
→ remote       reconciling  12 / 37 · sent 10 · skipped 2 · errors 0 · 4s · eta 8s
  current      remote · sess-9a3c…

errors
  cursor       …/chats/2026-05-29/session-c.jsonl
               parse message: missing timestamp
```

Final checklist frame (compact `✓` rows — counts live in the summary):

```text
✓ local        17s
✓ remote       18s · local 2 912 · remote 2 799
```

Final output after the progress program exits:

```text
prosa sync · complete

Live:     imported 44 · skipped 51 · errors 1
Push:     sent 44 · skipped 0 · errors 0
Catch-up: sent 0 · skipped 0 · errors 0  (local 2 815 · remote 2 815)
Denoise:  cleaned 12 prompts
```

`Push` and `Catch-up` only appear when the device is logged in to a
prosa-server; `Denoise` only appears when at least one session's
`first_prompt` got rewritten in place.

When the local import succeeds but the configured server is unavailable,
`sync` stays local-first and ends with a single friendly remote status:

```text
prosa sync · saved here, not sent

Live:     imported 27 · skipped 1800 · errors 0
Push:     sent 0 · skipped 0 · errors 0
Remote:   server unavailable at http://localhost:7070; local import is saved. Run `prosa sync` again when it is back.
```

When the server answers and cannot store raw files, the line says why, for example
that its disk is full.

## 6. `prosa sync` Plain/Script Mode

Plain mode uses structured log lines on `stderr` plus a stable summary on
`stdout`. It has no spinner, cursor movement, alternate screen, or ANSI escapes.

```text
time=2026-05-30T16:31:22-03:00 level=INFO msg=imported agent=codex session=codex-2026-05-30-1342 status=done legacy=false dur=41ms
time=2026-05-30T16:31:22-03:00 level=INFO msg=imported agent=claude-code session=claude-2026-05-29-2118 status=skipped legacy=false dur=12ms
time=2026-05-30T16:31:23-03:00 level=ERROR msg="import failed" agent=cursor path=/Users/upsetbit/.cursor/chats/session-c.jsonl legacy=false err="parse message: missing timestamp"
Live:    imported 44, skipped 51, errors 1
```

With a legacy bundle:

```text
Live:    imported 12, skipped 38, errors 0
Legacy:  imported 204, skipped 6810, errors 3 (of 7017 catalog rows)

Legacy bundle mirrored in the prosa store: /Users/upsetbit/.prosa
```

## 7. `prosa setup` / `prosa login`

`setup` takes a fresh machine from zero to a self-syncing install. Without a
server, sessions stay on this computer:

```text
prosa setup
cwd    /home/me/work/prosa
store  /home/me/.local/share/prosa/store.db

✓ agents       claude-code · codex · cursor · gemini
· server       none, sessions stay on this computer
✓ scheduler    LaunchAgent · every 15m0s
→ first scan

prosa sync · complete

Live:     imported 44 · skipped 0 · errors 0

ready · next sync in 15m0s
to connect a server, run `prosa login --server <URL>`
```

The agents row colors each importer by availability:
agent-style for the ones whose default roots exist on this
machine, muted for the ones with no data on disk yet.

With `--server`, `PROSA_SERVER_URL` or a saved login, setup connects that server.
Active step is `→`; completed steps stay on screen as `✓` after the command exits:

```text
✓ server       https://prosa.example.com
· notice       sessions are sent to this server unredacted, secrets included
→ auth         waiting for browser approval

Open this URL if the browser did not start:
  https://panel.example.com/cli/authorize?request_id=abc123
```

After approval, the URL block collapses in place into a single
"✓ auth approved" line, and the scheduler and first scan steps continue
from there. A login that is already saved shows "✓ auth already approved" and no
notice.

`prosa setup --skip-scan` exits right after the scheduler row,
leaving sync for later (e.g. when the user is ready to wait).

`login` uses the auth subset:

```text
prosa login

✓ device       laptop
✓ server       https://prosa.example.com
· notice       sessions are sent to this server unredacted, secrets included
→ auth         waiting for browser approval

Open this URL if the browser did not start:
  https://panel.example.com/cli/authorize?request_id=abc123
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

With a server, that row is `step=server	value=<URL>`, and `step=auth` rows follow. The
notice and the hint about a server go to `stderr`.

```text
step=server	value=https://prosa.example.com
step=auth	status=cached
step=auth	person=Marlow Reyes (marlow@example.com), Harborline
```

`setup` asks the server about the login it already has. `cached` is one that still
works, and `person` says whose it is when others use the server too. `ended` is one
that the server refuses, and a new login follows. `unchecked` means that the server
did not answer: the login is kept.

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

Importer failure in TTY sync:

```text
prosa sync · local store
────────────────────────────────────────────────────────────────────────
found          codex 48 · claude-code 41 · cursor 7 · gemini 0

→ local        importing  63 / 96 · imported 31 · skipped 31 · errors 1 · 24s · eta 12s
· remote       pending
  current      claude-code · …/projects/prosa/session-b.jsonl

errors
  cursor       …/chats/2026-05-29/session-c.jsonl
               parse message: missing timestamp
```

Project not detected:

```text
prosa · local · project not detected · showing all projects

Today
│ 16:31  prosa  laptop  codex  "design CLI output docs"
│        └ 41min · read, write, rg
```

Fatal command error:

```text
error: raw file missing: /Users/upsetbit/.local/share/prosa/raw/codex/2026/05/session.jsonl
```
