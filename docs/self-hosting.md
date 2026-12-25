# Self-hosting

This is the guide for the owner who runs their own `prosa-server` and
`prosa-panel`. If you only use the local CLI, you can skip this file.

One server serves one person or several organizations. It starts with one: the
**owner**, whose addresses are in `PROSA_OWNER_EMAILS`. They can
[invite others](#other-people). The server is small (a thin Postgres + S3
facade); the panel is small (server-rendered HTML + HTMX). Both ship inside
the same Docker image; the entrypoint defaults to `prosa-server`.

## What you need

- **Postgres 15+** with a database for prosa.
- **S3-compatible object storage** (AWS S3, R2, B2, MinIO — anything with the
  v2 API). One bucket; prosa shards inside it.
- **A public-facing HTTPS endpoint** for the panel (if you want the OAuth
  flow to work). The CLI can talk to plain HTTP for dev.
- **A GitHub OAuth app** (GitHub is the supported OAuth provider).
- **30 minutes** for first-time setup.

## Dev stack (single command)

For local dev with Postgres + MinIO + the server:

```sh
docker compose up -d                    # brings up Postgres + MinIO
PROSA_DB_URL=postgres://prosa:prosa@localhost:5432/prosa \
PROSA_S3_ENDPOINT=http://localhost:9000 \
PROSA_S3_BUCKET=prosa-raw \
PROSA_S3_ACCESS_KEY=prosa \
PROSA_S3_SECRET_KEY=prosaprosa \
PROSA_ADMIN_TOKEN=dev-admin-token \
PROSA_PANEL_BASE_URL=http://localhost:8080 \
./bin/prosa-server
```

The `docker compose` config in the repo provisions both services with
matching credentials. With those env vars exported, the server listens on
`:7070` by default.

## Production: server (`prosa-server`)

The server is one binary with no external dependencies beyond its config. It
serves Connect-Go RPC over HTTP/1.1 + h2c. Put TLS in front of it (Caddy,
nginx, Traefik, a CDN — whatever you trust).

### Required env vars

| Variable | Required | Notes |
| --- | --- | --- |
| `PROSA_DB_URL` | yes | `postgres://user:pass@host:port/db?sslmode=…` |
| `PROSA_S3_ENDPOINT` | yes | e.g. `https://s3.amazonaws.com`, `http://minio:9000` |
| `PROSA_S3_BUCKET` | yes (default `prosa-raw`) | One bucket holds everything. |
| `PROSA_S3_ACCESS_KEY` | yes | |
| `PROSA_S3_SECRET_KEY` | yes | |
| `PROSA_S3_REGION` | optional (default `us-east-1`) | Many S3-compatible services accept any value. |
| `PROSA_S3_USE_SSL` | optional (default `false`) | Set to `true` for HTTPS endpoints. |
| `PROSA_ADMIN_TOKEN` | yes | Used by the panel (`Authorization: Admin`). Treat as a secret. |
| `PROSA_PANEL_BASE_URL` | yes | Public panel URL; server builds CLI authorize links as `<base>/cli/authorize?request_id=...`. |
| `PROSA_LISTEN_ADDR` | optional (default `:7070`) | Bind address. |

The server applies its Postgres migrations on startup. Migration files live
in `migrations/server/`.

### S3 layout

Raw transcript files are written as objects under one bucket, keyed by
`<device-id>/<agent>/<YYYY>/<MM>/<session-id>/<random>.<ext>`. Each push of a
session writes a new object, and the server deletes the one before once Postgres
has the new URI. [`architecture/server.md`](architecture/server.md) says which
objects can stay behind and when to remove them. The server returns the S3 URI in `PushResponse.raw_uri` for
audit.

There is no S3 lifecycle policy by default. Set retention rules at the
bucket level if you want them; prosa won't manage them.

### Postgres schema

The server schema is roughly: `people`, `organizations`, `teams` and the rules
between them, `devices`, `sessions`, `session_tools`,
`turns` (with a generated `content_tsv` column for FTS), `sync_state`,
`auth_codes`, `device_tokens`. The `turns` table uses Postgres's native
FTS (simple tokenizer; no stemming) — different from the local store, which
uses SQLite FTS5 with the porter tokenizer.

Indexes are tuned for the queries that drive the panel and the
`--remote` CLI: composite indexes on `(device_id, started_at DESC)` and
GIN on `content_tsv`.

See [architecture/server.md](architecture/server.md) for the full schema
walk and migration history.

## Production: panel (`prosa-panel`)

The panel is also one binary. It speaks to `prosa-server` via Connect-Go and
serves HTML with HTMX swaps. There is no build step, no npm install — all
assets are embedded.

### Required env vars

