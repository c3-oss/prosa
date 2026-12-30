# Usage

The full command reference for the `prosa` CLI. For install, see
[install.md](install.md). For the server + panel deployment, see
[self-hosting.md](self-hosting.md).

## First-time setup

```sh
prosa setup
```

It sets up this computer, and sessions stay on it:

1. Detection of local agent histories (`~/.claude/projects`,
   `~/.codex/sessions`, `~/.cursor/`, `~/.gemini/`,
   `~/.gemini/antigravity-cli/conversations/`, `~/.hermes/sessions/`,
   `~/.grok/sessions/`).
2. Scheduled sync install (LaunchAgent on macOS, systemd user timer on
   Linux). Default interval: 15 minutes.
3. The first sync (`--skip-scan` leaves it for later).

### Connect a server

```sh
prosa login --server <URL>
```

It opens the panel in the browser; click **Authorize this device**. From then on
`prosa sync` sends your sessions to this server. They are sent as they are:
nothing is redacted, secrets included. `prosa logout` forgets the login. To run a
server, see [self-hosting.md](self-hosting.md).

`prosa setup` does this login too when it has a server: from `--server`,
`PROSA_SERVER_URL` or a saved login.

Flags of `prosa setup`:

| Flag | Default | Notes |
| --- | --- | --- |
| `--server <URL>` | `$PROSA_SERVER_URL`, then the saved login | The server to connect. Without any, sessions stay on this computer. |
| `--interval <duration>` | `15m` | How often the scheduled job runs. |
| `--skip-scan` | | Skip the first sync. |
| `--non-interactive` | | Fail rather than prompt. Useful in scripts. |

## Daily flow

### Show the timeline

```sh
prosa                       # last 7 days, scoped to the current project if known
prosa --all                 # every project
prosa --last 30d            # broader window
prosa --last 12h --device laptop
prosa --branch fix/login --last 30d
prosa --pr 'acme/rocket#42' --all
```

The timeline groups sessions and tokens by the local day each session started.
Running time is split at midnight, with overlapping sessions counted once. A day
marked `continued` has activity from the previous day and no new sessions.

Each session shows:

- start time (with `●` if the session is currently active),
- project and agent,
- the first user prompt (truncated to fit),
- duration and tokens,
- device, when there is more than one, and main tools used,
- its id, for `prosa show <id>`.

A colored line below the heading divides the day between its projects.

Inside a known project, prosa auto-scopes to that project; `--all` overrides.

### Find sessions by branch or pull request

The timeline and `prosa search` accept `--branch` and `--pr`, locally and with
`--remote`. The branch name is exact and case-sensitive. Give the repository
with the PR number, as in `prosa search "deploy" --pr 'acme/rocket#42'`.
These filters combine with the time window and project scope.

Claude Code can record several branches and linked pull requests in one
session. A match on any recorded reference includes the session. In JSON
they appear as `branches` and `pull_requests` when present. Run `prosa sync`
after upgrading to include older sessions whose source files are still
available. Upgrade the server first for remote queries.

### Find work done in T3 Code

```sh
prosa --t3 --all --last 30d
prosa search "payment" --t3 --profile work
```

The local timeline and search can limit results to Codex, Claude Code and
OpenCode sessions used in T3 Code on this computer. Run `prosa sync` to index
the agent histories first. The filter reads native IDs from the T3 Code v2
database at `~/.t3/userdata/statev2.sqlite`. Set `T3CODE_HOME` if the server
uses another home. A missing or incompatible database affects only `--t3`.

A conversation imported into T3 Code counts once it has a run there. The
filter returns each matching session once, with the original agent and its
whole usage, including work before the first T3 Code run. It writes nothing
to either database and cannot be combined with `--remote`.

### Search across turns

```sh
prosa search "sqlite FTS"
prosa search "deploy" --last 30d --project mz-iac
prosa search "deploy" --remote        # cross-device, via the server
```

Local search uses SQLite's FTS5 (porter + unicode61). `--remote` uses the
server's Postgres `tsvector` (simple tokenizer) — useful when you want to
search across machines. Auto-scoping uses the Git remote, project marker,
or exact local path in that order. For path-only projects checked out in
different directories, use `--all` to search across paths or `--project`
to match a shared substring.

### Read a session

