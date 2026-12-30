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
| `prosa show` | `internal/cli/show.go` | Print preserved raw JSONL |
| `prosa analytics` | `internal/cli/analytics.go` | Fixed reports, including heatmap, usage, and subagents. The heatmap report has a fixed trailing 53-week window and rejects `--last/--since/--between`. |
| `prosa login` | `internal/cli/login.go` | PKCE browser auth |
| `prosa devices …` | `internal/cli/devices.go` | `list`, `rename`, `revoke` |
| `prosa profiles …` | `internal/cli/profiles.go` | `list`, `add`, `remove`, `set-path` — manage per-agent import locations (local `profiles.json`) |
| `prosa schedule …` | `internal/cli/schedule_cmd.go` + `internal/cli/schedule/` | `install`, `status`, `uninstall` |
| `prosa prune` | `internal/cli/prune.go` | Delete local raw copies of old sessions a prior sync confirmed (`pushed_hash` equals `raw_hash`). `--older-than`, `--dry-run`, `--limit`, and the global `--agent`, `--profile` and `--project`. When none qualify, reports how many older sessions still lack that confirmation. |
| `prosa disk …` | `internal/cli/disk.go`, `internal/cli/disk_apply.go` + `internal/disk/` | Without a subcommand, what each profile takes. `scan` sends it to the server, and `apply` removes what the owner confirmed in the panel (`--yes`, `--dry-run`). See [Disk](#disk) |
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

Human-facing logs (project scoping hints, progress) always go to stderr.
`stdout` carries only the command's primary result, so pipelines and
scripts stay clean.

## Rendering

`internal/cli/render/` provides:

- **timeline.go / timeline_test.go** — the default `prosa` view, day-grouped.
- **search.go** — search hit rendering with snippet highlighting.
- **table.go** — the shared width-aligned table primitive used by
  analytics, devices, and profiles.
- **device.go**, **prompt.go**, **cardinality.go**, **analytics.go** — small
  shared helpers for the various tabular outputs.

Renderers do not call Cobra, do not touch the filesystem, and do not open
the store. They take typed inputs and produce output strings or stream
bytes. This keeps them testable and keeps each command file small.

## Long-running commands

`prosa sync` is the only command that uses Bubble Tea. The pattern:

- **Interactive TTY**: a spinner with per-importer progress lines, updated
  in place.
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
| `GetTurns`, `GetSessionTools` | Local `show` in terminal and JSON output, and sync pushes |
| `GetSession` | Sync pushes with per-request usage |
| `WriteSession`, `LastHash` | `sync` (importer `Sink`) |
| `ListDevicesMap` | timeline column resolution |
| `Analytics*` | `analytics` |
| `RebindLocalSessions` | `sync` and `prune`: move seed `local` sessions onto this machine's fingerprint |
| `RebindDevicesByMachineID` | `sync` and `prune`: collapse other device rows that share this machine id |
| `RecordPushed`, `RecordPushedBatch` | `sync` (push confirmation + manifest backfill) |
| `ListPruneCandidates`, `MarkPruned`, `ClearPruned` | `prune`; `disk apply` uses the last two |
| `ListDiskSessions` | `disk`, `disk scan` and `disk apply` |
| `CountOldUnconfirmed` | `prune`, when no candidate is confirmed |
| `PruneAdvisory` | `sync` (post-run Prune summary line) |

The CLI never builds SQL by hand. If a query doesn't exist, add a function
in `internal/store/<area>.go` first.

## Disk

`internal/disk` measures. It walks the folders of every profile and the folder of prosa,
and puts each file into one of these:

- a **transcript** of an agent whose importer implements `importer.SessionFiles`, today
  Claude Code and Codex. It can go when the server has the same bytes;
- a **copy** in `raw/`, with the same condition;
- an **extra**: another file that `SessionOf` gives to a session, such as saved tool
  output. The server does not have it, so it is only offered beside a session of which
  everything else can go;
- anything else, which counts in the total and always stays. That includes a `.jsonl` that
  the importer does not know, and everything in a folder that it could not walk.

An **item** is a session with its subagents in one profile. The items go to the server by
number, with sizes and without paths. The files of each number stay in `disk-scan.json` in the
folder of prosa (`paths.DiskScanPath`), and `disk apply` only ever removes files that are
listed there. `disk scan` and `disk apply` hold an exclusive lock on `disk-scan.json.lock`.
A second command that needs the lock exits immediately.

After confirmation, `disk apply` walks the folders again. The whole item stays if it
gained a file, including a subagent that has yet to be imported, or if the agent
wrote to any of its files in the last 24 hours. Before removing the first file of
each item, the command checks sizes and modification times and verifies the hashes
of the transcripts and copies, including those that will stay. Missing files are
allowed so an interrupted run can resume. Any mismatch keeps the item.

The manifest and `ConfirmRaw` check the server's copies. Choosing extras requires this
check for every session in the item. Each transcript or prosa copy is checked again
under its raw lock just before removal. Extras go last. Empty folders go up to the
root of the agent. The command reports to `DiskService` before the first file, every
two seconds and at the end, and a later run takes up the items without a report.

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
