# Architecture: server

`prosa-server` is the cross-device backend. Clients push sessions to it,
read them back via `--remote`, and authenticate via PKCE + localhost callback.
Postgres stores metadata and the FTS over turns; an S3-compatible object
store keeps raw transcript bodies.

For the user-facing deployment guide see [`../self-hosting.md`](../self-hosting.md).
For the CLI auth flow as a concept see
[`../concepts.md#auth`](../concepts.md#auth).

The local CLI works fully offline — `prosa-server` is only needed for
cross-device sync or the panel.

## Shape

```
cmd/prosa-server/main.go                 thin entrypoint
└─ internal/server/
   ├─ server.go                          mux + Connect handler registration
   ├─ config.go                          env-driven configuration
   ├─ <service>.go                       per-service Connect handlers
   ├─ auth/                              PKCE login + bearer internals
   ├─ storage/                           S3 client wrapper
   └─ db/                                pgx pool, query helpers
```

Stdlib `net/http` + `http.ServeMux` for the listener. Connect-Go for RPC
(accepts both JSON and binary; the panel uses JSON, the CLI uses binary).
HTTP/2 over cleartext (h2c) in dev; put TLS in front of it in production.

## Configuration

All env-driven; no CLI flags. Full list in
[`../self-hosting.md`](../self-hosting.md#required-env-vars). Required:

- `PROSA_DB_URL`
- `PROSA_S3_ENDPOINT`, `PROSA_S3_BUCKET`, `PROSA_S3_ACCESS_KEY`, `PROSA_S3_SECRET_KEY`
- `PROSA_ADMIN_TOKEN`
- `PROSA_PANEL_BASE_URL`

Defaults: `PROSA_LISTEN_ADDR=:7070`, `PROSA_S3_BUCKET=prosa-raw`,
`PROSA_S3_REGION=us-east-1`, `PROSA_S3_USE_SSL=false`.

## Services

| Service | Methods | Purpose |
| --- | --- | --- |
| `AuthService` | `BeginLogin`, `ExchangeCode`, `GetLoginRequest`, `ApproveLogin`, `Whoami` | PKCE CLI login |
| `AppTokensService` | `Create`, `List`, `Revoke` | Read-only automation tokens of a person |
| `SessionsService` | `Push`, `PushChunk`, `List`, `Get`, `Search`, `Manifest`, `GetRaw`, `ListChildren`, `SetPrivate` | Sessions, and which only their person sees |
| `OrganizationsService` | `SignIn`, `Me`, `Get`, `Invite`, `SaveTeam`, `SetAccess` and more | People, teams, rules and activity |
| `DevicesService` | `List`, `Rename`, `Revoke` | Device registry |
| `AnalyticsService` | `GetReport` | Fixed timeline, usage, issue, and activity reports |
| `HealthService` | standard gRPC health | Liveness probe |

Proto in `proto/prosa/v1/`. Generated Go in `gen/go/prosa/v1/`, committed.

### Analytics reports

`GetReport` dispatches on a report-name string, so adding a report is a
server-side change only (no proto schema change). The CLI-facing
reports (`sessions`, `tools`, `models`, `projects`, `profiles`,
`errors`, `heatmap`, `usage`, `hours`, `usage_by_model`,
`errors_by_model`, `subagents`) mirror `internal/store/analytics.go`
against SQLite. Reports match any value in each of `agents`,
`project_matches`, `device_names` and `profiles`. Each nonempty list takes
precedence over its single-value field. Project substrings match the
path, remote or marker. `projects` matches exactly: the remote of a session,
its marker without a remote, or its path without either. A device filter takes
IDs and names. A value that is the ID of a device means that device only, also
when another one is named so. Lists and searches read it the same way. Reports
combine the active filters with AND. With `compare_since` a report also has
`previous_rows`, about the time from there to `since`. Both come from one
transaction, so a session that moves between the windows counts in one of them.
The heatmap and the reports that price usage (`usage`, `usage_by_model`,
`usage_by_day`, `subagent_usage_by_day` and `profile_usage`) refuse it. The
reports below have **no SQLite/CLI mirror**. The panel reads `error_rates`, and
app tokens open all of them:

| Report | Shape | Good for |
| --- | --- | --- |
| `usage_by_day` | per (UTC day, model) session counts, token splits and calculated cost | spend & tokens trend, model share |
| `usage_by_hour` | per (UTC hour, model) session counts + token splits | across-the-day card (rotated to local panel-side) |
| `error_rates` | per model: flagged, checked, checked in all, and its ten latest flagged sessions as JSON | error rate, flagged sessions by model, the latest ones |
| `punchcard` | per (UTC weekday, UTC hour) session counts | punch card + schedule-profile KPIs (rotated to local panel-side) |
| `durations` | fixed buckets of `last_activity_at − started_at` | session-duration histogram |
| `duration_stats` | one row: median/p90/avg/max seconds | duration card subtitle |
| `subagent_usage_by_day` | per (UTC day, direct\|subagent, model) session counts + token splits | delegated token share + spend KPIs, delegation trend |
| `subagent_parents` | one row per spawning session: started, agent, project, id, child count | delegation KPIs, fan-out histogram, top delegators |
| `profile_usage` | per (UTC day, device, agent, profile, model) session counts + token splits + last activity | profiles dashboard KPIs, charts, table |
| `profiles_by_day` | per (UTC day, agent, profile) session counts | profiles dashboard trend |

`subagents` (per parent-agent: parents, children, max fan-out) backs the CLI
report. Like the other subagent reports, its filters apply to the children (the
spawned sessions in the window). The figures of Delegation in the panel, by
parent agent too, come from its session index.

`usage`, `usage_by_model`, `usage_by_day`, `subagent_usage_by_day`, and
`profile_usage` price measured inferences before grouping. Their existing
columns are followed by cost status and priced/unpriced token coverage;
daily and profile rows also include the calculated USD subtotal. Session
counts are distinct within each group. Filters and day buckets follow the
session start, while tariff selection follows each inference's timestamp.

### Push

`SessionsService.Push` accepts a session, turns, tool aggregates, request
usage and raw bytes. `PushChunk` receives request usage on the final chunk.
It is idempotent by `raw_hash` and the uploaded projection version:

1. If the hash matches and the stored projection version is at least the
   uploaded version → no-op.
2. Otherwise: upload raw to S3, upsert into Postgres (replacing turns
   atomically), return the S3 URI.

Every push stores its transcript as an object of its own. The transaction that
writes the metadata makes the row name it, and the object that the row named
before goes after the commit. So the row, its hash and its transcript always
belong together, also when a push fails, its client hangs up or two servers take
pushes of one session. The new object is on the list of files to remove before its
upload begins, due in a day, and the transaction that saves the session takes it off.
A push that fails after the upload makes it due at once. When the upload itself fails,
the entry stays as it is, because the storage may still be saving the object. When the
answer to the commit is lost, the push asks Postgres which object the row names. So an
object is never in the storage without a row or an entry on the list, wherever a server
stops.

The handler enforces a max raw size (configured in code) and a max content
length per turn (Postgres tsvector has a 1 MiB ceiling — see
[`../../TECH_DEBT.md`](../../TECH_DEBT.md)).

Migration `0015_request_usage` adds `session_requests` and session coverage
and projection-version fields. Request facts are stored as JSONB and replaced
transactionally. The server validates complete collections against aggregate
usage and serializes concurrent metadata commits for each session. The kind
`orchestrator` depends on whether a session has subagents, so a push also locks
the session, its parent and the parent it leaves, in one order. The transaction
runs at `READ COMMITTED` whatever the database defaults to, so that it sees what
was committed while it waited. A payload without `projection_version` carries
legacy version 13.

### List / Get / Search

Read paths. Each takes a structured filter (since/until/agent/device/
project), and either:

- queries Postgres directly for metadata + tools, or
- queries Postgres FTS (`tsvector` + GIN) for `Search`, joining back to
  session metadata for the response.

Project identity filters are split deliberately: `project_path`,
`project_remote`, and `project_marker` are exact and indexable, while
`project_match` / `project_matches` are convenience substring filters that
may scan the project columns. CLI cwd auto-scoping and sync identity use the
exact fields when they can.

With `top_level_only`, List returns `child_count` for each parent on the
page. A single grouped query counts direct children across all windows.
The detail panel loads their full sessions through ListChildren.
For grouped cost sorting, `include_child_costs` also loads the children's
usage and request facts in batches and returns `grouped_cost` alongside
each parent's own `cost`. A failed child usage lookup logs a warning and
leaves the parent costs available.

With `synced_since`, List returns the sessions pushed at or after that time and
their parents, whose child counts and kinds may have changed. A session that
moves to another parent brings the one it left too. `as_of` in the response is
what to pass in the next request. It lies a minute before the read, because a
push is dated shortly before it commits, so a session pushed in that minute
comes back once more.

A list, its `total_count` and all that comes with its sessions are read in one
`REPEATABLE READ` transaction, so they describe one moment, and so are a session,
its turns and their count in Get. A client that reads a long list page after page
passes the start and the ID of the last session it got as `until` and `after_id`.
Each page begins there, so every session that stays as it is while the client
reads is on one of the pages, however many others move.

List, Get, Search and ListChildren attach a derived `CostSummary`, loading
request facts in batches of 500. Responses carry the summary and actual
projection version. The panel consumes this summary for display and cost
sorting; uploads supply the measured facts that determine it.

There's no Redis, no in-memory cache. Postgres is fast enough.

### Manifest

`Manifest` returns a paginated catalog of `(session_id, raw_hash,
last_synced_at)` for a device. The CLI uses it during `prosa sync` to
detect what's missing or stale on the server. A session of the same person and
computer that is in another organization comes with `elsewhere` and without a
hash: sync does not send it again, and `prosa prune` keeps its file. With
`ask_ids` the device names sessions that no page had, and those that are there
from any other login come back the same way.

### GetRaw

Streams raw `.jsonl` bytes from S3 with byte-range support. The panel uses
it for paginated viewing of long transcripts (64 KB chunks).

## Auth

### PKCE + localhost callback

`prosa login` calls `BeginLogin` with a PKCE `code_challenge`, a loopback
`redirect_uri` (`http://127.0.0.1:<port>/callback`), and `client_state`.
The server inserts an `auth_codes` row (`PENDING`, 15-minute expiry) and
returns `authorize_url` (panel `/cli/authorize?request_id=...`).

The CLI opens that URL (auto-open with print fallback) and listens on
127.0.0.1 for the redirect. After you sign into the panel (if needed) and
click **Authorize this device**, the panel calls `ApproveLogin` (admin
token) and redirects the browser to the CLI with `?code=...&state=...`.

The CLI calls `ExchangeCode` with the code, verifier, and redirect URI.
The server verifies PKCE, upserts `devices`, inserts `device_tokens`
(sha256 only), marks the auth code `USED`, and returns the plaintext bearer
once. The CLI writes `~/.config/prosa/auth.json`.

Tokens are revocable: `DevicesService.Revoke` sets
`device_tokens.revoked_at`. The Connect interceptor rejects revoked
tokens on every request.

### Interceptor

A Connect interceptor runs on every request:

- Extracts the `Authorization` header.
- Looks up the rule of the procedure in `auth.Rules`. One without a rule is
  refused.
- If it starts with `Admin `, verifies against `PROSA_ADMIN_TOKEN`, and reads the
  person in `Prosa-Email` and the organization in `Prosa-Organization`. The token
  alone reads no session.
- If it starts with `App `, looks up `sha256(token)` in `app_tokens`,
  verifies the token is live, and permits analytics reports only.
- If it starts with `Bearer `, looks up `sha256(token)` in
  `device_tokens`, verifies not revoked, attaches a `(device_id, ...)`
  context.
- Otherwise rejects with `Unauthenticated`.

Handlers take the caller from the context, and their **scope** from the snapshot
they read in: whose sessions they read, and of whom they see only the usage. Every
query over sessions runs through `Scope.Reader`, so a filter or a count cannot tell anything about the rest.
[access.md](access.md) has the rules and how they are applied.

A device and an app token read what their own person has in their own
organization, on every device of theirs, and nothing of others.

## Schema

Migrations in `migrations/server/`, applied at startup via `embed.FS`.

| Migration | What it adds |
| --- | --- |
| `0001_init` | `devices`, `sessions`, `session_tools`, `turns` (with `content_tsv` GENERATED column + GIN index), `sync_state`, `device_codes`, `device_tokens` |
| `0009_auth_codes` | replaces `device_codes` with `auth_codes` for PKCE login |
| `0014_app_tokens` | `app_tokens` for read-only analytics automation |
| `0002_manifest_index` | composite `(device_id, started_at DESC)` index on `sessions` |
| `0003_turns_tsvector_cap` | guards against the 1 MiB tsvector ceiling |
| `0004_session_notify` | `pg_notify` trigger feeding the SSE stream |
| `0030_organizations` | `people`, `person_emails`, `organizations`, `organization_people`, `teams`, `team_people`, `team_access`, `invitations`, `organization_activity`, `deleted_sessions`, `raw_removals`; the person and organization of `sessions`, `devices` and `app_tokens` |

The shape mirrors the local SQLite schema where it matters; the
differences are:

- `started_at` / `last_activity_at` are `TIMESTAMPTZ` (not text).
- `turns.id` is `BIGSERIAL`.
- `turns.content_tsv` is a `tsvector GENERATED ALWAYS AS … STORED`, indexed
  with GIN. **Tokenizer is `simple`** (no stemming) — different from the
  local `porter+unicode61`.
- `auth_codes` and `device_tokens` exist server-side only.

For the session-level field mapping (importer → canonical), see
[canonical-session.md](canonical-session.md).

## S3 layout

Objects are written as
`<device-id>/<agent>/<YYYY>/<MM>/<session-id>/<random>.<ext>`, with `.json` for
Gemini, `.db` for Cursor and Antigravity and `.jsonl` for the others. The random
part is new for each push. `sessions.raw_uri` says which object a session has, so one
under any other key is found too. One bucket for all organizations: only the
server reads it, and it looks up the row of a session within the scope first.

A raw file that no session has any more is removed at once. What the storage does
not do stays in `raw_removals`:

- Whatever takes the name of a file away puts it on this list in the same transaction:
  a push that replaces the file of a session, and deleting sessions. The request then
  removes files for two seconds, and the server goes on with the rest.
- A new file is on the list before its upload, for a day ahead.
- The server counts a try before it removes a file, and a push takes only a file without
  a try off the list. So one row decides between the two: the session has its file, or
  the push is refused and the device sends it again.
- Every file is tried on its own. One that fails waits a minute, then two, then
  four, up to six hours, and is in the way of no other.
- A file leaves the list only when the storage says that it is gone. One in a bucket
  that the server does not have now stays, and the log says how many there are. It
  goes once `PROSA_S3_BUCKET` names that bucket again.

The server returns the S3 URI in `PushResponse.raw_uri` for audit, but
that URI is only meaningful inside the deployment — the panel always
fetches raw bytes through `GetRaw`, not through S3 directly. `GetRaw` looks the
object up again when a push has just replaced it.

## SSE

`/sse/events` is a server-sent events stream. Listeners (the panel
proxies the stream to browsers) receive a `session.changed` event with the ID of
each session they read whose row in `sync_state` a push has written: the session itself,
new or updated, and the parent that a subagent has left. An update counts even
when the transcript is the same and only what was read from it changed.

The `NOTIFY` trigger from migration `0004` only wakes the streams. All streams
of a server process share one `LISTEN` connection, held by
`handlers/session_feed.go` outside the pool. It opens with the first stream,
within five seconds, and closes after the last. The next one opens only when
it is gone, and a shutdown waits for it. When it is lost, the stream ends and the
browser connects again. A stream also ends when a write to it takes more than ten
seconds.

A stream that wakes reads from the pool what was pushed since its last read, in
batches of 500, and then waits a second, so a long sync reaches it in a few
reads. Where a read ends is a **moment**: a Postgres snapshot
(`pg_current_snapshot()`), which names the transactions that were still running.
The next read takes the rows of `sync_state` that later or then running
transactions wrote (`xmin`). So a push falls on one side of each moment, however
long it takes and whatever the clocks say. All batches of a read end at the
moment of the first one, and what is pushed in between comes with the next read.
A moment is the `id` of the events before it. A browser that connects again
sends its last one as `Last-Event-ID` and is served by the same read, so it gets
what it would have got live. A new page starts at the present moment. The stream
also names each moment in a `moment` event, for a page that the browser keeps
while someone is elsewhere.

## Concurrency

`pgx` pool sized via `PROSA_DB_URL` query params (`pool_max_conns`,
etc.). Default sizing comes from the driver. No long transactions; the
server uses short upsert / read transactions.

## What's not here yet

- Built-in TLS termination. Put a reverse proxy in front.
- Built-in metrics. Front it with a proxy that handles Prometheus.
- Backup / restore CLI.
- A schema or a bucket per organization. Rows carry the organization.
- Server-side redaction (intentional; see INTENT).

## When changing the server

- **New env var** → document in [`../self-hosting.md`](../self-hosting.md)
  and `internal/server/config.go`.
- **New proto method** → edit `proto/prosa/v1/<service>.proto`, run
  `just gen`, implement the handler in `internal/server/<service>.go`.
- **New schema column** → migration in `migrations/server/`, struct in
  `internal/server/db/`, handler updates.
- **New endpoint outside Connect** (e.g. another SSE stream) → register on
  the mux in `internal/server/server.go`, document the route here.

Default validation lane:

```sh
just test ./internal/server/... -race
just gen-check
just ci
```

For a release-grade check, add `just snapshot` and `docker build -t
prosa:local .` — they're cheap locally and catch most cross-arch
regressions.