```sh
prosa show <session-id>                          # rendered (TTY) / raw (pipe)
prosa show 7c1f0a52                              # the first characters are enough, with --remote
                                                 # only for sessions that are here too
prosa show <session-id> --text                   # the transcript as plain text
prosa show <session-id> --turns 12-20            # only these turns; also 12, 12- and -5
prosa show <session-id> --around 42              # a local search hit in context
prosa show <session-id> --remote --around 42     # a turn id from a remote search
prosa show <session-id> --json                   # one JSON object
prosa show <session-id> --raw                    # preserved JSONL bytes
prosa show <session-id> --remote --raw           # preserved bytes from server
prosa show <session-id> --max-output-lines 20    # cap per-turn body
prosa show <session-id> --remote                 # fetch from prosa-server
```

In a TTY the default shows the session as a transcript: its metadata, then
what you and the agent wrote, with Markdown laid out. What tools print
folds after 8 lines. `--max-output-lines 0` shows all of it. A positive limit
cuts the turn body at that many lines and marks the cut, including in `--text` and `--json`.

`--text` prints the same transcript without layout: `key: value` lines, and then every turn
below a line such as `[12] assistant 2026-06-22T12:02:00Z`. There is no automatic folding.
What programs added to a prompt follows it below a name such as `(reminder)`.
Pass the `turn` from a local search to `--turns` to read that turn. In a pipe,
`--turns` defaults to text. An empty value such as `--turns=` exits with status 1
and prints nothing to stdout.

To read a search result in context, copy the session id and `--around <turn-id>`
from the terminal, or use `session.id` and `turn_id` from `prosa search --json`.
The turn id belongs to one store. Use `--remote` on both commands for a server
result. If a new import replaced the turn, repeat the search.

For example, if the third turn has id 913, `--turns 3` prints that turn alone.
`--around 913` prints it with up to five turns on each side. The terminal marks
the match with an arrow. In a pipe, `--around` defaults to numbered text
with `[match]` at the end of the selected turn's heading.
You can combine it with `--text` or `--json` and limit the lines with
`--max-output-lines`. It cannot be combined with `--turns` or `--raw`.

`--json` emits a single `{session, tools, turns}` object. With `--around`,
each turn in the window includes its `turn_id`. Tools and usage describe
the whole session. `--raw` (including with `--remote`) and pipes without
`--json`, `--text`, `--turns` or `--around` emit the preserved bytes verbatim.

