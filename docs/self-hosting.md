# Self-hosting

This is the guide for the owner who runs their own `prosa-server` and
`prosa-panel`. If you only use the local CLI, you can skip this file.

prosa is designed for a **single owner**: one identity per server, an
owner-email whitelist, no tenancy. The server and the panel are one small
binary each, with a Docker image of its own. Beside them there is a Postgres,
and a place for the raw files of the sessions. A folder is enough.

## Start here: five minutes

You need Docker with Compose. The result is a server, a panel, a Postgres and
a folder, reachable from this machine only.

1. In a new folder, get the Compose file:

   ```sh
   mkdir my-prosa && cd my-prosa
   curl -fsSLO https://raw.githubusercontent.com/c3-oss/prosa/master/docker-compose.yml
   ```

2. Write `.env` with a name for this installation, two random keys and your
   email. Only you can read the file. One that is already there stays as it is:

   ```sh
   test -e .env || (umask 077 && cat > .env) <<END
   COMPOSE_PROJECT_NAME=prosa-$(openssl rand -hex 3)
   PROSA_ADMIN_TOKEN=$(openssl rand -hex 32)
   PROSA_PANEL_COOKIE_KEY=$(openssl rand -hex 32)
   PROSA_OWNER_EMAILS=you@example.com
   PROSA_PANEL_DEV_LOGIN=you@example.com
   END
   ```

3. Start it, and open `http://localhost:8080`:

   ```sh
   docker compose up -d
   ```

4. [Install the CLI](install.md), connect it, and send your sessions:

   ```sh
   prosa login --server http://localhost:7070
   prosa sync
   ```

`PROSA_PANEL_DEV_LOGIN` signs you in without a password. That is fine while
only this machine can reach the panel. When a port is taken, set
`PROSA_PANEL_PORT` or `PROSA_SERVER_PORT` in `.env`; another panel port also
needs `PROSA_PANEL_PUBLIC_URL=http://localhost:<port>`.

### The name of the installation

`COMPOSE_PROJECT_NAME` in `.env` is how Docker tells this installation from others
on the machine: its containers and volumes begin with that name. Keep it. With
another name, Compose starts a new and empty installation, and the data of this one
stays in the volumes of the old name.

A Compose installation whose `.env` has no name yet uses the name of its folder.
`docker compose ls -a` shows it beside the path of the Compose file. Write that same
name to `.env`, not a new one:

```sh
echo "COMPOSE_PROJECT_NAME=the-name-it-shows" >> .env
chmod 600 .env
```

