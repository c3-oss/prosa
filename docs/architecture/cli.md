# Architecture: CLI

How the `prosa` CLI is structured internally. For the user-facing command
reference see [`../usage.md`](../usage.md). For the visual design of CLI
output see [`../cli/`](../cli/).

## Entry point

`cmd/prosa/main.go` is one-screen thin. It delegates to
`internal/cli.Execute()`, which builds the Cobra command tree, parses
flags, and dispatches.

```
cmd/prosa/main.go               thin entrypoint
└─ internal/cli/root.go         cobra root + global flags + subcommand registration
   ├─ internal/cli/<command>.go  per-command file
   └─ internal/cli/render/       rendering primitives shared across commands
```

The CLI never imports `internal/server` or `internal/panel`. The boundary
is the Connect-Go client in `internal/cli` that talks to `prosa-server`.

## Subcommands

| Command | Handler file | Notes |
| --- | --- | --- |
| `prosa` (bare) | `internal/cli/nu.go` | Default timeline view |
| `prosa sync` | `internal/cli/sync.go` (+ `sync_run.go`, `sync_summary.go`, `sync_json.go`, `sync_push.go`, `sync_reconcile.go`, `sync_denoise.go`) | Import + push, idempotent by hash |
| `prosa search` | `internal/cli/search.go` | Local FTS5 (default) or server FTS (`--remote`) |
| `prosa show` | `internal/cli/show.go` | Read a transcript or a window around a search hit in the terminal, as text or as JSON. Read the preserved file with `--raw`. |
| `prosa analytics` | `internal/cli/analytics.go` | Fixed reports, including heatmap, usage, and subagents. The heatmap report has a fixed trailing 53-week window and rejects `--last/--since/--between`. |
| `prosa login` | `internal/cli/login.go` | PKCE browser auth |
| `prosa devices …` | `internal/cli/devices.go` | `list`, `rename`, `revoke` |
| `prosa profiles …` | `internal/cli/profiles.go` | `list`, `add`, `remove`, `set-path` — manage per-agent import locations (local `profiles.json`) |
| `prosa schedule …` | `internal/cli/schedule_cmd.go` + `internal/cli/schedule/` | `install`, `status`, `uninstall` |
| `prosa prune` | `internal/cli/prune.go` | Delete local raw copies of old sessions a prior sync confirmed (`pushed_hash` equals `raw_hash`). `--older-than`, `--dry-run`, `--limit`, and the global `--agent`, `--profile` and `--project`. When none qualify, reports how many older sessions still lack that confirmation. |
| `prosa setup` | `internal/cli/setup.go` | Schedule + first sync, and a login when a server is set |

Each handler:

1. Reads relevant global flags from the cobra context.
2. Opens the local store (`store.Open(ctx, paths.StorePath())`) when needed.
3. Calls the appropriate store function or Connect client.
4. Hands the result to a renderer in `internal/cli/render/`.
5. Returns. The renderer is responsible for choosing TTY / plain / JSON.

## Global flags

Registered on the cobra root in `internal/cli/root.go`:

- `--last <duration>` (default `7d`)
- `--since <date>`
- `--between <A..B>`
- `--project <name>`
- `--device <name-or-id>`
- `--agent <name>`
- `--profile <name>`
- `--all`
- `--remote`
- `--json`
- `--no-color`

`--last`, `--since`, `--between` are mutually exclusive and parsed by
`internal/cli/window.go` (`ResolveWindow`) into a `SessionFilter.Since/Until`
pair plus a label that drives the context line. The filter is then threaded
through either the local store or the Connect client.

## Output modes

Three audiences, picked once per command and threaded through the renderer:

- **TTY** — `os.Stdout` is a terminal. Use Lipgloss styling, colors, day
  headings. See [`../cli/rendering-contract.md`](../cli/rendering-contract.md).
- **Plain** — `os.Stdout` is not a terminal. No ANSI, no day-header
  repeats, no spinners.
