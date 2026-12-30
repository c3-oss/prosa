# Architecture: importers

Each AI coding agent prosa supports has its own importer. They share one
interface and produce the same canonical session shape.

For the contract every importer must satisfy, see
[canonical-session.md](canonical-session.md). For per-agent source format
details see [`../sources/`](../sources/).

## The interface

In `pkg/importer/importer.go`:

```go
type Importer interface {
    Name() string
    DefaultRoots() []string
    RootsUnder(base string) []string
    Walk(ctx context.Context, root string) ([]string, error)
    Import(ctx context.Context, jsonlPath string, sink Sink, opts ImportOptions) (ImportResult, error)
}

type Sink interface {
    WriteSession(ctx context.Context, s session.Session, tools []session.ToolUsage, turns []session.Turn, hash string) error
    LastHash(ctx context.Context, sessionID string) (string, bool, error)
}

type SkipCache interface {
    LastImportSkip(ctx context.Context, sessionID, reason string) (string, bool, error)
    RecordImportSkip(ctx context.Context, sessionID, hash, reason string) error
}
```

- **`Name()`** — short agent key (`"claude-code"`, `"codex"`, etc.). Used
  as the directory shard for raw files and as the `agent` field in
  sessions.
- **`DefaultRoots()`** — the roots `prosa sync` walks for the `default`
  profile (e.g. `~/.claude/projects/`). Equivalent to
  `RootsUnder(<agent's default home>)`.
