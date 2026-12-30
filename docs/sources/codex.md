# Codex CLI source format

Codex CLI stores session histories as append-only JSONL under
`~/.codex/sessions/`. This is the format `prosa v1 compile codex` reads.

Imported by `packages/prosa-core/src/importers/codex/`.

## Layout

```text
~/.codex/sessions/<YYYY>/<MM>/<DD>/rollout-<local-date>T<local-time>-<session-id>.jsonl
```

- One file per session (or sub-session).
- Codex resolves its home from `$CODEX_HOME` (default `~/.codex`), so multiple
  authenticated accounts can live side by side, each under its own directory.
  prosa imports them all via [profiles](../architecture/importers.md#profiles):
  `prosa profiles add codex work ~/.codex-work` makes sync scan
  `~/.codex-work/sessions/` and tag those sessions with profile `work`. The
  built-in `default` profile keeps scanning `~/.codex/sessions/`.
- The `YYYY/MM/DD` tree uses the machine's **local** date.
- Internal record timestamps are ISO UTC.
- The filename suffix is the `session-id` and matches
  `session_meta.payload.id` in recent files.
- The currently active session keeps appending to its file as the user
  works.

## Identity

| Field | Source | Notes |
|---|---|---|
| Session id | `session_meta.payload.id` (and filename suffix) | Older files may lack `session_meta` — fall back to filename |
| CWD / project | `session_meta.payload.cwd`, `turn_context.payload.cwd` | Per-turn cwd may shift |
| Subagent parent | `session_meta.payload.source.subagent.thread_spawn.parent_thread_id` | Subagents are normal session files; relationship lives in metadata |
| Originator | `session_meta.payload.originator` | `codex_cli_rs`, `codex-tui`, `codex_exec`, … |

## Record format

Each line is one JSON object. Recent files use an envelope:

```json
{
  "type": "session_meta" | "turn_context" | "response_item" | "event_msg" | "compacted",
  "timestamp": "2026-05-03T21:27:41.778Z",
  "payload": { /* type-specific */ }
}
```

Older files may store top-level `message`, `reasoning`, `function_call`,
or `function_call_output` records without an envelope. The importer
handles both shapes.

### `session_meta`
Identity and start-of-session metadata: `id`, `timestamp`, `cwd`,
`cli_version`, `originator`, `model_provider`, optional `git`, optional
`source`. That is a string for normal sessions (`"cli"`, `"vscode"`, `"exec"`)
and an object for subagents: `{"subagent":{"thread_spawn":{…}}}`, or
`{"subagent":"review"}` for one that no thread spawned.

Only the first one of a file describes its session. Codex 0.121 and 0.138 append
it again when metadata of the thread changes, still with the first provider. They
also copy the one of the other session into a fork, right after the fork's own.

### `turn_context`
One per turn. Holds the execution context for that turn:
`model`, `effort`, `approval_policy`, `sandbox_policy`,
`collaboration_mode`, `cwd`, `current_date`, `timezone`,
`user_instructions`, `summary` (when there's a compaction or resume),
`turn_id`.

### `response_item`
Transcript and model calls. `payload.type` discriminates:

| `payload.type` | Meaning | Important fields |
|---|---|---|
| `message` | User/assistant/developer text | `role`, `content[]` (`input_text`, `output_text`, `input_image`) |
| `function_call` | Tool call | `name`, `call_id`, `arguments` |
| `function_call_output` | Tool result | `call_id`, `output` |
| `reasoning` | Model reasoning (often opaque) | `summary`, `encrypted_content` |
| `custom_tool_call` / `custom_tool_call_output` | Provider-extended tools | `name`, `call_id` |
| `web_search_call` | Web search intent | `action` |
| `ghost_snapshot` | Snapshot marker | `ghost_commit` |

### `event_msg`
Operational UI/tool events. `payload.type` discriminates:

```text
token_count, agent_reasoning, exec_command_end, agent_message,
user_message, task_started, task_complete, patch_apply_end,
web_search_end, mcp_tool_call_end, turn_aborted, item_completed,
context_compacted, view_image_tool_call, thread_settings_applied, error
```

`thread_settings_applied` records the settings in effect for the thread
from that point on: `thread_settings.model`, `model_provider_id`,
`service_tier` (`default`, `priority`), `reasoning_effort`, and the approval
and permission profile. Codex writes one whenever settings are applied to
the thread, typically on each turn.

`exec_command_end` is the audit-grade record of a shell command:
`call_id`, `command`, `cwd`, `exit_code`, `stdout`, `stderr`,
`formatted_output`, `aggregated_output`, `duration`, `status`.

### Tool call ↔ result matching

`call_id` ties everything together:

```text
response_item.function_call.call_id
response_item.function_call_output.call_id
event_msg.exec_command_end.call_id
event_msg.patch_apply_end.call_id
event_msg.mcp_tool_call_end.call_id
event_msg.web_search_end.call_id
```

## Reading recipes

Pick a session for the examples:

```bash
f="$HOME/.codex/sessions/2026/05/03/rollout-2026-05-03T18-27-41-<session-id>.jsonl"
```

**Keys at top level of each line:**

```bash
head -5 "$f" | jq -c 'keys'
```

**Session metadata:**

```bash
jq -c 'select(.type=="session_meta") |
  { id: .payload.id, created_utc: .payload.timestamp,
    cli_version: .payload.cli_version, cwd: .payload.cwd,
    originator: .payload.originator }' "$f"
```

**Conversation as TSV (timestamp, role, text), covering both the current
envelope and legacy records:**

```bash
jq -r '
  def t($c):
    if ($c|type)=="array" then [$c[]?.text? // empty] | join("\n")
    elif ($c|type)=="string" then $c else "" end;
  if .type=="response_item" and .payload.type=="message" then
    [.timestamp, .payload.role, t(.payload.content)] | @tsv
  elif .type=="message" then
    [.timestamp, .role, t(.content)] | @tsv
  elif .type=="event_msg" and (.payload.type=="user_message" or .payload.type=="agent_message") then
    [.timestamp, .payload.type, (.payload.message // "")] | @tsv
  else empty end' "$f"
```

**Shell commands run in a session:**

```bash
jq -r 'select(.type=="event_msg" and .payload.type=="exec_command_end") |
  [.timestamp, (.payload.exit_code|tostring), (.payload.cwd // ""),
   ((.payload.command // "") | if type=="string" then . else tojson end)] | @tsv' "$f"
```

**Failed commands across the entire corpus:**

```bash
find ~/.codex/sessions -type f -name '*.jsonl' -print0 |
  xargs -0 jq -r '
    select(.type=="event_msg" and .payload.type=="exec_command_end") |
    select((.payload.exit_code // 0) != 0) |
    [input_filename, .timestamp, (.payload.exit_code|tostring),
     (.payload.cwd // ""),
     ((.payload.command // "") | if type=="string" then . else tojson end)] | @tsv'
```

**Search messages only (skip operational noise):**

```bash
q="search term"
find ~/.codex/sessions -type f -name '*.jsonl' -print0 |
  xargs -0 jq -r --arg q "$q" '
    def t($c): if ($c|type)=="array" then [$c[]?.text? // empty] | join("\n") else ($c // "") end;
    if .type=="response_item" and .payload.type=="message" then
      {file:input_filename, ts:.timestamp, role:.payload.role, text:t(.payload.content)}
    elif .type=="message" then
      {file:input_filename, ts:(.timestamp // ""), role:.role, text:t(.content)}
    elif .type=="event_msg" and (.payload.type=="user_message" or .payload.type=="agent_message") then
      {file:input_filename, ts:.timestamp, role:.payload.type, text:(.payload.message // "")}
    else empty end
    | select(.text | test($q; "i"))
    | [.ts, .role, .file, (.text | gsub("\n"; " ") | .[0:180])] | @tsv'
```

**Filter sessions by cwd:**

```bash
needle="/Users/you/Projects/project-name"
find ~/.codex/sessions -type f -name '*.jsonl' -print0 |
while IFS= read -r -d '' f; do
  jq -s -e --arg needle "$needle" '
    any(.[];
      (.type=="session_meta" and ((.payload.cwd // "") | contains($needle))) or
      (.type=="turn_context" and ((.payload.cwd // "") | contains($needle))))' "$f" >/dev/null 2>&1 \
    && printf '%s\n' "$f"
done
```

**Export one session to Markdown:**

```bash
jq -r '
  def t($c): if ($c|type)=="array" then [$c[]?.text? // empty] | join("\n") else ($c // "") end;
  if .type=="response_item" and .payload.type=="message" then
    {role:.payload.role, text:t(.payload.content)}
  elif .type=="message" then
    {role:.role, text:t(.content)}
  else empty end
  | select(.text != "")
  | "## " + (.role|ascii_upcase) + "\n\n" + .text + "\n"' "$f"
```

`prosa v1 export session <session-id> --format markdown` does this with
metadata and tool-call summaries; the recipe above is for raw inspection.

## Notes for prosa importers

- Codex appends to the rollout file while the session runs, so a torn
  write occasionally leaves a line cut mid-token. Such lines are skipped,
  as are blank lines; the file earns one warning carrying the count, the
  first offending line, and the first parse error.
- Recent files use the envelope; older files may emit top-level
  `message`, `reasoning`, `function_call`, `function_call_output`. Both
  shapes must be projected.
- `FirstPrompt` candidates pass through `internal/sessiontext` so a
  leaked "You are Codex, a coding agent" / "Knowledge cutoff: …"
  user-role message never wins. The next real user prompt does.
  Developer/system roles never enter the turn stream.
- Goal sessions (Codex's [goal mode](https://developers.openai.com/cookbook/examples/codex/using_goals_in_codex))
  inject a `<codex_internal_context source="goal">…</codex_internal_context>`
  block as a user turn on every turn, wrapping the human request in
  `<objective>…</objective>` plus continuation/budget/audit scaffolding.
  Such a session is classified `goal` (see `internal/sessionkind`), and
  `sessiontext.BuildFirstPrompt` unwraps the `<objective>` so the
  timeline shows the real task instead of the scaffold.
- `function_call_output` (envelope) and the legacy top-level
  `function_call_output` records project into the turn stream as
  `Role: "tool"`, `Kind: "tool_result"`, `ToolName` resolved via the
  `call_id → function_call.name` map built earlier in the file. The
  content is truncated to `toolPreviewMaxLines` /
  `toolPreviewMaxBytes` (constants in `internal/importers/codex/parse.go`)
  so the FTS index stays compact — raw JSONL on disk is untouched.
- `response_item.payload.type=="reasoning"` carries either a
  plain-string `summary` or a `[{type:"summary_text", text:"…"}, …]`
  block list, plus an opaque `encrypted_content`. The importer
  projects the textual summary as `Turn{Role:"assistant",
  Kind:KindThinking, Content:<truncated>}` (v7+) and ignores
  `encrypted_content`.
- `event_msg.exec_command_end.stdout/stderr/formatted_output/aggregated_output`
  can be very large. The importer routes them to the CAS via
  `stageText` and references the resulting `object_id` in
  `tool_results.stdout_object_id` / `stderr_object_id` / `output_object_id`
  rather than inlining.
- Subagents are stored as ordinary session files; their parent is in
  `session_meta.payload.source.subagent.thread_spawn.parent_thread_id`.
  v8+: the importer captures the parent into
  `Session.ParentSessionID`. The panel's Subagents disclosure on the
  parent's sidepanel lists every child by clicking-through.
- There is no `sessions-index.json` analog under `~/.codex/sessions/`.
  Discovery is direct filesystem walk.
- Some legacy records appear as `{"record_type":"state"}` without a
  `type` key — these are markers, not chat content. Skip from messages
  but still preserve as `raw_records`.

## Transcript fidelity

What `loadTranscript` / `prosa v1 session show` surface for Codex sessions:

- **Preserved verbatim**: user `input_text`, assistant `output_text`, and
  tool-call `arguments` (raw JSON). Tool results from
  `function_call_output` keep their `output` payload, and
  `event_msg.exec_command_end` keeps `exit_code` and `duration`.
- **CAS (`text_object_id` / `*_object_id`)**: the importer routes
  `event_msg.exec_command_end.stdout`, `stderr`, `formatted_output`, and
  `aggregated_output` through `stageText` and references them from
  `tool_results.stdout_object_id` / `stderr_object_id` /
  `output_object_id`. `tool_calls.args_object_id` carries the original
  argument JSON when it exceeds the inline budget.
- **Thinking projected (v7+)**: `response_item.payload.type=="reasoning"`
  with a textual `.summary` becomes a `Turn{Kind:KindThinking}`
  truncated to ~4 KB; the opaque `encrypted_content` is dropped.
  The panel renders these as collapsed "Processed" cards; FTS
  excludes `kind='thinking'` (local triggers gate on the kind,
  server `content_tsv` evaluates to an empty tsvector) so reasoning
  text never reaches search results.
- **Summarized vs verbatim**: `tool_results.preview` is a truncated copy
  of the full output (capped by the importer's `PREVIEW_MAX`); the
  matching `*_object_id` returns the verbatim payload.
- **Gaps**: subagent → parent linkage relies on
  `session_meta.payload.source.subagent.thread_spawn.parent_thread_id`
  and is `null` for older session files.

## Request usage

A `token_count` event supplies a measured request when `last_token_usage`
exactly matches the component-wise increase in `total_token_usage`. Repeated
cumulative counters contribute no additional request, and a `token_count`
event with `info: null` is a rate-limit refresh that carries no usage.
Missing calls, counter resets and malformed or truncated lines make request
coverage `partial`; transcripts carrying only aggregate usage have coverage
`none`.

Each request retains the active turn model, provider and available billing
parameters, plus the event timestamp. The provider is the `model_provider` of
the first `session_meta` until a `thread_settings_applied` event names another.
A session that Codex 0.121 or 0.138 resumed with another provider does not say
so, and keeps the first one. The service tier is the thread default
from the latest `thread_settings_applied` event, taken when a turn starts and
held across turns until the next settings event. Settings applied after a
turn's first measured request take effect on the following turn. A
`turn_context` that carries `service_tier`, `speed` or `inference_geo` sets
them for that turn only. Requests before the first settings event, and
turns under a settings event without `service_tier`, have an unknown tier.
Cache writes are preserved from
`cache_write_input_tokens`. The prompt size is `last_token_usage.input_tokens`,
including cached input. `model_context_window` describes model capacity.
The session usage retains the largest observed aggregate for fallback pricing.