| Variable | Required | Notes |
| --- | --- | --- |
| `PROSA_PANEL_SERVER_URL` | optional (default `http://localhost:7070`) | URL of `prosa-server`. |
| `PROSA_PANEL_SYNC_URL` | optional | The address of `prosa-server` for the computers that sync. The panel shows it to people who connect one. When the panel and the server are both on `localhost` it is the one above. |
| `PROSA_ADMIN_TOKEN` | yes | Same secret the server uses. The panel sends it as `Authorization: Admin <token>`. |
| `PROSA_PANEL_LISTEN_ADDR` | optional (default `:8080`) | Bind address. |
| `PROSA_PANEL_PUBLIC_URL` | yes for production | Used as the OAuth callback base. |
| `PROSA_PANEL_OAUTH_GH_CLIENT_ID` | yes (unless dev-login) | GitHub OAuth app client ID. |
| `PROSA_PANEL_OAUTH_GH_SECRET` | yes (unless dev-login) | GitHub OAuth app secret. |
| `PROSA_PANEL_COOKIE_KEY` | yes | 32+ bytes of hex. Used to HMAC-sign the session cookie. |
| `PROSA_PANEL_COOKIE_SECURE` | optional (default `false`) | Set to `true` behind HTTPS. |
| `PROSA_OWNER_EMAILS` | yes | The addresses of the owner of the server, separated by commas. All of them are one person. Others get in as [`PROSA_SIGN_UP`](#who-can-sign-up) says. |
| `PROSA_SIGN_UP` | optional (default `invited`) | Who can make an account: `invited`, only those whom someone here invited, or `open`, anybody with a GitHub account. |
| `PROSA_PANEL_DEV_LOGIN` | optional (dev only) | If set to an email, exposes a passwordless `/dev-login` route. **Never enable in production** — the panel refuses to start if this is set together with `PROSA_PANEL_COOKIE_SECURE=true` or an `https` address in `PROSA_PANEL_PUBLIC_URL`. |

### OAuth setup

Create a GitHub OAuth app with:

- Homepage URL: `https://your-panel.example.com`
- Authorization callback URL: `https://your-panel.example.com/oauth/github/callback`

Put the client ID and secret in the env vars above. Put your own email (or
emails — comma-separated) in `PROSA_OWNER_EMAILS`. Anyone else needs an
invitation, and gets a 403 page without one, unless you
[open the server](#who-can-sign-up).

The panel session cookie is HMAC-signed with `PROSA_PANEL_COOKIE_KEY`,
marked `HttpOnly`, `Secure` (when `PROSA_PANEL_COOKIE_SECURE=true`),
`SameSite=Lax`, with a 30-day TTL.

### Other people

Open **Settings › Members** and choose **Invite people**. Type the email addresses of
their GitHub accounts. prosa sends no email: it gives you a link for each, and you send
it. The person continues with a GitHub account that has that address verified, sees who
would see their sessions, and joins.

Under the name of the organization, **Settings** then also has the teams, the access
between them, and every change. What the owner has stays theirs alone until somebody
opens it there. [`architecture/access.md`](architecture/access.md) says who sees what.

The person then runs `prosa login --server <url>` on their computer. Someone in
several organizations chooses there where the sessions of that device go.

### Who can sign up

A server is closed until you open it, and an update does not change that:

- `PROSA_SIGN_UP=invited`, or nothing: a new person needs an invitation from someone
  in an organization. Whoever is in one can start others.
- `PROSA_SIGN_UP=open`: anybody who reaches the panel and has a GitHub account can make
  an account and organizations. They see nothing of the organizations that are there.

Open it only where you would let strangers store data. Two limits hold in both cases:
one person can have started 20 organizations, and one organization can have 100
invitations waiting. There is no limit of storage for a person or an organization, so on
an open server anybody can fill your database and bucket. Watch their size, or put the
panel behind something that lets in only those you know.

To close it again, set `invited` and restart the panel. Whoever is in an organization
stays.

Two things stay with whoever runs the server. Whoever can read the database or
the bucket reads every session, whatever the rules say. And whoever has
`PROSA_ADMIN_TOKEN` can speak for anyone, so it belongs in the server and the
panel only.

### Dev-login bypass

For local development:

```sh
PROSA_PANEL_DEV_LOGIN=hi@caian.org ./bin/prosa-panel
```

A `/dev-login` POST endpoint appears that issues a session cookie for the
given email, with no OAuth roundtrip. **Continue with GitHub** then leads to a page
that lists everybody on the server, to become any in one click, and makes someone new
from a name and an address. `PROSA_SIGN_UP` counts for them as for anyone. The server
logs a loud warning at boot.

Do not enable this in production. The route prints a warning, but the
route is the wrong shape for a public deployment.

## Docker

The Dockerfile is multi-stage, multi-arch, and produces **three**
distroless images — one per binary, so the image name conveys what runs:

- `ghcr.io/c3-oss/prosa` (the CLI)
- `ghcr.io/c3-oss/prosa-server`
- `ghcr.io/c3-oss/prosa-panel`

```sh
# pull
docker pull ghcr.io/c3-oss/prosa-server:latest
docker pull ghcr.io/c3-oss/prosa-panel:latest
docker pull ghcr.io/c3-oss/prosa:latest   # CLI; optional for self-hosting

# server
docker run --rm \
  -e PROSA_DB_URL=... \
  -e PROSA_S3_ENDPOINT=... \
  -e PROSA_ADMIN_TOKEN=... \
  -e PROSA_PANEL_BASE_URL=... \
  -p 7070:7070 \
  ghcr.io/c3-oss/prosa-server:latest

# panel
docker run --rm \
  -e PROSA_PANEL_SERVER_URL=http://server:7070 \
  -e PROSA_ADMIN_TOKEN=... \
  -e PROSA_PANEL_OAUTH_GH_CLIENT_ID=... \
  -e PROSA_PANEL_OAUTH_GH_SECRET=... \
  -e PROSA_PANEL_COOKIE_KEY=... \
  -e PROSA_OWNER_EMAILS=you@example.com \
  -e PROSA_PANEL_PUBLIC_URL=https://panel.example.com \
  -p 8080:8080 \
  ghcr.io/c3-oss/prosa-panel:latest

# CLI — useful for scripted/CI contexts
docker run --rm ghcr.io/c3-oss/prosa:latest --help
```

Each image carries exactly one binary with that binary set as its
`ENTRYPOINT`. Multi-arch tags built on every release: `linux/amd64`,
`linux/arm64`.

The image build itself is documented in
[distribution/docker.md](distribution/docker.md).

## Backup

prosa's "two layers" are easy to back up:

- Postgres: ordinary `pg_dump` works. The `turns.content_tsv` column is
  generated, so a dump-and-restore reproduces it.
- S3: ordinary bucket copy / replication, with the keys as they are.

Take both while no device pushes, for example with the server stopped. The dump
names the objects of its moment, and a push replaces the one of its session.

The local store is per-device (no central source of truth for it). If you
lose the SQLite store on a device, the next `prosa sync` rebuilds it from
the server's manifest.

## Coming from a version without organizations

Update the server and the panel together. A panel from before does not say whom
it speaks for, so this server answers it with 401 and it shows nothing. The CLI on
each computer goes on as it is and can be updated later. The older server must stop
before the new one starts, because it knows nothing about who may see what.

Migration `0030` runs when the server starts. It needs `PROSA_OWNER_EMAILS` on the
panel, as before.

## Going back to a version without organizations

Migration `0030` gives everything there is to the owner and changes nothing else.
With one person on the server, its down file takes the tables away again and
keeps every session:

```sh
psql "$PROSA_DB_URL" -1 -f migrations/server/0030_organizations.down.sql \
  -c "DELETE FROM schema_migrations WHERE version = 30"
```

With other people, or private sessions, the older version would show all
of them to the owner. It would also forget which sessions were deleted, so that a
computer that sends them again shares them. The file stops and says so. To go on anyway, put
`-c "SET prosa.show_everything = 'yes'"` before `-f`. The tokens of the others stop
working. Take a backup first: who had what is not kept.

The file also stops while raw files of deleted or replaced sessions wait to be
removed, since only the table `raw_removals` knows of them. Let the server run until
the table is empty. If the storage never lets go of a file, remove it there yourself
and delete its row.

A push that was cut off leaves an entry for a day. To have it removed sooner, stop the
server, run `UPDATE raw_removals SET next_at = NOW()`, and start it where no device
reaches it, for example with its address closed in your proxy. Devices must stay out,
because the command takes the files of healthy uploads too, and those pushes fail.

## Files that wait to be removed

`SELECT * FROM raw_removals` lists raw files that no session has any more and that
the storage has not removed: since when, after how many tries, and when the next one
is. A file that is being uploaded is there too, until its session is saved. Before you
change `PROSA_S3_BUCKET` or `PROSA_S3_ENDPOINT`, wait until it is empty. The list has
the name of the bucket and not its address, so on another service with a bucket of the
same name the server would take the files for gone.

## Observability

- The server logs to stderr in `log/slog` text format.
- `/healthz` on both server and panel returns 200 when ready.
- There is no built-in metrics endpoint in this MVP cut. Front it with a
  proxy that exposes its own metrics if you need Prometheus.

## What's not here yet

- TLS termination inside the server. Use a reverse proxy.
- Built-in backup / restore CLI.
- Single sign-on and invitations by email.
- Pre-MVP redaction at upload time. TLS in transit; trust at rest.

These are documented as out-of-scope in
[`../INTENT.md`](../INTENT.md#out-of-scope-intentionally).
