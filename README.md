[![CI][ci-shield]][ci-url]
[![Release][rel-shield]][rel-url]
[![GitHub tag][tag-shield]][tag-url]

# `prosa`

> a work log for AI-agent sessions

> **prosa** /ˈpɾɔ.zɐ/ &nbsp;*noun*
> A conversation, a chat, an informal exchange of ideas.
> Prosa lets you have a conversation with your own work history.

[![Home in the web panel: each day's work beside a map of the year](docs/panel/screenshots/home-overview.png)](docs/panel/screenshots/home-overview.png)

<p align="center"><a href="#screenshots">More screenshots</a></p>

`prosa` turns scattered Claude Code, Codex, Cursor, Gemini, Antigravity,
Hermes, Grok Build, and OpenCode session histories into one local, searchable
timeline. It is built around a single load-bearing question:

> **What did I work on in the last N days?**

— and the natural follow-ups around it: where, on which projects, with which
agents and models, using which tools, taking how long, costing roughly what.

It also starts agents. Write what you want in the panel or in a terminal, watch
the conversation while it happens, answer from your phone, and decide what
becomes of the changes. See [Running agents](docs/running-agents.md).

[ci-shield]: https://img.shields.io/github/actions/workflow/status/c3-oss/prosa/ci.yml?label=ci&logo=github&style=flat-square
[ci-url]: https://github.com/c3-oss/prosa/actions/workflows/ci.yml
[rel-shield]: https://img.shields.io/github/actions/workflow/status/c3-oss/prosa/release.yml?label=release&logo=github&style=flat-square
[rel-url]: https://github.com/c3-oss/prosa/actions/workflows/release.yml
[tag-shield]: https://img.shields.io/github/tag/c3-oss/prosa.svg?logo=git&logoColor=FFF&style=flat-square
[tag-url]: https://github.com/c3-oss/prosa/releases


## Screenshots

The web panel, with made-up data. Select an image to open it at full size.

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="docs/panel/screenshots/calendar-week.png"><img src="docs/panel/screenshots/calendar-week.png" alt="Home as a calendar: a week of work"></a><br>
      <b>Calendar.</b> Home by day, week, month or year.
    </td>
    <td width="50%" valign="top">
      <a href="docs/panel/screenshots/sessions-detail.png"><img src="docs/panel/screenshots/sessions-detail.png" alt="An open session: transcript, tool calls and subagents"></a><br>
      <b>A session.</b> Its transcript, tool calls and subagents.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="docs/panel/screenshots/projects-map.png"><img src="docs/panel/screenshots/projects-map.png" alt="Projects as a map by region"></a><br>
      <b>Projects.</b> A map where size is the work you put in.
    </td>
    <td width="50%" valign="top">
      <a href="docs/panel/screenshots/sessions-search.png"><img src="docs/panel/screenshots/sessions-search.png" alt="Search results with filters and columns that sort them"></a><br>
      <b>Search.</b> Every prompt and answer, with filters.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="docs/panel/screenshots/insights-summary.png"><img src="docs/panel/screenshots/insights-summary.png" alt="Insights: one finding per topic"></a><br>
      <b>Insights.</b> When you work, on which models, at what cost.
    </td>
    <td width="50%" valign="top">
      <a href="docs/panel/screenshots/profiles.png"><img src="docs/panel/screenshots/profiles.png" alt="Profiles: every account of an agent side by side"></a><br>
      <b>Profiles.</b> Every account of an agent, side by side.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="docs/panel/screenshots/insights-round.png"><img src="docs/panel/screenshots/insights-round.png" alt="Insights in the Night map theme with round shapes"></a><br>
      <b>Night map, Round.</b> The same page in another look.
    </td>
    <td width="50%" valign="top">
      <a href="docs/panel/screenshots/settings.png"><img src="docs/panel/screenshots/settings.png" alt="Settings: two shapes and twelve themes"></a><br>
      <b>Settings.</b> Two shapes, and every theme works with both.
    </td>
  </tr>
</table>

[`docs/panel/screens.md`](docs/panel/screens.md) goes through every screen, and
[Self-hosting](#self-hosting-server--panel) says how to run the panel.


## What prosa is — and isn't

prosa is a local-first, offline-friendly work log. Three small Go binaries
share one module and one typed contract:

- **`prosa`** — the CLI you actually use. Reads the local store by default.
- **`prosa-server`** — a thin personal API server (Postgres, and a folder or
  bucket for the raw files) for the cross-device view.
- **`prosa-panel`** — a server-rendered web panel that talks to the server.

It is **not** a chat manager, a residential TUI, an analytics warehouse, or a
multi-user SaaS. The shape and the boundaries live in [`INTENT.md`](INTENT.md);
read that file before proposing anything substantial.


## Install

```sh
# macOS — Homebrew tap (auto-published on every stable release)
brew install c3-oss/prosa/prosa
prosa setup

# Linux + macOS — POSIX install.sh with sha256 verification
curl -fsSL https://raw.githubusercontent.com/c3-oss/prosa/master/install.sh | sh
prosa setup

# Anywhere with Node.js 22+ — npm picks the right platform binary
npm install -g @c3-oss/prosa
prosa setup
```

`prosa setup` finds your agents, installs the scheduled sync (LaunchAgent on
macOS, systemd user timer on Linux) and imports your sessions. They stay on
this computer. To see several computers together, connect a server that you run:
`prosa login --server <URL>`. See [`docs/install.md`][docs-install]
for the full matrix (including `PROSA_VERSION`, `INSTALL_DIR`, and
`INSTALL_BINS` for `install.sh`).


## First timeline

```text
Today
  11:24  laptop   claude-code   prosa       "refactor sync logic"
         -> 32min

  09:02* laptop   codex         mz-iac      "setup terraform module"
         -> 18min

Yesterday
  23:55  laptop   claude-code   prosa       "intent doc"
         -> 1h12
```

By default `prosa` reads the local store, scopes to the current project when
it can detect one, and shows the last 7 days. `--all` lifts the scope.


## Commands

| Command                              | What it does                                       |
| ------------------------------------ | -------------------------------------------------- |
| `prosa`                              | Timeline (auto-scoped when inside a known project) |
| `prosa --all`                        | Timeline across every project                      |
| `prosa sync`                         | Import local agent sessions, push to the server    |
| `prosa search <query>`               | Full-text search across turns (FTS5 local)         |
| `prosa show <session-id>`            | Print the preserved raw JSONL                      |
| `prosa analytics <report>`           | Fixed reports: `sessions`/`tools`/`errors`/`models`/`projects` |
| `prosa run <what to do>`             | Start an agent and watch it                        |
| `prosa runs`                         | Runs, what needs you, answers and changes          |
| `prosa runner on <folder>`           | Let this machine start agents in a folder          |
| `prosa devices list \| rename \| revoke` | Manage known machines (cross-device)             |
| `prosa schedule install \| status \| uninstall` | Manage the background sync job              |
| `prosa prune`                        | Delete local raws of old sessions already on the server |
| `prosa setup`                        | First run: find agents, schedule sync, import      |
| `prosa login --server <URL>`         | Connect this computer to a server                  |

Useful flags everywhere:

- `--last 12h|7d|30d` — rolling window (default `7d`).
- `--since 2026-01-01` — anchored lower bound, UTC.
- `--between 2026-01-01..2026-03-15` — closed UTC range.
- `--project <name>` — project filter.
- `--agent claude-code|codex|cursor|gemini|antigravity|hermes|grok-build|opencode` — agent filter.
- `--device <name-or-id>` — device filter; matches a device id or friendly name.
- `--remote` — query the server instead of the local store.
- `--json` — machine-readable NDJSON output.

The three time flags (`--last`, `--since`, `--between`) are mutually
exclusive — pick one at a time.

By default data lives under `~/.local/share/prosa` (XDG). Override with
`PROSA_HOME`. Full reference: [`docs/usage.md`][docs-usage].


## Self-hosting (server + panel)

If you only use `prosa` locally, skip this. The smallest installation is the
server, the panel, a Postgres and a folder:

```sh
mkdir my-prosa && cd my-prosa
curl -fsSLO https://raw.githubusercontent.com/c3-oss/prosa/master/docker-compose.yml
test -e .env || (umask 077 && cat > .env) <<END
COMPOSE_PROJECT_NAME=prosa-$(openssl rand -hex 3)
PROSA_ADMIN_TOKEN=$(openssl rand -hex 32)
PROSA_PANEL_COOKIE_KEY=$(openssl rand -hex 32)
PROSA_OWNER_EMAILS=you@example.com
PROSA_PANEL_DEV_LOGIN=you@example.com
END
docker compose up -d                              # panel on http://localhost:8080
prosa login --server http://localhost:7070 && prosa sync
```

The raw files can also go to S3, Google Cloud, Azure or Postgres, and you can move
them later from the panel.

Login for your other machines, places for the raw files, backup:
[`docs/self-hosting.md`][docs-self-hosting].


## Build from source

The repo uses [`devbox`][devbox] + [`just`][just]. Inside `devbox shell`:

```sh
just build               # builds ./bin/{prosa,prosa-server,prosa-panel}
just test                # go test ./...
just quality             # docs, links, agents, and secret scanning
just ci                  # full local pipeline (tidy/gen/vet/lint/test-race/build)
just snapshot            # local GoReleaser dry-run into dist/
```

The Devbox shell also installs the repo's Husky hooks for commit messages,
staged Markdown, agent config, and staged secret scanning.

The deeper guide — conventions, how to add a new importer, commit style —
lives in [`docs/contributing.md`][docs-contributing].


## Documentation map

```
INTENT.md                            philosophy, scope, trade-offs (read first)
README.md                            you are here
ROADMAP.md                           what is being worked on next
TECH_DEBT.md                         known trade-offs we've accepted
AGENTS.md                            operational guide for repo contributors
CLAUDE.md                            pointer for Claude Code agents

docs/
├── README.md                        documentation index
├── install.md                       end-user install across channels
├── usage.md                         CLI tutorial + command reference
├── running-agents.md                start agents, answer them, keep their work
├── self-hosting.md                  server + panel deployment
├── upgrading.md                     from 0.35 to 1.0, and what stays the same in 1.x
├── concepts.md                      session lifecycle, identity, MVP scope
├── contributing.md                  code conventions + adding an importer
├── agents.md                        AI agent orientation (full)
│
├── architecture/                    how the code is really structured
├── cli/                             CLI surface design (motion, rendering, screens)
├── panel/                           web panel design (screens, components, mocks)
├── sources/                         per-agent JSONL formats
└── distribution/                    homebrew, npm, install.sh, docker, release flow
```

[docs-install]: docs/install.md
[docs-usage]: docs/usage.md
[docs-self-hosting]: docs/self-hosting.md
[docs-contributing]: docs/contributing.md
[devbox]: https://www.jetify.com/devbox
[just]: https://github.com/casey/just


## For AI agents

If you are an AI agent working on this repo, orient yourself in this order:

1. [`INTENT.md`](INTENT.md) — read it end-to-end before proposing anything.
2. [`AGENTS.md`](AGENTS.md) — operational guide (paths, commands, conventions).
3. [`docs/agents.md`](docs/agents.md) — deeper orientation, decision
   checklist, where each specialist agent lives.

Specialist agents and skills are in `.agents/`, with adapters in
`.codex/` and `.claude/`. They all point
back to `INTENT.md` and `docs/`; if you find a path reference that doesn't
exist, that is a bug — report it.


## Releases

Releases are tag-driven. Pushing a `v*` tag runs GoReleaser and publishes:

- macOS/Linux archives for `amd64` and `arm64`;
- `checksums.txt` (sha256);
- the Homebrew cask in [`c3-oss/homebrew-prosa`][brew-tap];
- the npm metapackage and four platform sub-packages;
- three multi-arch Docker images at `ghcr.io/c3-oss/{prosa,prosa-server,prosa-panel}:<tag>` and `:latest`.

A pre-release tag, such as `v1.0.0-rc.1`, goes to the GitHub Release, npm under
`next`, and Docker under its own tag.

Maintainer runbook: [`docs/distribution/release.md`][docs-release].

[brew-tap]: https://github.com/c3-oss/homebrew-prosa
[docs-release]: docs/distribution/release.md


## License

To the extent possible under law, [Caian Ertl][me] has waived __all copyright
and related or neighboring rights to this work__. In the spirit of _freedom of
information_, I encourage you to fork, modify, change, share, or do whatever
you like with this project! [`^C ^V`][kopimi]

[![License][cc-shield]][cc-url]

[me]: https://github.com/upsetbit
[cc-shield]: .github/assets/cc-0.svg
[cc-url]: https://creativecommons.org/publicdomain/zero/1.0/
[kopimi]: https://kopimi.com
