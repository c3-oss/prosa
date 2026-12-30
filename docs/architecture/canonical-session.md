# Canonical session mapping

This document is the contract every prosa importer fills out. The canonical
session, turns, request usage, cost summaries, and tool aggregates in
`pkg/session` are agent-agnostic. Per-agent source formats project into them.

When introducing a new agent, add a column / section here so the next reader
can see how each field is resolved without spelunking through importer code.

## Sync-context fields

A few `session.Session` fields are not parsed from the transcript — they come
from the sync context and are set the same way for every agent:

| Field | Source |
|---|---|
| `Agent` | `importer.Name()` |
| `DeviceID` | `device.IDOnce()` |
| `Profile` | the profile the file was scanned under (`opts.Profile`); empty normalises to `default`. A profile is a configured per-agent location on this device (e.g. an alternate `CODEX_HOME`). Stored in `sessions.profile`. Not projection-versioned: it reflects *where* a file was found, not parsed bytes, so re-importing an unchanged file does not re-tag it. |

## Turn shape

`session.Turn` carries:

| Field | Notes |
|---|---|
| `Role` | `user` \| `assistant` \| `tool` |
| `Content` | searchable text (tool outputs are truncated to a preview — raw stays on disk) |
| `Timestamp` | per-record time |
| `Kind` | `message` \| `tool_result` \| `operational`; empty reads as `message` |
| `ToolName` | populated when `Kind = tool_result`; empty otherwise |

Importers tag user/assistant chat as `KindMessage` and projected tool
outputs as `KindToolResult` with `ToolName` resolved via the agent's
own call-id linkage. Anything binary, image-only, or thinking-only
stays excluded.

## Request usage and token costs

`Session.Requests` carries measured inferences as `RequestUsage` records:

| Field | Meaning |
|---|---|
| `ID`, `Model` | Source request identity and effective model; Claude iterations have distinct identities |
| `Timestamp` | Optional inference time |
| `Usage` | Cache-inclusive input, output, cache read/write and total counters |
| `PromptTokens` | Optional full prompt length, including cached input |
| `Provider`, `ServiceTier`, `Speed`, `InferenceGeo` | Optional observed billing parameters |
| `CacheCreation5mTokens`, `CacheCreation1hTokens` | Optional separate cache-write counters |

`Session.RequestCoverage` is `none`, `partial`, or `complete`. Complete
collections reconcile with the session aggregate. Claude Code, Codex, Gemini,
Antigravity, and OpenCode project measured inferences. Hermes and Grok Build
preserve their aggregate usage; Cursor records sessions without token usage.

A request counts once, in one session. A fork takes over the history of the session it
comes from, and its usage is only what it adds:

- **Claude Code** copies the transcript, with the ids and times of its requests.
  `Store.WriteSession` leaves out every request that another session has already, so
  the session that was imported first keeps it. `Walk` returns older files first.
  Recent versions name the original in `requestSessionId`, versions up to 2.1.300 do not.
- **Codex** copies the history with its token counters, or goes on from the last
  counter without a copy, or copies the history without the counters, depending on the
  version. The parser subtracts the counter that the session began with. A record is
  copied until a turn starts whose id is newer than the session, or until a pause of a
  second, because the copy is one burst and versions up to 0.98 have no turn ids.

A fork that made no request of its own has no usage, and stays in the timeline.

SQLite and Postgres replace `session_requests` with the rest of a session's
projection in one transaction. The cost engine prices complete collections
per inference and aggregates the resulting charges. A partial collection
with a reliable session aggregate uses that aggregate as its estimated
basis. A partial collection with no aggregate supplies a partial subtotal.

`CostSummary` carries optional USD, status (`calculated`, `estimated`,
`partial`, `unavailable`), and priced/unpriced token coverage. Missing billing
parameters produce an estimate using the standard tariff. Zero-token
requests are neutral within a measured collection. Sessions with no usable
token counters have unavailable cost; a measured free model has USD zero.
A combined summary is `partial` when a member is partial or carries unpriced
tokens; members without any tokens leave the combined status untouched.

Session responses carry a derived cost summary. Uploads carry request facts
and the persisted `Session.ProjectionVersion`; costs are calculated on read.
Analytics retain their session-start filters and calendar buckets, while
tariff selection uses each inference's own timestamp and model.

## Projection version