This file has no MinIO. When your raw files are in the MinIO of an earlier Compose
file, keep running that MinIO and [move the files](#move-to-another-place) before you
let it go.

### Open it to your other machines

- Put HTTPS in front of both ports, on this machine (Caddy, nginx, Traefik, a tunnel).
- Create a [GitHub OAuth app](#oauth-setup), and put its ID and secret in `.env`
  as `PROSA_PANEL_OAUTH_GH_CLIENT_ID` and `PROSA_PANEL_OAUTH_GH_SECRET`.
- Take `PROSA_PANEL_DEV_LOGIN` out, and set
  `PROSA_PANEL_PUBLIC_URL=https://panel.example.com`. With an `https://` address, browsers
  send the session cookie over HTTPS only.

What goes from the proxy to the two ports is plain HTTP, with the session cookie and the
tokens of the devices in it. When the proxy is on another machine, keep that way private:

- With a private network such as WireGuard or Tailscale, set `PROSA_BIND` to the address of
  this machine in it. Only that network reaches the ports then. `0.0.0.0` would open them
  to every network.
- With an SSH tunnel, leave `PROSA_BIND` out.

## Where the raw files go

The server keeps the raw file of every session as the agent wrote it. One
variable says where:

| Place | `PROSA_STORAGE` | Secrets |
| --- | --- | --- |
| Folder, also on a mounted disk or share | `file:///var/lib/prosa/raw` | |
| S3 and what speaks it: AWS, R2, B2, MinIO | `s3://my-bucket?endpoint=https://s3.example.com` | `_KEY`, `_SECRET` |
| Google Cloud Storage | `gs://my-bucket` | `_SECRET_FILE` with the key file of a service account |
| Azure Blob Storage | `azblob://my-account/my-container` | `_SECRET`: an access key or a SAS token |
| The database itself | `postgres:` | |

- Secrets are variables of their own, never part of the address:
  `PROSA_STORAGE_KEY`, `PROSA_STORAGE_SECRET`, or `PROSA_STORAGE_SECRET_FILE`
  with the path of a file. The panel and the logs show addresses, not secrets.
- Without them, S3 uses the AWS credentials of the machine and Google Cloud its
  default ones.
- Options go after a question mark: `endpoint`, `region`, `project` (Google, to
  create a bucket) and `compress`.
- Files are compressed where they are kept, usually to about a quarter, and
  come back byte for byte. `compress=off` turns that off.
- `PROSA_S3_ENDPOINT`, `PROSA_S3_BUCKET`, `PROSA_S3_ACCESS_KEY`,
  `PROSA_S3_SECRET_KEY`, `PROSA_S3_REGION` and `PROSA_S3_USE_SSL` describe a
  place too, called `s3`, without compression. They are enough on their own.
  With `PROSA_STORAGE` set as well, new files go to that one until you choose
  another on the Storage page.

A server whose main place has never worked does not start, and says what to fix.
prosa leaves a file called `prosa-place.json` in each place and knows the place by it,
so leave it there. When it is missing, or an upgrade finds none of the files that
sessions have there, the server starts and writes nothing to that place until you say
on the Storage page that it is the right one. A place with the file of another prosa
is not used at all. Some S3 services, such as B2, cannot keep two installations from
starting in one bucket at once. There a place without that file waits until you say so,
also after an upgrade, and its sessions can be read meanwhile. An S3 key needs the right
to list the bucket (`s3:ListBucket`), and to read, write and delete in it.

### Move to another place

Open **Settings > Storage** in the panel and choose **Change storage**.

1. **Choose** where the files should go. For a storage that the server does not know yet, the
   panel shows the lines to add to its settings, with what to change marked, and goes on by
   itself once the server is back. With the Compose file they go under `environment`:

   ```yaml
   PROSA_STORAGE_CLOUD: s3://my-bucket?endpoint=https://s3.example.com
   PROSA_STORAGE_CLOUD_KEY: my-access-key-id
   PROSA_STORAGE_CLOUD_SECRET: my-secret-access-key
   ```

   The name after `PROSA_STORAGE_` is yours to choose. A folder also needs a line under
   `volumes`, such as `/mnt/disk/prosa:/mnt/disk/prosa`. `docker compose up -d` restarts the
   server.
2. **Review**: prosa tests the new storage with a small file, and says how many files move and
   about how long it takes. Nothing has changed until you press **Move**.
3. **Move**: you can keep working, close the page, pause it, or restart the server.

Each file is copied, read back and compared with its hash before the new copy
counts. The old copies stay until you press **Delete old copies**. With several servers, update
all of them before that: one of an earlier version may still write to such a file. When
everything has moved, the new place can become `PROSA_STORAGE`
and the old line can go. New files keep going where you last sent them, in the
panel or with `prosa-server storage use`, whichever place is `PROSA_STORAGE`.

The same from the command line, where the variables of the server are set:

```sh
prosa-server storage                      # places, sizes, and what runs
prosa-server storage test cloud
prosa-server storage move cloud --dry-run
prosa-server storage move cloud
prosa-server storage check                # read every file and compare its hash
prosa-server storage --help
```

With Compose, put `docker compose exec server /usr/local/bin/` in front.

### Checks

The server checks the files every month by itself. It reads those in a folder or in Postgres and
compares them with what the agents wrote. For those in a cloud it asks for the list and looks that
each is there with its size, because reading them all is a download that some clouds charge for.
**Settings > Storage > See checks** changes how often that happens and whether files in a cloud are
read too, and **Check now** reads every file at once.

When a folder has room for less than 30 days at the pace of the last 90 days, or less than 256 MB
is free, Storage and Home say that it is almost full.

### When something goes wrong

- **The place is away, full, or refuses the credentials.** The server goes on
  without it, and the panel, the log and `prosa sync` say what is wrong.
  Sessions stay on their machine, and the next `prosa sync` after the place is
  back sends them.
- **A file is missing, damaged or cannot be read.** A check finds it and repairs it from an old
  copy when there is one. Otherwise the next `prosa sync` of the device that has
  the session sends it again, and `prosa prune` keeps that device's copy until
  then. When two syncs did not bring it, or the device was revoked or has been silent for a month,
  you can accept the loss on the Storage page. The session stays readable and the warning goes.
  Nothing is deleted, and a file that turns up later still heals it.
- **A place has lost its `prosa-place.json`**, such as when a disk is not mounted.
  prosa only reads from it. If it is the right place all the same, say so on the
  Storage page or with `prosa-server storage accept <name>`. prosa then reads every
  file that sessions have there, and devices send again what is missing.
- **Several servers on one database** need the same `PROSA_STORAGE*` lines.

## Production: server (`prosa-server`)

The server is one binary with no external dependencies beyond Postgres and the
place for the raw files. It serves Connect-Go RPC over HTTP/1.1 + h2c. Put TLS in front of it (Caddy,
nginx, Traefik, a CDN — whatever you trust).

### Required env vars

| Variable | Required | Notes |
| --- | --- | --- |
| `PROSA_DB_URL` | yes | `postgres://user:pass@host:port/db?sslmode=…` |
| `PROSA_STORAGE` | yes, unless the `PROSA_S3_*` variables are set | Where the raw files go. See [above](#where-the-raw-files-go). |
| `PROSA_ADMIN_TOKEN` | yes | Used by the panel (`Authorization: Admin`). Treat as a secret. |
| `PROSA_PANEL_BASE_URL` | yes | Public panel URL; server builds CLI authorize links as `<base>/cli/authorize?request_id=...`. |
| `PROSA_OWNER_EMAILS` | optional | The same list as the panel's. With it, the server refuses the devices of [people who are not on it](#take-access-away). |
| `PROSA_LISTEN_ADDR` | optional (default `:7070`) | Bind address. |

The server applies its Postgres migrations on startup. Migration files live
in `migrations/server/`.

### Postgres schema

The server schema is roughly: `devices`, `sessions`, `session_tools`,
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
| `PROSA_ADMIN_TOKEN` | yes | Same secret the server uses. The panel sends it as `Authorization: Admin <token>`. |
| `PROSA_PANEL_LISTEN_ADDR` | optional (default `:8080`) | Bind address. |
| `PROSA_PANEL_PUBLIC_URL` | yes for production | Used as the OAuth callback base. An `https://` address makes the session cookie `Secure`. |
| `PROSA_PANEL_OAUTH_GH_CLIENT_ID` | yes (unless dev-login) | GitHub OAuth app client ID. |
| `PROSA_PANEL_OAUTH_GH_SECRET` | yes (unless dev-login) | GitHub OAuth app secret. |
| `PROSA_PANEL_COOKIE_KEY` | yes | 32+ bytes of hex. Used to HMAC-sign the session cookie. |
| `PROSA_PANEL_COOKIE_SECURE` | optional | `true` makes the cookie `Secure` with any `PROSA_PANEL_PUBLIC_URL`. |
| `PROSA_OWNER_EMAILS` | yes | Who may sign in: one or more email addresses, separated by commas. Any other verified GitHub email gets a 403. The panel does not start without it. |
| `PROSA_PANEL_DEV_LOGIN` | optional (dev only) | If set to an email, exposes a passwordless `/dev-login` route. **Never enable in production** — the panel refuses to start if this is set together with an `https://` address in `PROSA_PANEL_PUBLIC_URL` or `PROSA_PANEL_COOKIE_SECURE=true`. |

### OAuth setup

Create a GitHub OAuth app with:

- Homepage URL: `https://your-panel.example.com`
- Authorization callback URL: `https://your-panel.example.com/oauth/github/callback`

Put the client ID and secret in the env vars above. Put your own email (or
emails — comma-separated) in `PROSA_OWNER_EMAILS`. Anyone else who logs in
gets a 403 page.

The panel session cookie is HMAC-signed with `PROSA_PANEL_COOKIE_KEY`,
marked `HttpOnly`, `Secure` (when `PROSA_PANEL_PUBLIC_URL` begins with
`https://`), `SameSite=Lax`, with a 30-day TTL.

### Take access away

Take the address out of `PROSA_OWNER_EMAILS`, for the server and for the panel, and
restart both. `docker-compose.yml` gives the line in `.env` to both, so
`docker compose up -d` is enough. In an earlier copy of that file, add
`PROSA_OWNER_EMAILS: ${PROSA_OWNER_EMAILS:?}` to the `environment` of `server` first.

- The panel signs that person out.
- The server refuses the devices whose login they approved. When the address is back on
  the list, those devices work again.
- A device that signed in with a version before 1.0 has no address on the server and keeps
  working. Revoke it by hand on the **Devices** page.
- App tokens belong to the installation and not to a person. Revoke the ones that they
  know under **Settings**.

### Dev-login bypass

For local development, beside the other required variables:

```sh
PROSA_OWNER_EMAILS=you@example.com PROSA_PANEL_DEV_LOGIN=you@example.com ./bin/prosa-panel
```

A `/dev-login` POST endpoint appears that issues a session cookie for the
given email, with no OAuth roundtrip. The server logs a loud warning at
boot.

Do not enable this in production. The route prints a warning, but the
route is the wrong shape for a public deployment.

## Docker

The Dockerfile is multi-stage, multi-arch, and produces **three**
distroless images — one per binary, so the image name conveys what runs:

- `ghcr.io/c3-oss/prosa` (the CLI)
- `ghcr.io/c3-oss/prosa-server`
- `ghcr.io/c3-oss/prosa-panel`

The server and the panel run on one Docker network, where the panel finds the server by
its name. Fill in your database, email, OAuth app and address:

```sh
docker network create prosa

# Keep both secrets: a new container needs the same ones.
admin_token=$(openssl rand -hex 32)
cookie_key=$(openssl rand -hex 32)

docker run -d --name prosa-server --network prosa --restart unless-stopped \
  -e PROSA_DB_URL='postgres://user:password@db.example.com:5432/prosa' \
  -e PROSA_STORAGE=file:///var/lib/prosa/raw \
  -v prosa-raw:/var/lib/prosa/raw \
  -e PROSA_ADMIN_TOKEN="$admin_token" \
  -e PROSA_OWNER_EMAILS=you@example.com \
  -e PROSA_PANEL_BASE_URL=https://panel.example.com \
  -p 127.0.0.1:7070:7070 \
  ghcr.io/c3-oss/prosa-server:latest

docker run -d --name prosa-panel --network prosa --restart unless-stopped \
  -e PROSA_PANEL_SERVER_URL=http://prosa-server:7070 \
  -e PROSA_PANEL_PUBLIC_URL=https://panel.example.com \
  -e PROSA_ADMIN_TOKEN="$admin_token" \
  -e PROSA_PANEL_COOKIE_KEY="$cookie_key" \
  -e PROSA_OWNER_EMAILS=you@example.com \
  -e PROSA_PANEL_OAUTH_GH_CLIENT_ID=your-client-id \
  -e PROSA_PANEL_OAUTH_GH_SECRET=your-client-secret \
  -p 127.0.0.1:8080:8080 \
  ghcr.io/c3-oss/prosa-panel:latest
```

Both ports are open to this machine only, for the
[proxy with HTTPS](#open-it-to-your-other-machines) in front of them.

The CLI has an image too, for scripts and CI:

```sh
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
- Raw files: copy the folder or the bucket, with the names as they are and
  `prosa-place.json` with them. Files that end in `.zst` open with `zstd -d`.
  Files kept in Postgres are in its dump.

With the Compose file:

```sh
umask 077                          # only you can read the copies
to=$(mktemp -d "backup-$(date +%F)-XXXXXX") &&
  docker compose stop panel server &&
  docker compose exec -T postgres pg_dump -U prosa prosa > "$to/prosa.sql" &&
  docker compose cp server:/var/lib/prosa/raw "$to/raw" &&
  cp .env "$to/env" &&
  echo "The database and the folder are in $to"
docker compose start server panel
```

This is the backup of an installation that keeps its files in the folder. When the
Storage page shows files in another place too, copy that place as well: the dump
names those files and does not hold them.

Without the line at the end the backup failed, and the message above it says why. The
server and the panel start again either way.

`.env` has the name of the installation and its keys. Each backup gets a new folder
that others on the machine cannot open.

Take both while no device pushes, as here with the server stopped. The dump
names the files of its moment, and a push replaces the one of its session.

### Restore

These steps fill an empty installation, such as one on a new machine. They need a folder
with `docker-compose.yml` and the folder of the backup in it:

```sh
from=backup-2026-12-26-Ab3dEf      # the folder of your backup
cp "$from/env" .env &&
  docker compose up -d --wait postgres &&
  docker compose exec -T postgres psql -q -1 -v ON_ERROR_STOP=1 -U prosa prosa < "$from/prosa.sql" &&
  docker compose create server &&
  docker compose cp "$from/raw/." server:/var/lib/prosa/raw &&
  docker compose up -d
```

When the database is not empty, the third step stops and changes nothing. The devices keep
their logins. A check on the Storage page tells whether every file is there.

Each device has a local store of its own. If you lose it, the next `prosa sync`
builds a new one from the session files that the agents still have on that
device. Older sessions are not copied back: they stay on the server, where the
panel and `--remote` find them. To keep them on the device too, back up
`PROSA_HOME`.

## Machines that run agents

The server and the panel need no setting for this. A machine that is logged in
turns it on for itself with `prosa runner on <folder>`. See
[running agents](running-agents.md).

From then on, whoever gets into your panel can start agents on that machine,
inside what it allows. Read the
[threat model](architecture/runner.md#threat-model), put TLS in front of the
server and the panel, and never set `PROSA_PANEL_DEV_LOGIN` where others can
reach it.

A proxy in front of the server must let a request wait for 60 seconds, because
machines wait for work that way.

## Observability

- The server logs to stderr in `log/slog` text format.
- `/healthz` on both server and panel returns 200 when ready.
- There is no built-in metrics endpoint in this MVP cut. Front it with a
  proxy that exposes its own metrics if you need Prometheus.

## What's not here yet

- TLS termination inside the server. Use a reverse proxy.
- Built-in backup / restore CLI.
- Multi-tenant data partitioning. The schema has no `user_id`.
- Pre-MVP redaction at upload time. TLS in transit; trust at rest.

These are documented as out-of-scope in
[`../INTENT.md`](../INTENT.md#out-of-scope-intentionally).
