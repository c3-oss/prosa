# OpenCode source format

OpenCode stores every session in one SQLite database under its XDG data
directory. The desktop app and the TUI share that database.

Imported by `internal/importers/opencode/`.

## Layout

```text
$XDG_DATA_HOME/opencode/          # or ~/.local/share/opencode
  opencode.db
  opencode.db-wal
  opencode.db-shm
  opencode-<channel>.db           # a channel build's own database
  opencode-next.db                # pre-release leftover, already migrated
  snapshot/                       # git checkpoints, not a transcript
  tool-output/
  log/
```

The same path is used on macOS and Linux. `XDG_DATA_HOME` wins when it
is set. A prosa profile for `opencode` points at this data directory.
`RootsUnder` scans that directory itself.

`Walk` yields `opencode.db` and `opencode-<channel>.db`. It leaves
`-wal` and `-shm` sidecars, `opencode-next.db`, and every subdirectory
in place. The reader opens the database `mode=ro&immutable=1`, so bytes
that still sit only in the WAL become visible after OpenCode
checkpoints them.

## Identity

| Field | Source |
| --- | --- |
| Logical session id | `session_v2.id` (`ses_…`). Legacy rows use `session.id` |
| Parent | `parent_id` |
| Project directory | `directory` |
| Model | `model` JSON `{id, providerID, variant?}`. Fallback: the first assistant `model.id` or `modelID` |
| Start | `time_created`, epoch milliseconds |
| Last activity | `time_updated`, else the latest message time |
| Tokens | `tokens_input`, `tokens_output`, `tokens_reasoning`, `tokens_cache_read`, `tokens_cache_write` |
| Cost | `cost` (USD, provenance on the raw line) |

## Two table layouts

The importer picks tables from `sqlite_master`.

**Current.** `session_v2`, `session_message`, `session_part`.

```text
session_v2       id, parent_id, directory, model, cost, tokens_*, time_*
session_message  id, session_id, type, seq, time_created, data
session_part     message_id, session_id, ordinal, type, data
```

`session_message.type` is `user`, `assistant`, `synthetic`, `system`,
`skill`, `shell`, `compaction`, `idle`, `agent-switched`,
`model-switched`, or `location-switched`. `data` is the JSON record
without `id` and `type`. Messages order by `seq`.

A user message carries `text`. An assistant message carries `model`,
`tokens`, `cost`, and either an inline `content` array or an empty
`content` with the body in `session_part` rows ordered by `ordinal`.
Observed part types are `text`, `reasoning`, and `tool`. A tool part's
name is `name`. Its `state` holds `status`, `input`, `output`, and
`error`. A `compaction` record is a summarization call: it carries
`model`, `tokens`, `cost`, and `summary`, and the session-row counters
include its tokens.

`tokens` on an assistant or compaction message:

```json
{"input": 10, "output": 3, "reasoning": 2, "cache": {"read": 4, "write": 1}}
```

`input` is the cache miss. `reasoning` is separate from `output`.

**Legacy.** `session`, `message`, `part`, kept beside the current
tables after an upgrade. `message.data` has `role` (`user` or
`assistant`), `modelID`, `providerID`, and `tokens`. `part.data` has
`type` (`text`, `tool`, `reasoning`, `step-start`, `step-finish`, and
others). A tool part names itself in `tool`. A `step-finish` part
carries the inference `tokens`. The importer reads a legacy row only
when `session_v2` has no row with that id.

## Projection

Each session becomes `$PROSA_HOME/raw/opencode/<YYYY>/<MM>/<id>.jsonl`.
The file hash of that JSONL is the sync hash and `RawHash`. The
database file is hashed once so an unchanged file short-circuits the
whole read. Inside a changed file, a session whose JSONL hash is
already stored is left as it is.

The JSONL is, in order:

1. `{"type":"session","data":{id, parent_id, directory, model, time_created, time_updated}}`.
2. `{"type":"session_usage","data":{tokens_*, cost}}` when the session
   row or its messages carry usage.
3. One line per message: `id`, `type`, `seq`, `time_created`, `data`.
   A malformed `data` value is stored as `null` and its parts still follow.
4. One line per part of that message: `message_id`, `ordinal`, `type`,
   `data`.

`data` is the stored JSON. The `credential`, `blob`, `permission`,
`todo`, and `event` tables stay in the source database.

Turns:

| Source | Turn |
| --- | --- |
| `user` text | `user` / `message`. The first one is `FirstPrompt` |
| assistant `text` | `assistant` / `message`. Adjacent text items in one message join with a newline |
| `reasoning` | `assistant` / `thinking`, preview-truncated |
| `tool` | counted by name. `state.output`, or a string `state.error`, is a `tool` / `tool_result` |
| `shell` | tool name `shell`. A string output, or `stdout` / `text` / `output` on an object, is a `tool_result` |

`synthetic`, `system`, `skill`, `compaction`, `idle`, and the
`*-switched` records stay in the raw and do not become turns. A
compaction's `tokens` still count as a request.

Usage folds the five counters into the canonical aggregate:
`InputTokens` is input + cache read + cache write, `OutputTokens` is
output + reasoning, `CacheReadTokens` and `CachedTokens` are cache
read, `CacheCreationTokens` is cache write. One request is taken from
each `step-finish` that has `tokens`. An assistant or compaction
message with no `step-finish` contributes its own `tokens` object. The request's
`PromptTokens` is the cache-inclusive input.
The session-row counters are the aggregate when they are positive.
Coverage is `complete` when the requests sum to that aggregate,
`partial` when they do not, and `none` when only the row has counters.
A `tokens` object whose fields are all zero, with a zero session row,
is explicit zero usage and is skipped. A session row of zeros with no
`tokens` object is unknown usage and is admitted.

Child sessions are imported with `ParentSessionID` set from
`parent_id`.