`session.ProjectionVersion = 17`. Each stored session records its actual
projection version, and uploads and manifests transport that version.
Same-hash uploads are current when the server's stored version is at least
the uploaded version. Payloads without a version are legacy projection 13.
Available source files are re-projected during the next sync when their
stored version is older than the current importer. Recent versions:
v8 adds the `parent_session_id` column + index plus the
`Sessions.ListChildren` RPC (migrations `0008_subagent_edges`) and
starts walking Claude Code subagent JSONLs alongside parents; v9 projects
Hermes parent edges from `state.db` and transcript `parent_session_id`
fields; v10 projects Hermes `state.db` rows to per-session canonical
JSONL; v11 maps `ParentSessionID` onto the push wire and imports
Claude Code subagent transcripts under their real on-disk naming; v12
projects special-session `Kinds` into the `session_kinds` table; v13 reads
Hermes usage from the `state.db` session-row token counters and projects
them as a leading `session_usage` line.

| Version | Brought |
|---|---|
| 1 | initial cut |
| 2 | usage projection (`session_usage`) |
| 3 | `turn.kind` / `turn.tool_name`, sessiontext-cleaned `FirstPrompt` |
| 4 | importer-level no-usage filtering; Claude Code `<synthetic>` model exclusion |
| 5 | ANSI/control-char strip in `FirstPrompt` + recognize `<local-command-stdout/stderr>`; cursor/gemini/hermes routed through `sessiontext` |
| 6 | tri-state usage classification — admit sessions whose transcript carries no usage event at all (Unknown); only skip when a usage event was observed with explicit zero totals (ExplicitZero) |
| 7 | thinking blocks projected — Claude Code `content[].type=="thinking"` and Codex `response_item.type=="reasoning"` `.summary` land as `Turn{Role:"assistant", Kind:KindThinking, Content:<truncated to 4 KB>}`. FTS excludes `kind='thinking'` rows so search results stay focused on chat content. |
| 8 | subagent edge captured — `Session.ParentSessionID` set when a transcript is a Claude Code subagent (under `<parent>/subagents/agent-<id>.jsonl`) or a Codex thread spawn (`session_meta.payload.source.subagent.thread_spawn.parent_thread_id`). Claude Code's walker now picks up subagent JSONLs alongside parents. New SQL column `parent_session_id` + index (migration `0008_subagent_edges`); new RPC `Sessions.ListChildren(parent_id)` powers the panel's Subagents disclosure. |
| 9 | Hermes parent edges projected — `Session.ParentSessionID` set from `sessions.parent_session_id` in `state.db`, snapshot envelopes, and JSONL message records carrying `parent_session_id`. |
| 10 | Hermes `state.db` rows project to per-session canonical JSONL — the raw artifact for those sessions is a per-session `.jsonl` instead of the multi-session `.db` container; `raw_hash` / `raw_size` describe the projected JSONL. |
| 11 | parent edges reach the server — `sessionToProto` maps `Session.ParentSessionID` onto the wire (previously dropped at push, so the server never stored an edge). Claude Code subagent transcripts are imported under their real layouts: the walker accepts `agent-<hex>.jsonl` alongside the older `agent-<uuid>.jsonl`, both directly under `subagents/` (Agent tool) and nested at `subagents/workflows/wf_<id>/` (Workflow tool). The child session id is the filename stem because every record inside carries the parent's `sessionId`; the parent UUID is the directory above the innermost `subagents` component. |
| 12 | special-session classification projected — `Session.Kinds` carries any of `goal` (Codex `<codex_internal_context source="goal">` first user turn), `workflow` (Claude Code `Workflow` tool), `ralph-loop` (Claude Code `/ralph-loop:ralph-loop` command), and `orchestrator` (session that spawned subagents). Stored in the `session_kinds` table (migration `0010_session_kinds` local / `0013_session_kinds` server) and pushed on the wire as `Session.kinds`. `goal`/`workflow`/`ralph-loop` are derived per session by `internal/sessionkind`; `orchestrator` is edge-derived — the client reconciles it post-sweep via `store.RefreshOrchestratorKinds` and the server derives it from parent edges at push (`deriveOrchestratorKinds`). The Codex goal `<objective>` is also unwrapped into `FirstPrompt` instead of the raw scaffold. |
| 13 | Hermes usage from `state.db` session-row counters, preserved in a leading `session_usage` projection line. |
| 14 | Request-level usage and billing parameters, inference coverage, Gemini thinking output, Claude executor/advisor/compaction usage, and persisted projection versions on the wire. |
| 15 | Codex service tier and provider read from `thread_settings_applied` events as the default for the turns that follow. |
| 16 | A forked Claude Code or Codex session counts only its own requests. Migration `0013_copied_requests` applies the Claude Code rule to the sessions that are stored already, also when their source is gone. Codex sessions follow when their source is read again. |
| 17 | Codex id, cwd and provider read from `session_meta` also when `source` is a string, which it is for every session that is not a subagent. Before, their requests had no provider until a `thread_settings_applied` event. Only the first `session_meta` of a file counts, because a fork copies the one of the other session. |