- **JSON** (`--json`) — NDJSON, one record per line. The shapes are a promise to
  users ([`../usage.md`](../usage.md#json-output)): fields may be added, and existing
  ones keep their names and types. `internal/cli/json_output_test.go` holds one
  golden test per command.

For `show`, a pipe receives the original bytes by default. Selecting turns with
`--turns` or `--around` switches the pipe to the numbered transcript unless the
caller asks for JSON. `--text` requests that transcript in a terminal or pipe.

Human-facing logs (project scoping hints, progress) always go to stderr.
`stdout` carries only the command's primary result, so pipelines and
scripts stay clean.

## Rendering

`internal/cli/render/` provides:

- **timeline.go** — the default `prosa` view: days, rows and the closing totals.
- **search.go** — search hit rendering with snippet highlighting.
- **text.go** — the same transcript as plain text for agents and scripts (`show --text`).
- **show.go** — the transcript of a session. **markdown.go** lays out answers from the
  Goldmark syntax tree, and **pieces.go** wraps styled text.
- **table.go** — the shared width-aligned table primitive used by
  analytics, devices, profiles and prune, with an optional bar.
- **analytics.go**, **heatmap.go** — the reports, and the two that are charts.
- **share.go** — how a set of sessions divides between projects, and their colors.
- **styles.go** — the only file with colors. **layout.go** has the small parts that views
  share: facts on the right of a heading, hints, short numbers and durations.

`internal/cli/checklist.go` writes the steps of setup, login, schedule and the result of
sync. `internal/cli/help.go` lays out `--help` in a terminal, and
`internal/cli/agents_topic.go` is the page `prosa help agents`.

Renderers do not call Cobra, do not touch the filesystem, and do not open
the store. They take typed inputs and produce output strings or stream
bytes. This keeps them testable and keeps each command file small.

## Long-running commands

`internal/cli/spinner/` holds everything that uses Bubble Tea: the view of `prosa sync`
(`sync.go`) and the line of `login` and `setup` that waits for the browser (`wait.go`).
The pattern:

- **Interactive TTY**: a view below the prompt, updated in place, without the alternate
  screen. Its last frame stays.
- **Non-interactive (cron, systemd, pipe)**: structured slog text. No
  spinner, no in-place updates. The scheduler invokes prosa this way, so
  this is the default for the production install.

The fallback decision lives in `internal/cli/sync.go` and requires both
`stdout` and `stderr` to be TTYs (`IsInteractive` in `internal/cli/term.go`).
Sync writes its summary to `stderr`, keeping `stdout` free for piped output.

The interactive branch owns the terminal for the duration of the frame, so
it swaps the *scoped* loggers of the pusher and of every importer
(`opts.Logger`) for one that tallies warn-level records; the count is
reported in the summary afterwards. The process-global `slog` default is
never touched.

## Store access

The CLI opens the local store via `store.Open(ctx, paths.StorePath())`. The
store pragmas (WAL, foreign keys ON, synchronous NORMAL) are set in
`internal/store/store.go`. Migrations run automatically on open; embedded
SQL files in `migrations/local/` are applied in order.

Each query funnels into a small set of functions:

| Function | Used by |
| --- | --- |
| `ListSessionSummaries(ctx, SessionFilter)` | Local timeline in terminal, plain and JSON output |
| `ListSessions(ctx, SessionFilter)` | Usage reports with per-request pricing |
| `SearchSummaries(ctx, query, SessionFilter, limit)` | Local search in terminal, plain and JSON output |
| `GetSessionSummary` | Local `show`, including raw and piped output |
| `GetTurns`, `GetSessionTools` | Local `show` in terminal, text and JSON output, and sync pushes |
| `GetTurnsAround` | Local `show --around` in terminal, text and JSON output |
| `TimelineTools` | Top tools for the local terminal timeline in batches of 500 sessions |
| `GetSession` | Sync pushes with per-request usage |
| `WriteSession`, `LastHash` | `sync` (importer `Sink`) |
| `ListDevicesMap` | timeline column resolution |
| `Analytics*` | `analytics` |
| `RebindLocalSessions` | `sync` and `prune`: move seed `local` sessions onto this machine's fingerprint |
| `RebindDevicesByMachineID` | `sync` and `prune`: collapse other device rows that share this machine id |
| `RecordPushed`, `RecordPushedBatch` | `sync` (push confirmation + manifest backfill) |
| `ListPruneCandidates`, `MarkPruned`, `ClearPruned` | `prune` |
| `CountOldUnconfirmed` | `prune`, when no candidate is confirmed |
| `PruneAdvisory` | `sync` (post-run Prune summary line) |

The CLI never builds SQL by hand. If a query doesn't exist, add a function
in `internal/store/<area>.go` first.

## Connect client

`internal/cli/rpc/client.go` wraps the generated Connect clients
in `gen/go/prosa/v1/`. The client:

- Reads the server URL and the bearer token from `auth.json`. Only `prosa login`
  and `prosa setup` take the URL from elsewhere: `--server`, and for setup also
  `PROSA_SERVER_URL`. No address of a server is built in.
- Attaches it as `Authorization: Bearer <token>` on every call.
- Follows a redirect only to the same scheme, host and port. Any other one ends the
  call with an error that names the new address and the `prosa login` for it.
- Builds Connect-Go RPC clients for `AuthService`, `SessionsService`,
  `DevicesService`, `AnalyticsService`.

`--remote` swaps the underlying data source from `*store.Store` to the
Connect client. The render layer doesn't care. The bare `prosa --remote` reads the list
in pages of up to 1,000 sessions, each from the last session of the one before
(`after_id`), until it has all of them or as many as `--limit` asks for.

A local search reports both a one-based turn number for `show --turns` and a
store-specific turn id for `show --around`. Remote hits have only the id.
`show --remote --around` passes it to `SessionsService.Get` with a limit of
eleven turns. Both stores return the matching turn and up to five neighbors
on each side.

## Sync internals

```
sync.go              RunE + flag wiring, importer registry, work assembly, backfill
sync_run.go          the runSyncInteractive / runSyncPlain orchestrators
sync_summary.go      syncCounts state machine + human/TTY summary rendering
sync_json.go         the --json (NDJSON) sync path
sync_push.go         per-session push to the server
sync_reconcile.go    server manifest comparison + missing-session push
sync_denoise.go      backfill / repair helpers (e.g. fix first_prompt)
schedule_cmd.go      schedule install/uninstall/status subcommands
schedule/            platform-specific install (launchd / systemd user timer)
```

The push side is documented in
[`../concepts.md#push-only-sync`](../concepts.md#push-only-sync).

The schedule install writes a LaunchAgent plist or systemd user unit that
invokes `prosa sync` at a fixed interval (default 15 min). It does not run
the sync command itself.

## Testing the CLI

- **Render layer**: golden-style tests next to the renderer
  (`internal/cli/render/timeline_test.go` is the model). Cover both TTY and
  plain output, and JSON shape.
- **Sync**: use a temp store + an in-memory Sink to test importer behavior.
  See `internal/importers/claudecode/parse_test.go` for the pattern.
- **Commands**: prefer testing the function the handler calls, not the
  Cobra wiring. Cobra-level tests rarely earn their keep here.

The default validation lane for CLI changes is:

```sh
just test ./internal/cli/... -race
```

A broader sweep: `just test-race` (full suite, race detector).

## When changing the CLI

If you touch the public surface (new subcommand, new flag, renamed flag,
changed output shape):

1. Update [`../usage.md`](../usage.md) in the same change.
2. Update the relevant `internal/cli/render/*_test.go` golden output if the
   render changed.
3. If a flag changed name or semantics, search the repo for any docs/agent
   referencing it.
4. Run the `prosa-cli-ux-reviewer` agent (or do its checks manually): TTY
   readable, plain ANSI-free, JSON parseable, project scoping on stderr,
   Bubble Tea has the cron-safe fallback.

The full lane to run before opening a PR:

```sh
just ci
```
