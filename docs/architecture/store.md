# Architecture: store

The local store. Where session metadata, full-text index, raw transcripts,
and sync state live on disk.

For the **why** behind the layered design see
[`../concepts.md#layered-store`](../concepts.md#layered-store). For the
server-side equivalent see [server.md](server.md).

## Two layers

```
~/.local/share/prosa/                       (overridable via PROSA_HOME)
├── store.db                                SQLite — metadata + FTS
└── raw/
    ├── claude-code/
    │   └── 2026/05/<session-id>.jsonl     raw transcript, byte-identical
    ├── codex/
    │   └── 2026/05/<session-id>.jsonl
    ├── cursor/
    │   └── ...
    ├── gemini/
    │   └── ...
    ├── antigravity/
    │   └── 2026/06/<session-id>.db        SQLite database, byte-identical
    └── grok-build/
        └── 2026/08/<session-id>.jsonl     canonical projection of the session dir
```

- **`store.db`** holds session metadata, the extracted turns for FTS, tool
  usage aggregates, sync state, and the device registry. SQLite in WAL
  mode.
- **`raw/<agent>/<YYYY>/<MM>/<session-id>.jsonl`** is the source-of-truth
  raw text. It's never altered, never listed by directory scan — every
  lookup goes through the store's `raw_path` column.

The raw layer is authoritative for content until a session is pruned by
`prosa prune`; the server's copy then takes over, reachable by session
id via `SessionsService.GetRaw`. The SQLite layer is an index of sessions
whose agent source is still on disk. The next `prosa sync` rebuilds those
rows by re-importing that source. A pruned session whose agent source is
gone stays on the server; reading its raw takes `GetRaw`, and sync does
not copy it back into the local store.

## Paths

Resolved via `internal/paths/`:

- `paths.Home()` → data root.
- `paths.StorePath()` → `Home()/store.db`.
- `paths.RawRoot(agent)` → `Home()/raw/<agent>/`.

`PROSA_HOME` overrides `Home()`. Standard `XDG_DATA_HOME` is honored when
`PROSA_HOME` is not set. No other package should know about these layouts.

## Driver and pragmas

`modernc.org/sqlite` (pure-Go, no CGO). Registered as `sqlite` in
`internal/store/store.go`.

Pragmas set on every writer open (`store.Open`):

- `journal_mode = WAL` — concurrent reads, single writer.
- `foreign_keys = ON` — schema integrity.
- `synchronous = NORMAL` — safe under WAL, faster than `FULL`.
- `busy_timeout = 5000` — ride out brief writer/reader contention
  instead of failing with `database is locked`.

The read-only open path (`store.OpenReadOnly`) is intentionally
different: it adds `mode=ro`, keeps `foreign_keys` + `busy_timeout`,
omits `journal_mode(WAL)` and `synchronous(NORMAL)` (no writes
possible), skips `mkdir` + `migrate`, and bounds the connection pool
to `SetMaxOpenConns(4)` / `SetMaxIdleConns(2)` so a single process
doesn't saturate SQLite's reader serialization. Timeline, search,
show, and analytics use it; sync uses the writer.

Two typed errors back the read-only path:

- `ErrStoreNotInitialized` — file does not exist; CLI prints "run
  `prosa sync` first".
- `ErrStoreNeedsMigration` — embedded migrations include a newer
  version than what's recorded on disk; CLI prints "run `prosa sync`
  or another write command first".

Connections live for the process lifetime. The store is not designed
for many writers; the CLI and the panel never write at the same time
on the same machine.

## Migrations

`migrations/local/` is embedded via `embed.FS`. Files are applied in
order at `store.Open()` time. A `schema_migrations` table tracks what's
applied.

| Migration | What it adds |
| --- | --- |
| `0001_init` | `devices`, `sessions`, `session_tools`, `turns`, `turns_fts` + triggers, `sync_state` |
| `0002_identity` | `sessions.project_remote`, `sessions.project_marker`, `devices.fingerprinted_at` |
| `0003_manifest_index` | composite `(device_id, id)` index on `sessions` for reconcile |
| `0004_usage_projection` | `session_usage` table + `sync_state.projection_version` |
| `0005_turns_evidence` | `turns.kind` (default `'message'`), `turns.tool_name`, indexes on both |
| `0009_session_profile` | `sessions.profile` (default `'default'`) + `(device_id, agent, profile)` index |
| `0011_push_prune` | `sync_state.pushed_at/pushed_hash/remote_uri` + `sessions.pruned_at` + partial index |
| `0012_request_usage` | `session_requests`, `sessions.request_coverage`, and the session's actual `projection_version` |
| `0013_turn_window` | Replace the session index on turns with `(session_id, ts, id)` for ordered reads around a hit |
| `0014_session_refs` | Branch and pull request history by session with exact lookup indexes |
| `0015_turn_sequence` | Reserve turn IDs across reimports so old hits cannot point to new text |

Each migration has an up and down `.sql` file. The store applies up only;
down is for manual recovery.

## Schema (current)

### `devices`

| Column | Type | Notes |
| --- | --- | --- |
| `id` | TEXT PRIMARY KEY | `hex(sha256(hostname + NUL + machine-id))[:16]` |
| `hostname` | TEXT | LocalHostName on macOS; system hostname elsewhere, with a trailing `.local` removed |
| `machine_id` | TEXT | IOPlatformUUID on macOS; `/etc/machine-id` on Linux |
| `friendly_name` | TEXT | Defaults to hostname; user-editable cross-device |
| `fingerprinted_at` | TEXT | RFC3339 of first registration |

Seeded with one `local` row at install. `prosa sync` and `prosa prune`
upsert the current fingerprint. `RebindLocalSessions` moves
`device_id = 'local'` sessions onto it. `RebindDevicesByMachineID` moves
sessions off every other row with the same non-empty `machine_id` and
deletes those rows. Rows with an empty `machine_id` stay in place.

### `sessions`

| Column | Type | Notes |
| --- | --- | --- |
| `id` | TEXT PRIMARY KEY | Agent-assigned session ID |
| `agent` | TEXT | `claude-code`, `codex`, `cursor`, `gemini`, `antigravity`, `hermes`, `grok-build`, `opencode` |
| `device_id` | TEXT FK | → `devices.id` |
| `project_path` | TEXT NULL | cwd when discoverable |
| `project_remote` | TEXT NULL | Git remote origin URL |
| `project_marker` | TEXT NULL | `.prosa.yaml project:` value |
| `started_at` | TEXT | RFC3339 UTC |
| `last_activity_at` | TEXT | RFC3339 UTC |
| `first_prompt` | TEXT NULL | Truncated user prompt |
| `model` | TEXT NULL | First model encountered |
| `raw_path` | TEXT | Absolute path to preserved JSONL |
| `raw_hash` | TEXT | sha256 of source bytes |
| `raw_size` | INTEGER | Bytes |
| `parent_session_id` | TEXT NULL | Parent on subagent/spawned sessions (`0008`) |
| `profile` | TEXT NOT NULL DEFAULT `'default'` | Per-agent, per-device profile the session was imported from (`0009`) |
| `pruned_at` | TEXT NULL | Set when the local raw copy was deleted by `prosa prune`; raw reads stream from the server (`0011`) |

Indexes:

- `idx_sessions_started_at DESC` — timeline default sort.
- `idx_sessions_last_activity DESC` — active-session detection.
- `idx_sessions_project` on `project_path`.
- `idx_sessions_project_remote`.
- `idx_sessions_project_marker`.
- `idx_sessions_agent`.
- `idx_sessions_device_id`.
- `idx_sessions_profile` on `(device_id, agent, profile)`.
- `idx_sessions_pruned` (partial: `WHERE pruned_at IS NOT NULL`).

### `session_refs`

Each row records a session ID, a kind (`branch` or `pr`) and a unique reference
within that session and kind. The index on `(kind, ref, session_id)` supports
exact filters in lists and search. A reimport replaces these rows along with
the session's other metadata.

### `session_requests`

Each row carries `(session_id, ordinal, payload)`, with a cascading foreign
key to `sessions`. The payload is JSON for one canonical `RequestUsage`;
nullable billing fields retain their presence. A session's collection is
replaced in the same transaction as its aggregate usage, tools, turns and
sync state. Sessions store request coverage and their actual projection
version, initialized from existing sync state during migration.

Usage analytics load inference collections in bounded batches and price
them through `internal/pricing` before aggregation. Results include cost
status and priced/unpriced token coverage. See
[token costs](../concepts.md#token-costs) for interpretation.

### `session_tools`

| Column | Type | Notes |
| --- | --- | --- |
| `session_id` | TEXT FK | → `sessions.id` |
| `name` | TEXT | Tool name as observed in raw |
| `count` | INTEGER | Number of invocations in this session |
| PK | `(session_id, name)` | |

Index: `idx_session_tools_name`.

### `turns`

| Column | Type | Notes |
| --- | --- | --- |
| `id` | INTEGER PRIMARY KEY | autoincrement rowid |
| `session_id` | TEXT FK | → `sessions.id` |
| `role` | TEXT | `user` \| `assistant` \| `tool` |
| `content` | TEXT | Searchable text; tool outputs land here truncated to a preview (raw stays on disk) |
| `ts` | TEXT | RFC3339 UTC |
| `kind` | TEXT NOT NULL DEFAULT `'message'` | `message` \| `tool_result` \| `operational` |
| `tool_name` | TEXT NULL | Originating tool when `kind = 'tool_result'` |

The importer reserves a range of IDs in the single row of `turn_sequence`
before replacing a session's turns. The reservation and replacement share a
transaction. This keeps SQLite from reusing IDs when the last rows disappear.
After a reimport, run the search again to get a current ID.

The `idx_turns_session_ts_id` index supports session lookups in either
chronological direction. The other indexes are `idx_turns_kind` and
`idx_turns_tool_name` (partial, `WHERE tool_name IS NOT NULL`).

### `turns_fts` (virtual, FTS5)

```sql
CREATE VIRTUAL TABLE turns_fts USING fts5(
    role,
    content,
    content='turns',
    content_rowid='id',
    tokenize='porter unicode61'
);
```

Maintained by two triggers:

- `turns_ai` — after insert on `turns`, insert into `turns_fts`.
- `turns_ad` — after delete on `turns`, delete from `turns_fts`.

Note: the local FTS uses **porter + unicode61** (stemming). The server's
FTS uses Postgres `simple` (no stemming). Queries against `--remote` may
match slightly differently than the local version.

### `sync_state`

| Column | Type | Notes |
| --- | --- | --- |
| `session_id` | TEXT PRIMARY KEY FK | → `sessions.id` |
| `last_hash` | TEXT | sha256 of the raw the importer last projected |
| `last_synced_at` | TEXT | RFC3339 UTC of that import |
| `projection_version` | INTEGER | Projection the row was imported at (`0004`) |
| `pushed_at` | TEXT NULL | RFC3339 UTC of the last server-confirmed push (`0011`) |
| `pushed_hash` | TEXT NULL | Raw hash the server confirmed holding (`0011`) |
| `remote_uri` | TEXT NULL | URI of the raw file returned by the push (`0011`) |

`last_hash`/`last_synced_at`/`projection_version` are importer state: they
short-circuit re-imports of unchanged files. `pushed_at`/`pushed_hash`/
`remote_uri` are transport state: written by the pusher on every confirmed
push and backfilled from the server manifest during reconcile. A backfill
stores the manifest's `last_synced_at` as `pushed_at`. Prune candidates
require `pushed_hash = sessions.raw_hash`.

## Public API (Go)

The store package exposes a `Store` type plus methods. Importers and CLI
commands use it; nobody else writes SQL.

```go
s, err := store.Open(ctx, paths.StorePath())
defer s.Close()
```

The timeline reads session summaries with aggregate usage and request
coverage. Pricing uses `ListSessions` to load each request alongside
those summaries.

Selected functions (full list in `internal/store/`):

| Function | What it does |
| --- | --- |
| `Open(ctx, path)` | Open + migrate (writer; sync/import only) |
| `OpenReadOnly(ctx, path)` | Read-only handle for timeline/search/show/analytics |
| `Close()` | Close the connection |
| `WriteSession(ctx, sess, tools, turns, hash)` | Insert/replace session + tools + turns + `sync_state` in one txn (the importer `Sink` entry point) |
| `UpsertSession(ctx, sess, tools)` | Insert/replace session + tools in one txn |
| `InsertTurns(ctx, sessionID, turns)` | Append turns (triggers FTS index); persists kind/tool_name |
| `LastHash(ctx, sessionID)` | Read `sync_state.last_hash` |
| `RecordSync(ctx, sessionID, hash)` | Update `sync_state` |
| `GetSessionSummary(ctx, id)` | Read one session with aggregate usage and kinds |
| `GetSession(ctx, id)` | Read one session with per-request usage |
| `GetTurns(ctx, sessionID)` | Read all turns (with kind/tool_name) |
| `GetTurnsAround(ctx, sessionID, turnID, radius)` | Seek earlier and later turns in `(ts, id)` order around a search hit |
| `TimelineTools(ctx, sessions)` | Read the three most-used named tools per session in batches |
| `GetSessionTools(ctx, sessionID)` | Read tool aggregates |
| `ListSessionSummaries(ctx, filter)` | Timeline metadata, aggregate usage and kinds, newest first, up to `SessionFilter.Limit` |
| `ListSessions(ctx, filter)` | Session summaries with per-request usage for pricing |
| `SearchSummaries(ctx, query, filter, limit)` | FTS5 hits with session summaries, snippets, turn metadata and rank |
| `Search(ctx, query, filter, limit)` | Same hits with per-request usage |
| `ListSessionsWithBoilerplatePrompt(ctx, limit)` | Denoise sweep — iterates `internal/sessiontext.Prefixes` so SQL stays in lockstep with the Go classifier; skips pruned rows |
| `ListSessionsManifest(ctx, deviceID, after, limit)` | Reconcile cursor; carries `Pruned` and `PushedHash` per row |
| `RecordPushed(ctx, sessionID, hash, uri)` | Persist a server-confirmed push into `sync_state` |
| `ForgetPushed(ctx, sessionID, hash)` | Take back the push state of a hash that the server does not have anymore |
| `RecordPushedBatch(ctx, stamps)` | Manifest-driven backfill of pushed state, keeping each entry's `last_synced_at` |
| `ListPruneCandidates(ctx, deviceID, before, scope, limit)` | Pushed, unpruned sessions inactive since `before`, narrowed by agent, profile and project |
| `CountOldUnconfirmed(ctx, deviceID, before, scope)` | Older unpruned sessions whose `pushed_hash` is missing or differs from `raw_hash` |
| `MarkPruned(ctx, sessionID, rawHash)` / `ClearPruned(ctx, sessionID)` | Guarded prune flip and its revert |
| `PruneAdvisory(ctx, deviceID, before, pushedBefore)` | Count + bytes behind the sync summary's Prune line |
| `ListDevicesMap(ctx)` | `id → friendly_name` lookup |
| `RebindLocalSessions(ctx, deviceID)` | Move `device_id = 'local'` sessions onto a fingerprint |
| `RebindDevicesByMachineID(ctx, device)` | Move sessions off other rows with the same machine id, then delete those rows |
| `Analytics*` | Per-report queries |

The `SessionFilter` type carries the parsed `--since/--until/--project/...`
flags. Importers and the CLI share it; the panel uses the equivalent
proto-defined fields against the server.

`SessionFilter.ProjectMatch` is a substring filter that ORs across
`project_path`, `project_remote`, and `project_marker` — so
`--project movaincentivo` finds sessions whether they were captured
under a local subdirectory, a normalized git remote, or an explicit
`.prosa.yaml` marker. This convenience filter intentionally uses a
leading-wildcard `LIKE` and is not B-tree-indexable; callers that know the
full identity should use `ProjectExact`, `ProjectRemote`, or `ProjectMarker`
so the query can use the project indexes. `SessionFilter.Limit > 0` caps the
returned rows (the bare `prosa --limit N` flag flows through here).

## Concurrency

WAL allows concurrent readers + a single writer. The CLI is the writer
during `prosa sync` (`store.Open`); read paths (`prosa`, `prosa show`,
`prosa search`, `prosa analytics`) call `store.OpenReadOnly`, which
adds `mode=ro` and a bounded pool — three parallel reader processes
against the same store finish without `database is locked`. The panel
doesn't read the local store at all on this machine.

No long transactions. The importer path commits one session at a time via
`WriteSession`, a single short transaction wrapping the session row, tools,
turns, and `sync_state` write so a crashed import never leaves a partial
projection. The store does not use SAVEPOINTs or batched outer transactions
across multiple sessions — empirically these regress under WAL frame walking
for our workload.

## Raw file layout

Per-session raw files are named **at preserve time** with the format
chosen by the importer (`raw/<agent>/<YYYY>/<MM>/<session-id>.jsonl`). The
absolute path lands in `sessions.raw_path`. No directory listing is ever
used to find files; everything goes through the column.

Files are written to a temporary file and then renamed. The file from before
keeps a second name, `<file>.before`, until the row is committed, and comes back
when that fails.

The folder of the store has mode `0700` and new files have `0600`. Every
`prosa sync` takes the rights of other users away from the folder and from the
database.

The supported way to remove raw files is `prosa prune`: it deletes only
raws the server re-confirmed holding. It holds the per-session raw lock
(the same lock an importer holds from rewriting the raw through the store
commit), re-checks that the file bytes still hash to that raw, flips
`sessions.pruned_at`, then unlinks. Empty `YYYY/MM` shard directories are
swept afterwards.

Removing the raw layer by hand:

```sh
rm -rf -- "$HOME/.local/share/prosa/raw"
```

…will not be detected by the store on its own; the next reference
attempt errors. The MVP does not have a `prosa fsck` command; if the raw
layer drifts, the simplest recovery is to delete `store.db` and let
`prosa sync` rebuild rows by re-importing agent sources that are still
on disk.

## Backup

There is no built-in backup. The two clean approaches:

- **Copy `store.db`** while no process is actively writing — WAL makes
  this safe with a few caveats (`PRAGMA wal_checkpoint(FULL)` first). For
  most setups, the easier path is to just push to the server.
- **Treat the server as the backup of raw bytes** — set up scheduled
  sync, lose the laptop, install on a new one, `prosa setup`, run
  `prosa sync`. The new device's store fills by re-importing agent
  sources that are on that machine. A pruned session whose source is
  gone stays on the server and is read with `GetRaw`; sync does not
  pull it back into the local store.

## When changing the store

- **New column on `sessions`**: add a migration in `migrations/local/`,
  update the Go struct in `pkg/session/types.go`, update every importer's
  mapping, update any affected query.
- **New table**: same pattern — migration plus a query file under
  `internal/store/`.
- **New query**: add a small, named function in the relevant file in
  `internal/store/<area>.go`. Don't build SQL outside the store package.
- **Schema-breaking change**: there is no online migration story here.
  Prefer additive changes; if you must break, write a clear up SQL and a
  recovery note.

Default validation lane:

```sh
just test ./internal/store/... -race
just ci
```