## Import eligibility

Each importer's parser returns a `session.UsageState` alongside the
projected session:

| State | Meaning | Importer decision |
|---|---|---|
| `UsageStatePresent` | parser observed at least one usage event with positive totals | admit; `sess.Usage` is set |
| `UsageStateUnknown` | parser never observed a usage event (cursor by design, older codex pre-`token_count`, partial sessions) | admit; `sess.Usage` stays `nil`; no `session_usage` row written |
| `UsageStateExplicitZero` | parser observed at least one usage event whose totals were all zero | skip with reason `no_usage`; session is not upserted and its raw source is not copied |

The skip semantics for `UsageStateExplicitZero` mirror the v4/v5 behaviour:
local stores remember policy skips by `(session_id, reason, hash)` so
unchanged explicit-zero files are skipped without re-parsing on later
runs. The v6 bump invalidates pre-existing skip records so transcripts
that v4/v5 incorrectly dropped (cursor, pre-`token_count` codex) are
re-classified on the next sync.

Pass `prosa sync --overwrite` to bypass both the hash idempotency
short-circuit and the skip cache; every discovered file is re-parsed and
re-upserted, also when it is earlier than the stored version, and every local
session is re-pushed to the remote even when the manifests already agree.

## Claude Code

Source: `~/.claude/projects/<project-slug>/<session-id>.jsonl`, plus
subagent transcripts under `<session-id>/subagents/` (directly for
Agent-tool spawns, nested at `subagents/workflows/wf_<id>/` for
Workflow-tool spawns). Each line is a JSON object discriminated by
`type`. The full envelope reference is `docs/sources/claude-code.md`.

### `session.Session`

| Field | Source |
|---|---|
| `ID` | main sessions: `<session-id>` basename of the JSONL file (UUID), matching the `sessionId` field inside records. Subagents: the filename stem (`agent-<id>`) — their records carry the parent's `sessionId`, so the stem is the only stable identity |
| `Agent` | constant `"claude-code"` |
| `DeviceID` | `device.IDOnce()` |
| `ProjectPath` | first non-empty `cwd` encountered on any record |
| `StartedAt` | `min(timestamp)` over all records (RFC 3339, UTC after parse) |
| `LastActivityAt` | `max(timestamp)` over all records |
| `FirstPrompt` | first `type:user` record whose `message.content` is a string and `isMeta != true`; truncated to 200 runes with a trailing `…` |
| `Model` | first `type:assistant` record's non-`<synthetic>` `message.model` |
| `ParentSessionID` | subagents: the parent session UUID — the directory above the innermost `subagents` path component. nil for main sessions and when that directory is not UUID-shaped |
| `RawPath` | importer's destination after copy: `$PROSA_HOME/raw/claude-code/<YYYY>/<MM>/<id>.jsonl` (year/month from `StartedAt`) |
| `RawHash` | sha256 of the source file bytes at import time |
| `RawSize` | source file size at import time |

### `session.Turn` (FTS signal only)

Cut 1 populates `turns` only with the text that drives full-text search.
Tool calls, tool results, thinking blocks, and operational events are
excluded — they remain reachable via the preserved raw JSONL.

| Field | Source |
|---|---|
| `Role` | `"user"` for `type:user` records (string content); `"assistant"` for `type:assistant` records with at least one `content[].type == "text"` block |
| `Content` | for user: the `message.content` string verbatim. For assistant: `content[].text` blocks joined by `\n` |
| `Timestamp` | the record's `timestamp` |

### `session.ToolUsage`

Aggregated across the file: name → invocation count.

| Field | Source |
|---|---|
| `Name` | `tool_use.name` inside any `message.content[]` array (user `tool_result` echoes do not count) |
| `Count` | number of `tool_use` blocks with that name in the session |

### Excluded from cut 1

- `type:system` (operational events). Will project to a future `Role: "operational"` when search needs them.
- `type:assistant` `thinking` content blocks (kept hidden by default in v2; same intent here).
- `type:assistant` `tool_use` / user-side `tool_result` content (counted in `ToolUsage`, not echoed as text).
- Large tool-result artifacts in `tool-results/`. Out of scope until cut 3 (artifact projection).

## Codex CLI

