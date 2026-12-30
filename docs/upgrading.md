# Upgrade from 0.35 to 1.0

Your sessions, logins and settings stay. This page has the order of the steps, the settings
that need a look, and what scripts see differently. At the end is
[what stays the same in 1.x](#what-stays-the-same-in-1x).

Without a server, `brew upgrade prosa`, or the way in [install.md](install.md) that you
used, is the whole upgrade. Read [Scripts](#scripts) if you have some that call prosa.

## With a server

1. **Make a backup** of Postgres and of the raw files
   ([how](self-hosting.md#backup)), and write down the version that runs now.
2. **Look at the settings** in the next section.
3. **Start the server and the panel of 1.0 together**, and keep both at the same version.
   The server brings the database up to date when it starts.
4. **Upgrade the CLI on your computers** when it suits you. The CLI of 0.35 works with a
   server of 1.0, and the CLI of 1.0 with a server of 0.35.

Open **Settings > Storage** in the panel afterwards. It says whether every raw file is
where it should be.

### Settings

| Setting | What to do |
| --- | --- |
| `PROSA_OWNER_EMAILS` | The panel does not start without it. Give the server the same line, and it refuses the devices of people who are [no longer on the list](self-hosting.md#take-access-away). |
| `PROSA_PANEL_PUBLIC_URL` | With an `https://` address, browsers send the session cookie over HTTPS only. Open the panel at this address. Over plain HTTP it keeps no login. |
| `PROSA_PANEL_DEV_LOGIN` | The panel does not start when it is set together with an `https://` address. |
| `PROSA_PANEL_COOKIE_KEY` | From 1.2 on, the panel does not start with fewer than 32 bytes of hex. `openssl rand -hex 32` makes a key, and with a new one you sign in again. |
| `PROSA_S3_*` | They keep working, and the files stay where and as they are. `PROSA_STORAGE` offers [more places](self-hosting.md#where-the-raw-files-go) and compression. |

`docker-compose.yml` is a whole installation: server, panel, Postgres and a folder for the
raw files. The one of 0.35 has Postgres and MinIO only. When your data is in those, keep
that file under another name and leave it running, with `PROSA_DB_URL` and `PROSA_S3_*` as they are.

### Go back

While the raw files are in the bucket of `PROSA_S3_*`, stop 1.0 and start 0.35.1 with the same
database. It ignores the tables that it does not know. The CLI of 0.35.1 opens the store
of 1.0 too.

Once files are somewhere else or compressed, 0.35.1 cannot read them. Move them to that
bucket on the Storage page first, or restore the backup.

## Scripts

**`prosa sync`** ends with exit code 1 when it left something out that it could have saved or
sent. A server that is away is no error: the import is saved, and the next sync sends it. It
always takes all sessions, and refuses flags that choose some, such as `--agent`.

**`prosa setup`** connects the server of `--server <URL>`, of `PROSA_SERVER_URL`, or of the
login that the computer has, in this order. Without any, sessions stay on the computer.

**`--json`** has [one shape](usage.md#json-output) in all commands. The timeline, `devices`,
`sync` and `schedule` keep theirs. The others have these names now:

| Command | 0.35 | 1.0 |
| --- | --- | --- |
| `search` | `Session`, `TurnID`, `TurnTS`, `MatchField` | `session`, `turn_id`, `timestamp`, `match_field` |
| `search`, `show` | fields of the session such as `ID`, `StartedAt`, `RawPath` | those of the timeline: `id`, `started_at`, `raw_path` |
| `show` | `tools[].Name`, `tools[].Count` | `tools[].tool_name`, `tools[].uses` |
| `show` | `turns[].Role`, `turns[].Content` and so on | `turns[].role`, `turns[].content` |
| `analytics` | `total`, `input`, `output`, `cached` | `total_tokens`, `input_tokens`, `output_tokens`, `cached_tokens` |
| `analytics` | `tool`, `session`, `started` | `tool_name`, `session_id`, `started_at` |
| `analytics` | numbers as text: `"44"` | numbers: `44`, and `null` for a cost that is not known |
| `profiles list` | `base` | `path` |

`show` has no `Requests` with the usage of each model request.

**Programs that call `SessionsService.List`** get at most 1,000 sessions at a time.
`offset` reads on, and `ListRequest` in `proto/prosa/v1/sessions.proto` describes the
other way, with `until` and `after_id`.

## What stays the same in 1.x

Each version 1.x keeps these working:

- **Commands, flags and environment variables**, with their meaning.
- **`--json`**: fields may be added, and those that are there keep their names and types.
- **The protocol** in `proto/`: a CLI, a panel and a server of different 1.x versions
  understand each other. When you upgrade, start with the server.
- **What you have**: a newer version opens the store and the database of an older one, and
  raw files come back byte for byte as the agent wrote them.

The text and colors for people, the pages of the panel and the Go packages can change in any
version.