- **`RootsUnder(base)`** — the scan roots under a profile's base directory
  (the agent's home, e.g. `~/.codex`). The importer appends its own
  agent-specific subpath, so the sync layer never hardcodes per-agent
  layout. This is how a configured profile resolves its locations — see
  [Profiles](#profiles) below.
- **`Walk(ctx, root)`** — find candidate session files under `root`,
  returning their absolute paths. Walk is allowed to filter (e.g. skip
  files with the wrong extension or in the wrong subdirectory).
- **`Import(ctx, jsonlPath, sink, opts)`** — open the file, hash it,
  decide whether to no-op, parse it, classify its usage, and write into
  the sink. `opts.Overwrite` bypasses the idempotency short-circuit and
  the no_usage skip cache (used by `prosa sync --overwrite`).
  `opts.Logger` is where this import's diagnostics go; resolve it with
  `importerutil.Logger(opts)`, which falls back to `slog.Default()` when
  the caller left it nil. The interactive sync path passes a counting
  logger so warnings are tallied instead of written into its progress
  frame.

The `Sink` is implemented by `internal/store` (locally) and by an in-memory
fake for tests. Importers never know about SQLite, Postgres, or the server.
`SkipCache` is an optional `Sink` extension used for policy skips that do
not create a session row.

Importers that project one source file into one session should route their
`Import` implementation through `internal/importers/importerutil.RunSingleFile`.
That helper owns the shared hash/idempotency/skip/preserve/write sequence;
the per-agent package supplies only `hashAndSize`, `peekSessionID`,
`parseSession`, and `preserveRaw`. Hermes `state.db` remains bespoke because
one source file can produce many sessions — and because the raw artifact
for each of those sessions is a per-session JSONL projected from the
`messages` rows (via `importerutil.PreserveProjectedJSONL`), not the
multi-session `.db` file. See `docs/sources/hermes.md` for the projection
contract and issue #235 for the disk-exhaustion failure mode that drove
the projection.

OpenCode `opencode.db` is bespoke for the same reason: one database holds
every session, and each session's raw artifact is a per-session JSONL
projected from its session, message, and part rows. The database also
holds credentials, which stay in the source file. See
`docs/sources/opencode.md` for the projection contract.

Grok Build is bespoke for the inverse reason: one session spans **many
source files** (`summary.json`, `chat_history.jsonl`, `updates.jsonl`,
optional subagent `meta.json`). Its raw artifact is a canonical projection
of those files, hashed in memory (`importerutil.HashProjectedLines`)
before preservation so the dedup key, the sync hash, and `RawHash` are the
same value — a requirement of the server's `validateRawIntegrity` check,
which compares `sha256(raw artifact)` against the pushed `RawHash`.

## Idempotency contract

An importer must:

1. Compute `sha256(raw)` before doing any parse work.
2. **When `opts.Overwrite` is false:** ask `sink.LastHash(ctx, sessionID)`.
   If the result equals the current hash, return immediately with a no-op
   `ImportResult`.
3. **When `opts.Overwrite` is false:** ask `SkipCache` whether this same
   `(session_id, reason, hash)` was previously policy-skipped. For ordinary
   transcript files, `session_id` is the real agent session id and the
   reason is `no_usage` or `earlier_version`; for Hermes `state.db` rows that are shadowed by a
   sibling transcript, `session_id` is a synthetic
   `hermes-state-<hash[:12]>` marker with reason `state_seen`; for an
   OpenCode database, `session_id` is a synthetic
   `opencode-db-<path-hash[:12]>` marker with reason `state_seen` that holds
   the database hash of the latest import. Do not assume
   `import_skips.session_id` joins to `sessions.id` without checking the
   reason.
4. Parse the file and obtain a `session.UsageState` from the parser. Call
   `importpolicy.ClassifyForImport(state)`:
   - `DecisionSkipNoUsage` (state is `UsageStateExplicitZero`, i.e. the
     parser observed a usage event whose totals were all zero) → record a
     `no_usage` policy skip and return without writing the session, turns,
     tools, raw copy, or sync hash.
   - `DecisionAdmit` (state is `UsageStatePresent` or `UsageStateUnknown`)
     → continue.
5. Hand the session to `importerutil.Save`, or `SaveProjected` when prosa writes
   the raw file itself. Under the raw lock of the session, it compares the version
   with the stored one, writes the raw file, and calls `sink.WriteSession`, which
   persists the session row, tool usage, turns, and the sync hash in a single
   transaction. When that fails, the raw file from before comes back, so the row and
   the file always belong together.

`--overwrite` bypasses steps 2 and 3 and the comparison in step 5. Step 4's
classification still applies because we only want to keep sessions whose
authors meant for them to be tracked.

### Which version stays

The files of an agent can go back in time: a restored backup, a file that was cut, a
copy from another machine. prosa keeps the later version of each session:

- The same bytes are always welcome.
- A file that begins with all of the stored bytes continues it, and replaces it.
- A file of Claude Code or Codex that does not, and that begins later than the stored
  version, lacks the start. The agent began it anew when the file before was gone. It is
  left out, however recent it is.
- Otherwise a version replaces the stored one when its last activity is more recent,
  or as recent with at least as many bytes.
- Any other version is left out too. The skip reason is `earlier_version`. The stored
  session stays as it is, and `prosa sync` counts it in the line `Kept`.

`prosa sync --overwrite` takes the version of the source in every case.

Claude Code and Codex only add to the end of their files. When a later version of
theirs does not continue the stored one, or `--overwrite` replaces a later version,
the raw file from before stays beside the new one as `<session-id>.<hash>.jsonl`.
prosa does not read or remove these files.

There is **no per-turn incremental sync**. A new hash always means "full
re-import of this session." Hashing the whole file is fast enough; this
keeps importer code simple.

Side effects an importer must perform:

- **Preserve the raw** — copy the source `.jsonl` byte-for-byte into
  `paths.RawRoot(agent)/<YYYY>/<MM>/<session-id>.jsonl`. The hash must
  match what was on disk. Two source shapes are authorized to preserve a
  **canonical per-session JSONL projection** instead of a verbatim copy:
  multi-session containers (Hermes `state.db`, OpenCode `opencode.db` —
  copying the container per session exhausts disk) and multi-file session
  directories (Grok Build —
  a single file cannot carry the session, and usage/cost provenance lives
  only in `updates.jsonl`). In both cases `RawHash` describes the
  projected artifact, and `sync --overwrite` re-imports from the source
  roots, never from raw — the projection is about raw completeness, not
  rebuildability.
- **Never alter the source** — an importer does not delete, rename, or rewrite
  the agent's files. Only `prosa disk apply` deletes some, when the owner has
  chosen them.

### Files that can be removed

An importer can also implement `importer.SessionFiles`, which lets `prosa disk` offer the
files of its agent. That is only right when all of this is true:

- each session is in a file of its own, and the agent only adds to the end of it;
- the raw file on the server is that file, byte for byte, and not a projection;
- the agent works on when the file is gone.

Claude Code and Codex implement it. `SessionIn` returns the session ID and, for a subagent,
the parent ID from the Claude Code path or the Codex `session_meta` record. This lets
`prosa disk` group subagents with their parents even before the first import.
`SessionOf` tells from its path which session another file belongs to, and has to return
`""` for whatever belongs to a project or to the agent itself, such as its memory.

## Mapping into canonical session

For each session file an importer extracts:

```go
session.Session{
    ID:             // agent-assigned, stable across re-imports
    Agent:          // importer.Name()
    DeviceID:       // device.IDOnce() — passed in via context
    Profile:        // opts.Profile — the profile this file was scanned under ("default")
    ProjectPath:    // cwd if discoverable, else nil
    ProjectRemote: // git remote of cwd if a git repo
    ProjectMarker: // .prosa.yaml project: field if present
    StartedAt:      // first record's timestamp (UTC)
    LastActivityAt:// most recent record's timestamp (UTC)
    FirstPrompt:    // first user turn, truncated to ≤200 runes
    Model:          // first model encountered in the JSONL
    RawPath:        // paths.RawRoot(agent) + computed filename
    RawHash:        // sha256 of source bytes
    RawSize:        // bytes
}
```

Plus:

- `session.TokenUsage` — aggregate token usage. Import policy admits
  positive usage and sessions without observed usage events; sessions
  whose observed usage events contain only zeros are skipped.
- `session.RequestUsage` — measured inferences and observed billing
  parameters. `Session.RequestCoverage` records whether this collection
  covers all aggregate usage. The canonical contract defines each field.
- `[]session.Turn` — message text in source order, including supported
  tool-result text. Each turn carries its kind; the canonical contract
  defines searchable content.
- `[]session.ToolUsage` — `name → count` aggregation per session.

The exact `session.Session` definition is in `pkg/session/types.go`. The
canonical contract is [canonical-session.md](canonical-session.md).

## Project identity inside the importer

If the importer can determine the cwd from the session file (Claude Code
puts it in the path; Codex stores it in `session_meta`), it tries to
resolve project identity in this order:

1. **Git remote** — `git remote get-url origin` from cwd.
2. **`.prosa.yaml` marker** — cwd or any ancestor.
3. **Fallback** — leave `ProjectPath` set and the other two nil.

The resolution helpers live in `internal/cli/projectid.go` (shared with
the timeline auto-scoping logic). Importers call them — they don't re-roll
the lookup.

## Currently registered importers

Listed in `internal/cli/agents.go` (`registeredImporters()`). The default root
is the `default` profile's scan root; other profiles scan
`RootsUnder(<their base>)`:

| Agent | Package | Default root |
| --- | --- | --- |
| `claude-code` | `internal/importers/claudecode/` | `~/.claude/projects/` |
| `codex` | `internal/importers/codex/` | `~/.codex/sessions/` |
| `cursor` | `internal/importers/cursor/` | `~/.cursor/chats/` |
| `gemini` | `internal/importers/gemini/` | `~/.gemini/tmp/` |
| `antigravity` | `internal/importers/antigravity/` | `~/.gemini/antigravity-cli/conversations/` |
| `hermes` | `internal/importers/hermes/` | `~/.hermes/sessions/` |
| `grok-build` | `internal/importers/grokbuild/` | `~/.grok/sessions/` |
| `opencode` | `internal/importers/opencode/` | `$XDG_DATA_HOME/opencode/` or `~/.local/share/opencode/` |

For per-agent source format details, see [`../sources/`](../sources/).

## Profiles

A **profile** is a named location for an agent on a device — e.g. an alternate
`CODEX_HOME` holding a second authenticated account. Every agent has a
`default` profile pointing at its standard location (`DefaultRoots()`); users
add more with `prosa profiles add <agent> <name> <path>`, where `<path>` is the
agent's home directory.

During sync, for each importer prosa resolves its effective profiles
(`internal/profiles`): the synthesized `default` plus every configured profile,
expanded into scan roots via `RootsUnder(<profile path>)`. Each session is
stamped with the profile name it was discovered under (empty → `default`),
stored in `sessions.profile`, pushed to the server, and queryable by
`(device, agent, profile)`. The name→path mapping lives only in the local
`profiles.json`; only the name travels to the server.

A new importer needs no profile-specific code beyond implementing
`RootsUnder`. `importerutil.RunSingleFile` stamps `opts.Profile` onto the
session automatically; bespoke importers (Hermes `state.db`, OpenCode
`opencode.db`, Grok Build) stamp it themselves.

## Adding a new importer

The contributing guide covers the full procedure:
[`../contributing.md#adding-a-new-importer`](../contributing.md#adding-a-new-importer).

The short version:

1. Document the source format in `docs/sources/<agent>.md`.
2. Create `internal/importers/<agent>/`. Mirror the shape of
   `internal/importers/claudecode/`.
3. Implement `Walk` and `Import`. Be paranoid about malformed records and
   partial files: skip blank lines silently, and report malformed records
   once per file with a count and the first offending line rather than
   once per record.
4. Write parser tests (`parse_test.go`) covering representative records,
   missing fields, malformed JSON, truncated files, sessions with no
   turns.
5. Register the new importer in `internal/cli/sync.go`'s importer slice.

Run before opening a PR:

```sh
just test ./internal/importers/<agent>/... -race
just test ./internal/store/... -race
just ci
```

## Reviewer focus

The `prosa-importer-reviewer` agent (read-only) checks importer changes
against:

1. Canonical-session mapping still holds.
2. Source-format assumptions match `docs/sources/<agent>.md`.
3. Session IDs, timestamps, project context, tools, first prompt, raw paths
   stay stable across re-imports.
4. Idempotency is hash-based and avoids per-turn diffing.
5. Parser tests cover representative + malformed records.

Skill backing the reviewer:
`.agents/skills/prosa-importer-session/SKILL.md`.

## What importers must not do

- Touch the network. Importers are purely local; sync is the network step.
- Open the store directly. Use the `Sink` interface.
- Drop fields silently because they don't fit the schema. If a useful field
  is missing from the canonical shape, propose a canonical-session edit.
- Special-case a single user. If a behavior is needed, document it in
  `docs/sources/<agent>.md` and put it under a flag if it's optional.
- Mutate the agent's raw files in any way.
- Call package-level `slog`. Diagnostics go through
  `importerutil.Logger(opts)` so the caller decides where they land.