Source: `~/.codex/sessions/<YYYY>/<MM>/<DD>/rollout-<local-date>T<local-time>-<UUID>.jsonl`.
Each line is one JSON object, in **one of two shapes** the parser handles:

- **Envelope** (modern files): `{type, timestamp, payload}` where `type ∈ {session_meta, turn_context, response_item, event_msg, compacted}`.
- **Legacy** (older files): bare `{type: "message"|"function_call"|...}` at top level with no `payload` wrapper. The fields that would live under `payload` sit directly on the record.

The full envelope reference is `docs/sources/codex.md`.

### `session.Session`

| Field | Source |
|---|---|
| `ID` | envelope: `session_meta.payload.id`. Legacy/missing meta: UUID suffix of the filename (`...-<UUID>.jsonl`) |
| `Agent` | constant `"codex"` |
| `DeviceID` | `device.IDOnce()` |
| `ProjectPath` | first non-empty of `session_meta.payload.cwd`, then `turn_context.payload.cwd` |
| `StartedAt` / `LastActivityAt` | `min`/`max` of every record's top-level `timestamp` (both envelope and legacy carry it) |
| `FirstPrompt` | first `response_item.payload.type=="message"` with `role=="user"` and non-empty `content[*].input_text` (legacy: first `{type:"message", role:"user"}`); whitespace-collapsed + truncated to 200 runes |
| `Model` | first `turn_context.payload.model` |
| `RawPath` / `RawHash` / `RawSize` | identical pattern to claudecode (sha256 + os.Stat; copy to `$PROSA_HOME/raw/codex/<YYYY>/<MM>/<id>.jsonl`) |

### `session.Turn`