For a [pruned](concepts.md#session-lifecycle) session, `--raw` and the
pipe default stream the bytes from the server (a login is required); the
rendered view stays fully local and marks the raw path with
`(pruned · raw on server)`.

### For AI agents and scripts

An agent can use prosa to learn what was done before in a project, why, and what came of
it, also when another agent did it. `prosa help agents` says how, on one page. It finds a
session, and then reads the part that it needs:

```sh
prosa search migration lock              # id, agent, path, started, role, text, turn
prosa show 7c1f0a52 --text --turns 10-14 # around the turn that matched
```

Without a terminal, `prosa` and `prosa search` print one line per session with a tab
between the columns:

| Command | Columns |
| --- | --- |
| `prosa` | started in UTC, device, agent, path, duration, first prompt, id |
| `prosa search` | id, agent, path, started in local time, role, text, turn |
| `prosa analytics <report>` | named by the first line |

A later version may add columns at the end. When nothing is found, a line on stderr says
where prosa looked and how to look further, with `--json` too. By default all search
words must appear in one turn. Locally, `OR` between words asks for any of them.
With `--remote`, search separately for each alternative. The server omits turn numbers,
so the last column of a remote search contains `-` and JSON omits `turn`.
Both local and remote JSON results include `turn_id` for `prosa show --around`.

prosa keeps what people, agents and tools wrote, but not the commands that a tool ran. Those
are in the original file, `prosa show <id> --raw`.

To make an agent think of prosa, put this in the `AGENTS.md` or `CLAUDE.md` of a project,
or in the one of your home directory:

```markdown
`prosa` has the history of all AI agent sessions on this computer. Before you ask me about
earlier work, or repeat it, search there. Start with `prosa help agents`.
```

### Sync

```sh
prosa sync                          # ad-hoc; same job the scheduler runs
prosa sync --verbose                # progress detail
prosa sync --json                   # NDJSON per session + a final summary
```

In interactive mode `prosa sync` shows one row per agent, with its progress and what
came of its sessions, and one row for the server. `ctrl+c` stops it, and the
next sync goes on from there. In a pipe or under a cron-style scheduler it falls back to a
quiet, structured log.

With `--json`, sync writes NDJSON to stdout: one
`{"type":"session","phase":"local|catchup","agent","session_id","status":"imported|skipped|error","reason":"no_usage|earlier_version","push":"sent|skipped|failed|unavailable|disabled|deferred","err"}`
record per session, then one `{"type":"summary",…}` record with the run
tally (including `prunable_sessions` and `prunable_bytes`). Diagnostics
stay on stderr.

`prosa sync` always takes the sessions of every agent and project, so it
accepts no flags that select some of them. It exits with status 1 when a
session could not be imported or sent. A server that does not answer is no
error: the import is saved, and the next sync sends it.

When the files of an agent go back to an earlier version, such as after a
restored backup, prosa keeps the later one that it has, and the line `Kept`
in the summary counts these files. `prosa sync --overwrite` takes the
version of the agent for every session.

When sessions pushed more than a week ago have been inactive for over 30
days, the sync summary adds an advisory `Prune` line with the count and
the disk a `prosa prune` would reclaim. It is informational only — sync
never deletes anything.

### Reclaiming disk

```sh
prosa prune --dry-run               # estimate from what the server lists, delete nothing
prosa prune                         # delete raws older than 30 days
prosa prune --older-than 90d        # custom age (last activity)
prosa prune --limit 100             # cap successful prunes; skips do not consume it
prosa prune --profile work          # one profile; --agent and --project narrow it too
prosa prune --json                  # NDJSON per session + a final summary
```

`prosa prune` deletes the local raw copies of sessions the server holds,
keeping every session listed, searchable, and viewable offline (turns and
analytics live in `store.db`). Safety model: a candidate needs a locally
recorded push whose hash still matches the raw, the server has to list that
hash too, whichever device sent the session last, and right before a file is deleted the server reads its own copy
whole and compares it. When that copy is damaged, missing or out of reach, the
local file stays. `--dry-run` compares only the lists, so it can count a file
that the real run keeps. It says so, writes `would_prune` (not `pruned`) for its rows, and
sets `unverified` in the summary of `--json`.
Without a login or with the server unreachable, prune errors out and deletes
nothing, dry-run included. A delete that fails exits non-zero, including under
`--json`. A pruned session's raw remains readable via `prosa show --raw`
(streamed from the server), and a re-import of a changed source restores the
local copy.

Prune covers every project of this device, whatever the current directory, unless
`--agent`, `--profile` or `--project` narrows it. It rejects `--last`, `--since` and
`--between`, since its window is `--older-than`, and `--device` and `--remote`.

### Analytics

```sh
prosa analytics sessions            # count by agent + total turns
prosa analytics tools               # top 20 tools across the window
prosa analytics models              # session distribution by model
prosa analytics projects            # sessions per project, grouped by agent
prosa analytics profiles            # sessions per device + agent + profile
prosa analytics heatmap             # trailing 53 weeks; ignores --last/--since/--between
prosa analytics usage               # token totals + estimated USD cost
prosa analytics errors              # sessions matching error heuristics
prosa analytics hours               # sessions per UTC hour of day (00-23)
prosa analytics usage_by_model      # token totals + estimated USD cost, by model
prosa analytics errors_by_model     # flagged sessions by model (same heuristic as errors)
prosa analytics subagents           # subagent fan-out per parent agent
```

`--remote` runs the report against the server. All reports honor the global
filters below, including `--last`, `--since`, `--between`, `--project`,
`--agent`, `--device`, `--profile`, and `--all`. Exception: `heatmap` has a
fixed trailing 53-week window and rejects `--last`, `--since`, and `--between`.

In a terminal, `usage_by_model` leaves the session count blank in the total row
because a session can use several models. Use `usage` for the session total.
A cost marked `(partial)` excludes some tokens with unknown prices. A leading `~`
marks an estimate.

### Profiles (per-agent locations)

A profile is a named location for an agent on this device — e.g. a second
`CODEX_HOME` for another account. Every agent has a `default` profile; add
more so sync imports from extra directories. The `<path>` is the agent's home
directory (the importer appends its own subdir, e.g. `sessions` for Codex).

```sh
prosa profiles list                            # configured profiles + session counts
prosa profiles add codex work ~/.codex-work    # scan ~/.codex-work/sessions as profile "work"
prosa profiles set-path codex work ~/.codex-2  # repoint an existing profile
prosa profiles remove codex work               # stop scanning it (keeps imported sessions)
```

Profiles are stored in the local `profiles.json` (under the prosa config dir);
each imported session records its profile name, so `prosa --profile work` and
`prosa analytics profiles` work both locally and against the server.

### Devices (cross-device)

```sh
prosa devices list
prosa devices rename <id|self> <friendly-name>
prosa devices revoke <id|self>
```

The local store only knows about this machine; `prosa devices` always
queries the server.

### Schedule control

```sh
prosa schedule install --interval 15m
prosa schedule status
prosa schedule uninstall
```

On macOS this writes a LaunchAgent plist into
`~/Library/LaunchAgents/`. On Linux it writes a user systemd timer into
`~/.config/systemd/user/`.

## Global flags

Parsed by all commands (and used as defaults for `prosa` with no
subcommand). `profiles` and `prune` reject the filters that they cannot
honor:

| Flag | Default | Notes |
| --- | --- | --- |
| `--last <duration>` | `7d` | Rolling window. Accepts `12h`, `7d`, `30d`, etc. |
| `--since <YYYY-MM-DD>` | | Anchored lower bound in UTC. |
| `--between <A..B>` | | Closed UTC range. Both ends `YYYY-MM-DD`, separated by `..`. |
| `--project <name>` | | Convenience substring filter. Matches `project_path`, `project_remote`, or `project_marker` — so `--project movaincentivo` finds sessions captured under any of the three. Because this is substring matching, large stores should prefer cwd auto-scoping when possible; auto-scoping uses exact project identity filters. |
| `--device <name-or-id>` | | Match a device friendly name or id. |
| `--agent <name>` | | One of `claude-code`, `codex`, `cursor`, `gemini`, `antigravity`, `hermes`, `grok-build`, `opencode`. |
| `--profile <name>` | | Match `sessions.profile` exactly (e.g. `default`, `work`). |
| `--all` | | Drop the auto cwd-based project scoping. |
| `--remote` | | Query the server instead of the local store. |
| `--json` | | NDJSON output, one record per line. See [JSON output](#json-output). |
| `--no-color` | | Suppress ANSI even on a TTY. |
| `--help` | | Per-command help. |

The bare `prosa` timeline accepts `--limit N` to cap the number of
returned sessions (useful for agents that want a small sample). Without
it, every session in the window is listed, also with `--remote`. `prosa
search` has its own `--limit`, and also honors `prosa --limit N search
<query>` for consistency. When both are present, the local search flag
wins. `prosa prune --limit N` caps how many sessions are pruned. Other
subcommands don't take one.

`--last`, `--since`, and `--between` are **mutually exclusive** — pick
one. Combining them surfaces an error before the store is touched.

`--json` writes machine-readable NDJSON to stdout. Human logs (project
scoping, progress messages) go to stderr so pipelines stay clean.

## Output modes

prosa renders for three audiences:

- **TTY (default in a terminal)** — day headings, tables with bars, charts, and color
  that follows a light or a dark background. See [cli/rendering-contract.md](cli/rendering-contract.md) for
  the full token palette and truncation rules.
- **Plain** (when stdout is redirected) — no ANSI, no day grouping repeats,
  no spinners. Safe for cron, scripts, pagers and [agents](#for-ai-agents-and-scripts).
- **JSON** (`--json`) — see [JSON output](#json-output).

Logs that aren't part of the command's primary output go to stderr —
including project scope hints ("scoped to c3-oss/prosa · use --all for every
project").

## JSON output

You can build on the output of `--json`. A later version may add fields; the fields
that are there keep their names and types. Names are in snake_case, numbers are
numbers, times are in RFC 3339, and the same thing has the same name in every
command. A field can be missing when it has no value, and a cost that is not known is
`null`.

`prosa show` prints one object. The other commands print one object per line. Each
example here is one of them, shortened with `…` and wrapped to fit:

```text
prosa --json
{"id":"0197…","agent":"codex","device_id":"d41d…","project":"git@github.com:c3-oss/prosa.git",
 "project_path":"/work/prosa","started_at":"2026-06-22T12:00:00Z","last_activity_at":"2026-06-22T12:30:00Z",
 "first_prompt":"fix the build","model":"gpt-5-codex","raw_path":"…","raw_hash":"…","raw_size":42,
 "usage":{"total_tokens":10,"input_tokens":7,"output_tokens":3,…},"profile":"default"}

prosa search linker --json
{"session":{"id":"0197…",…},"turn_id":913,"turn":3,"role":"assistant","kind":"message","timestamp":"2026-06-22T12:02:00Z",
 "snippet":"an error in the «linker»","match_field":"turn.content","rank":-1.5}

prosa show 0197… --json
{"session":{"id":"0197…",…},"tools":[{"tool_name":"Bash","uses":2}],
 "turns":[{"turn":1,"role":"tool","kind":"tool_result","tool_name":"Bash","timestamp":"2026-06-22T12:01:00Z","content":"exit 1"},…]}

prosa analytics usage --json
{"agent":"codex","sessions":2,"measured":1,"total_tokens":10,"input_tokens":7,"output_tokens":3,"cached_tokens":2,
 "est_cost_usd":0.0125,"cost_status":"estimated","priced_tokens":10,"unpriced_tokens":0}

prosa sync --json
{"type":"session","phase":"local","agent":"codex","session_id":"0197…","status":"imported","push":"sent"}

prosa prune --json
{"type":"session","session_id":"0197…","agent":"codex","status":"pruned","reclaimed_bytes":42}

prosa profiles list --json
{"agent":"codex","profile":"work","path":"/home/me/.codex-work","roots":["/home/me/.codex-work/sessions"],"sessions":3}

prosa profiles add codex work ~/.codex-work --json
{"action":"add","agent":"codex","profile":"work","path":"/home/me/.codex-work"}

prosa devices list --json
{"id":"d41d…","friendly_name":"Laptop","hostname":"laptop","sessions":3,"revoked":false,
 "fingerprinted_at":"2026-06-01T09:00:00Z","last_sync":"2026-06-22T12:31:00Z"}

prosa schedule status --json
{"status":"installed","installed":true,"unit":"…","interval":"15m0s"}
```

`session` in `search` and `show` is the object that the timeline prints. `turn` counts the
turns of a session from 1, and `prosa search --remote` leaves it out. The fields
of a report are its columns; the ID of a session is `session_id`, and `hour` counts
from 0 to 23 in UTC. `prosa sync` and `prosa prune` end with a line whose `type` is
`summary`.

## Environment variables

| Variable | Default | Notes |
| --- | --- | --- |
| `PROSA_HOME` | `~/.local/share/prosa` | Data root (store + raw). |
| `PROSA_SERVER_URL` | | Server that `prosa setup` connects when `--server` is absent. Sync and `--remote` use the server of the saved login. |
| `PROSA_CONFIG_HOME` | `~/.config/prosa` | Auth token and profiles. |
| `XDG_DATA_HOME` | | Honored for `PROSA_HOME` if set. |
| `XDG_CONFIG_HOME` | | Honored for `PROSA_CONFIG_HOME` if set. |
| `NO_COLOR` | | Standard. Turns color off, like `--no-color`. The layout stays. |

## Examples

A few common one-liners:

```sh
# what did I do yesterday (rolling window)
prosa --last 1d

# what did I do across Q1 2026
prosa --between 2026-01-01..2026-03-31

# everything since the V3 release tag
prosa --since 2026-05-30

# all my SQLite work, regardless of device
prosa search "sqlite" --remote --last 90d

# everything I did on mz-iac with codex (--project scopes; --all is for the
# opposite case: ignore the cwd auto-filter and show every project)
prosa --project mz-iac --agent codex

# pipe to jq
prosa --last 30d --json | jq -s '[.[] | {agent, project, started_at}]'

# show the raw of the most recent session
prosa --last 1d --json \
  | head -1 | jq -r '.id' \
  | xargs prosa show
```

## Where this maps to code

- Command implementations: `internal/cli/*.go` (see
  [architecture/cli.md](architecture/cli.md)).
- Rendering: `internal/cli/render/` (see
  [cli/rendering-contract.md](cli/rendering-contract.md)).
- Importers: `internal/importers/<agent>/` (see
  [architecture/importers.md](architecture/importers.md)).
- Store: `internal/store/` (see
  [architecture/store.md](architecture/store.md)).