| Role | Source |
|---|---|
| `user` | envelope: `response_item.payload.type=="message"` with `role=="user"` → `content[*].input_text` joined by `\n`. Legacy: `{type:"message", role:"user", content}` where content is a string or `[{text}]` array. |
| `assistant` | envelope: same record with `role=="assistant"` → `content[*].output_text`. Legacy: `{type:"message", role:"assistant", content}` projected the same way. |
| `developer` role | **Skipped** in cut 2 (carries templated instructions; analogous to Claude Code's `system` events). Re-evaluate when search results show gaps. |

### `session.ToolUsage`

| Field | Source |
|---|---|
| `Name` | envelope: `response_item.payload.type=="function_call".name`. Legacy: top-level `{type:"function_call", name}`. |
| `Count` | aggregated per name within the session |

### Excluded from cut 2

- `developer`-role messages (see note above).
- `response_item.payload.type=="reasoning"` (carries `encrypted_content`; opaque).
- `event_msg` operational events (exec_command_end, token_count, agent_reasoning, etc.). Their structured payloads live in the preserved raw — projection into a future `Role: "operational"` plus structured `tool_results.output_object_id` lands when reports need them.
- Subagent linkage: Codex subagents are ordinary session files; the parent thread id at `session_meta.payload.source.subagent.thread_spawn.parent_thread_id` is **not** projected (no `is_subagent` column yet).
- Legacy `{record_type: "state"}` markers — preserved in raw, ignored by the parser.

### Implementation pointer

`internal/importers/codex/` mirrors `internal/importers/claudecode/`: `importer.go` (Import wrapper), `walk.go` (filename regex), `parse.go` (streaming JSONL with 16 MiB scan buffer; handles envelope + legacy in one loop), `raw.go` (write-tmp + rename copy). The `Importer` and `Sink` interfaces in `pkg/importer/` are unchanged across agents.

## Cursor

Source: `~/.cursor/chats/<workspace-id>/<agent-id>/store.db`. Each store
is a SQLite database with two tables: `meta` (a single hex-encoded JSON
header row) and `blobs` (chat messages, plain text, and protobuf state
keyed by sha256-ish hex ids). The full reference is `docs/sources/cursor.md`.

### `session.Session`

| Field | Source |
|---|---|
| `ID` | `meta.agentId` (decoded from `meta.value` at `key='0'`); fallback: parent directory name (`<agent-id>`) |
| `Agent` | constant `"cursor"` |
| `DeviceID` | `device.IDOnce()` |
| `ProjectPath` | not recorded by Cursor; filled by `internal/projectid` against the cwd at sync time (nil cross-device) |
| `StartedAt` / `LastActivityAt` | both equal `meta.createdAt` (Unix ms, UTC) — Cursor blob rows carry no per-message timestamp |
| `FirstPrompt` | first `blobs.data` JSON object with `role=="user"` whose `content[].text` is non-empty; whitespace-collapsed + truncated to 200 runes |
| `Model` | `meta.lastUsedModel` (when present) |
| `RawPath` / `RawHash` / `RawSize` | sha256 of `store.db`; copy to `$PROSA_HOME/raw/cursor/<YYYY>/<MM>/<session-id>.db` |

### `session.Turn`

| Role | Source |
|---|---|
| `user` | `blobs.data` JSON object with `role=="user"`; text = `content[*].text` joined by `\n` (or the string form of `content` when not an array) |
| `assistant` | same shape with `role=="assistant"` |
| `tool` / `system` | **Skipped** in cut 3. `tool` rows echo tool results; `system` rows carry session-level prompts. Re-evaluate when search needs them |

Every projected turn shares the same `Timestamp == meta.createdAt` because Cursor blobs are not chronologically ordered on disk.

### `session.ToolUsage`

| Field | Source |
|---|---|
| `Name` | `content[].type=="tool-call".toolName` inside any message blob's content array |
| `Count` | aggregated per name within the session |

### Excluded from cut 3

- Protobuf root state (`meta.latestRootBlobId` → blob). Carries the canonical message ordering; without decoding it, on-disk blob order is the only signal and `StartedAt == LastActivityAt`.
- Plain-text blobs (diffs, code, paths) and any blob whose first byte is not `{` or `[`. Preserved in raw, ignored by the projection.
- JSON blobs without a `role` field (root nodes, indices). Same.
- `tool`-role messages and any non-`text` content item (`tool-call` items are counted in `ToolUsage` but their bodies are not echoed as turn text).
- `WAL`/`SHM` siblings of `store.db`. Not copied into raw; Cursor's checkpoint behavior is enough for the projection contract.

### Implementation pointer

`internal/importers/cursor/` follows the four-file shape: `importer.go` (Import wrapper, sha256-based idempotency), `walk.go` (yields every `store.db` under root, skipping siblings), `parse.go` (opens SQLite with `mode=ro&immutable=1` via `modernc.org/sqlite`, decodes the hex meta, classifies blobs), `raw.go` (write-tmp + rename copy of the `.db` only).

## Gemini CLI

Source: `~/.gemini/tmp/<projectHash-or-slug>/` containing either
`chats/session-*.json` (one envelope object per file) or `logs.json` (a
flat array of standalone records). The full reference is `docs/sources/gemini.md`.

### `session.Session`

| Field | Source |
|---|---|
| `ID` | envelope: `sessionId`. Live array: the `sessionId` of the **dominant group** (most rows for any single id in the file). Fallback for both: filename stem |
| `Agent` | constant `"gemini"` |
| `DeviceID` | `device.IDOnce()` |
| `ProjectPath` | not recorded by Gemini in the session; filled by `internal/projectid` against the cwd at sync time. The sibling `.project_root` file is observed but **not** consumed today |
| `StartedAt` | envelope: `startTime`; live: earliest message `timestamp`. Falls back to the first message timestamp seen during projection if the top-level header field is missing |
| `LastActivityAt` | envelope: `lastUpdated`; live: latest message `timestamp`. RFC3339Nano then RFC3339, UTC after parse |
| `FirstPrompt` | first `messages[].type=="user"` (envelope) or `type=="user"` row (live) with non-empty text; whitespace-collapsed + truncated to 200 runes |
| `Model` | envelope: first assistant message's `model`; live: first assistant-side `model` encountered |
| `RawPath` / `RawHash` / `RawSize` | sha256 of the source `.json`; copy to `$PROSA_HOME/raw/gemini/<YYYY>/<MM>/<session-id>.json` |

### `session.Turn`

| Role | Source |
|---|---|
| `user` | `type=="user"` → text from `content` (string or `content[*].text`) for the envelope; from `message` (or `content` as fallback) for the live array |
| `assistant` | `type=="gemini"` → text from the same fields |
| `info` / `error` | **Skipped** in cut 4. Operational records, not chat turns. Reappear later as `Role: "operational"` if reports need them |

Timestamps are per-message in both shapes.

### `session.ToolUsage`

| Field | Source |
|---|---|
| `Name` | `messages[].toolCalls[].name` (envelope only — the live `logs.json` shape carries user prompts, not assistant tool invocations) |
| `Count` | aggregated per name within the session |

### Excluded from cut 4

- `messages[].thoughts[]` — model reasoning. Preserved in raw, hidden from turns.
- `messages[].toolCalls[].args` / `.result` / `.resultDisplay` payloads. Counted via `ToolUsage`, body not echoed.
- `info` and `error` messages. Routed to operational events in a future cut.
- The `logs.json` rows belonging to non-dominant `sessionId`s in the same file. Preserved in raw, dropped from the projection.
- `~/.gemini/tmp/<slug>/.project_root`. The importer does not consume it for `ProjectPath` today (the file is observed only).
- The bundled `~/.gemini/tmp/bin/rg` binary. Not session data; never yielded by Walk.

### Implementation pointer

`internal/importers/gemini/` matches the four-file shape: `importer.go` (Import wrapper, sha256 idempotency), `walk.go` (yields `logs.json` plus every `session-*.json`), `parse.go` (dispatches on JSON shape — envelope vs. flat array — and applies the dominant-session rule to live arrays), `raw.go` (write-tmp + rename copy of the source `.json`).

## Hermes

Source: `~/.hermes/state.db` (canonical SQLite) and `~/.hermes/sessions/` (sibling
directory holding top-level `*.jsonl` transcripts, `session_*.json` snapshots,
and a `sessions.json` index). The full reference is `docs/sources/hermes.md`.

### `session.Session`

| Field | Source |
|---|---|
| `ID` | `state.db` rows: `sessions.id`. `.jsonl`: filename stem. `session_*.json`: `session_id` field; fallback: filename stem with the `session_` prefix stripped |
| `Agent` | constant `"hermes"` |
| `DeviceID` | `device.IDOnce()` |
| `ProjectPath` | not recorded by Hermes; filled by `internal/projectid` against the cwd at sync time |
| `StartedAt` | `sessions.started_at` (Unix seconds REAL → UTC) for SQLite rows. `session_start` for JSON snapshots. Earliest message `timestamp` for JSONL. Per-message timestamps may be Unix seconds or ISO strings |
| `LastActivityAt` | `sessions.ended_at` when set; otherwise the latest message timestamp. `last_updated` for JSON snapshots |
| `FirstPrompt` | first `messages.role=="user"` row (SQLite) or first user line/message (JSONL/JSON) with non-empty `content` (text or first text item of an array); whitespace-collapsed + truncated to 200 runes |
| `Model` | `sessions.model` (SQLite); `model` (JSON snapshot); first assistant-side `model` encountered (JSONL) |
| `ParentSessionID` | `sessions.parent_session_id` (SQLite); top-level `parent_session_id` (JSON snapshot); first per-message `parent_session_id` encountered (JSONL / snapshot messages) |
| `Usage` | `state.db` rows: the `sessions` token counters. `InputTokens` is `input_tokens + cache_read_tokens + cache_write_tokens` because Hermes stores uncached input alone; `CacheReadTokens`/`CachedTokens` from `cache_read_tokens`, `CacheCreationTokens` from `cache_write_tokens`, `OutputTokens` from `output_tokens`. `reasoning_tokens` is already inside `output_tokens` and is provenance only. All-zero counters classify Unknown, not ExplicitZero. `.jsonl` / `session_*.json` shapes carry no counters, so a session that defers to a fuller sibling transcript has no usage — see the dual-source gap in `docs/sources/hermes.md` |
| `RawPath` / `RawHash` / `RawSize` | per-session JSONL at `$PROSA_HOME/raw/hermes/<YYYY>/<MM>/<session-id>.jsonl`; `RawHash`/`RawSize` describe the per-session artifact. For `.jsonl` / `session_*.json` shapes the source bytes are preserved verbatim (extension follows the source); for `state.db`, each `sessions` row is projected to its own JSONL (a leading `session_usage` line when the row carries token counters, then `messages` rows + hidden reasoning/codex/tool-call columns, one per line). The multi-session `.db` is **not** copied — see issue #235 |

### `session.Turn`

| Role | Source |
|---|---|
| `user` | `messages.role=="user"` / `messages[].role=="user"`. Content = string `content` or first text item of a content array |
| `assistant` | `messages.role=="assistant"` / `messages[].role=="assistant"`. Same shape |
| `tool` / `system` | **Skipped** in cut 5. `tool` rows are tool-result echoes; `system` rows carry session-level prompts. Reappear when search needs them |

### `session.ToolUsage`

| Field | Source |
|---|---|
| `Name` | `messages.tool_calls` JSON array → each element's `name` field. Shape is OpenAI-style `[{type, function:{name, arguments}}]` or the flat `[{name, arguments}]` variant Hermes also emits; both project to the same name |
| `Count` | aggregated per name within the session |

### Excluded from cut 5

- Hidden reasoning columns: `messages.reasoning`, `messages.reasoning_content`, `messages.reasoning_details`, `messages.codex_reasoning_items`, `messages.codex_message_items`. Preserved in raw, never projected to turns.
- `sessions.system_prompt`, `sessions.model_config`, `sessions.end_reason`, `sessions.title`. Preserved in raw, not yet on `session.Session`.
- `~/.hermes/sessions/sessions.json`. Observed as an index; never yielded by Walk and never projected.
- Nested directories under `~/.hermes/sessions/` (e.g. `saved/`). Walk is intentionally non-recursive.
- **Dual-source dropped side**: when both `state.db` and a sibling `<id>.jsonl` / `session_<id>.json` describe the same session, the source with more messages wins. The other side is preserved in raw but not in the projection.

### Implementation pointer

`internal/importers/hermes/` matches the four-file shape, with a wider `parse.go`: `importer.go` dispatches on filename (`state.db`, `*.jsonl`, `session_*.json`); `walk.go` is non-recursive and yields the sibling `state.db` at `<root>/../state.db` plus top-level `.jsonl` and `session_*.json` files; `parse.go` opens SQLite with `mode=ro&immutable=1` for the multi-row state.db path, decodes JSONL with a `bufio.Scanner` for transcripts, and applies the message-count merge rule before each state.db row's projection; `raw.go` takes an explicit `ext` so the same state.db source produces N `<id>.db` raws (one per session id) without re-deriving the extension.

## Grok Build

Source: `~/.grok/sessions/<percent-encoded-cwd>/<uuidv7>/` — one directory per
session holding `summary.json` (the import anchor), `chat_history.jsonl`, and
`updates.jsonl`. The full reference is `docs/sources/grok-build.md`.

### `session.Session`

| Field | Source |
|---|---|
| `ID` | `summary.info.id`; fallback: session directory basename (mismatch is logged, `info.id` wins) |
| `Agent` | constant `"grok-build"` |
| `DeviceID` | `device.IDOnce()` |
| `ProjectPath` | `summary.info.cwd`; fallback: `url.PathUnescape` of the project directory name |
| `ProjectRemote` | pre-filled from `summary.git_remotes[0]`, then `projectid.Apply` overrides when the cwd still resolves a live remote |
| `StartedAt` | `summary.created_at` |
| `LastActivityAt` | `summary.last_active_at`; fallback `updated_at`, then `created_at` |
| `FirstPrompt` | first human user chat line (`prompt_index` present, `synthetic_reason` absent), `<user_query>` wrapper stripped, through `sessiontext.BuildFirstPrompt` (200 runes) |
| `Model` | `summary.current_model_id` (`grok-4.5`, `grok-4.6`; the per-record `-build` variants price via prefix fallback) |
| `ParentSessionID` | when `summary.session_kind == "subagent"`: `parent_session_id` from the sibling `*/subagents/<child-id>/meta.json` (project dir first, sessions root fallback) |
| `Usage` | sum of `turn_completed` deltas in `updates.jsonl`, excluding `subagent-completed-*` aggregates. `CacheRead`/`Cached` = `cachedReadTokens`; `CacheCreation` = `cacheCreationTokens`; `Total` falls back to input+output |
| `RawPath` / `RawHash` / `RawSize` | canonical projection at `$PROSA_HOME/raw/grok-build/<YYYY>/<MM>/<session-id>.jsonl`: compacted `summary.json` line, optional `subagent_meta` line, every `chat_history.jsonl` line verbatim, every `turn_completed` update line verbatim. The pre-write projection hash is the dedup key, the sync hash, and `RawHash` — all three identical |

### `session.Turn`

Chat records carry no timestamps; every turn is stamped with `created_at`
(store ordering `ts ASC, id ASC` preserves insertion order).

| Role | Source |
|---|---|
| `user` | human user lines only (`prompt_index` present, `synthetic_reason` absent); `content` text blocks concatenated, `<user_query>` stripped. Synthetic and injected user lines are skipped |
| `assistant` | assistant lines with non-empty `content` string → `KindMessage`. Tool calls are processed independently of content, so content-empty tool-calling records still count tools without emitting a turn |
| `assistant` (thinking) | `reasoning` lines: `summary[].type=="summary_text"` texts concatenated → `KindThinking`, preview-truncated; empty summaries yield no turn |
| `tool` | `tool_result` lines → `KindToolResult`, preview-truncated, `ToolName` resolved via the `tool_call_id` → call-name map |

### `session.ToolUsage`

| Field | Source |
|---|---|
| `Name` | assistant `tool_calls[].name`; `backend_tool_call` records count under `kind.tool_type` (e.g. `web_search`) |
| `Count` | aggregated per name within the session |

### Excluded

- `system` chat lines, synthetic/injected user lines, unknown chat record
  types (open set — warned and skipped, preserved in raw).
- `events.jsonl`, `signals.json`, `terminal/`, lock files, project-level
  `prompt_history.jsonl`, and the `session_search.sqlite` index.
- `updates.jsonl` lines other than `turn_completed`.
- `subagent-completed-*` usage aggregates (the child session's own ledger
  carries them; the parent's regular turns still fold child model calls
  into their totals — the fleet-level double count is accepted, as with
  Claude Code sidechains).

### Implementation pointer

`internal/importers/grokbuild/` is bespoke (hermes-style) because a session
is a multi-file directory: `walk.go` anchors on `summary.json` at exactly
depth 3 with a uuid-shaped parent dir; `importer.go` builds the raw
projection in memory, hashes it before any write (`importerutil.HashProjectedLines`),
and preserves it via `importerutil.PreserveProjectedJSONL`; `parse.go` owns
the chat/usage decoding, including grok's own content-block shapes.

## OpenCode

Source: `$XDG_DATA_HOME/opencode/opencode.db` (fallback
`~/.local/share/opencode/opencode.db`), plus `opencode-<channel>.db`.
The full reference is `docs/sources/opencode.md`.

### `session.Session`

| Field | Source |
| --- | --- |
| `ID` | `session_v2.id`, or `session.id` for a legacy row whose id is absent from `session_v2` |
| `Agent` | constant `"opencode"` |
| `DeviceID` | `device.IDOnce()` |
| `ProjectPath` | `directory`, then `projectid.Apply` |
| `StartedAt` | `time_created` (epoch milliseconds → UTC). Fallback: earliest message time |
| `LastActivityAt` | `time_updated` when set; otherwise the latest message time |
| `FirstPrompt` | first `user` text, through `sessiontext.BuildFirstPrompt` (200 runes) |
| `Model` | `model.id`. Fallback: first assistant `model.id` or `modelID` |
| `ParentSessionID` | `parent_id` |
| `Usage` | session-row counters when any of them is positive: `InputTokens` = `tokens_input + tokens_cache_read + tokens_cache_write`, `OutputTokens` = `tokens_output + tokens_reasoning`, cache read and cache write map onto the cache fields. `tokens_input` is the cache miss and `tokens_reasoning` is separate from `tokens_output`. With no positive row, the sum of the requests is the aggregate. A row of zeros and no `tokens` object is unknown usage |
| `Requests` | one per `step-finish` that carries `tokens` on an assistant or compaction message. A message with no `step-finish` contributes its own `tokens` object. `PromptTokens` is the cache-inclusive input. Coverage is `complete` when that sum equals the session-row aggregate, `partial` when both exist and differ, `none` when only the row has counters |
| `RawPath` / `RawHash` / `RawSize` | per-session JSONL at `$PROSA_HOME/raw/opencode/<YYYY>/<MM>/<id>.jsonl`. The artifact starts with the session row (`id`, `parent_id`, `directory`, `model`, timestamps), then a `session_usage` line when usage was observed, then each message and its parts. `RawHash` is the hash of that JSONL |

### `session.Turn`

| Role | Source |
| --- | --- |
| `user` | `user` text, from `data.text` or `text` parts |
| `assistant` | assistant `text` items, joined when adjacent |
| `assistant` (thinking) | `reasoning` text, preview-truncated, `KindThinking` |
| `tool` | tool `state.output` or a string `state.error`, and `shell` output, as `KindToolResult` |

### `session.ToolUsage`

| Field | Source |
| --- | --- |
| `Name` | tool `name`, legacy tool `tool`, or `shell` |
| `Count` | aggregated per name within the session |

### Kept in the raw

`synthetic`, `system`, `skill`, `compaction`, `idle`, and `*-switched`
messages are preserved in the JSONL and do not become turns. A
`compaction` is a summarization call, so its `tokens` still yield a
request. The `credential`, `blob`, `permission`, `todo`, and `event`
tables stay in the source database.

### Implementation pointer

`internal/importers/opencode/` follows the Hermes multi-session shape:
`walk.go` yields `opencode.db` and `opencode-<channel>.db`; `parse.go`
reads `session_v2` / `session_message` / `session_part` and legacy
`session` / `message` / `part`, skipping a legacy id that `session_v2`
already holds; `project.go` builds turns, requests, and the JSONL;
`import_db.go` hashes the database for the file-level skip and hashes
each JSONL before `PreserveProjectedJSONL`.
