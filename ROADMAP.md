# Roadmap

The high-level direction lives in [`INTENT.md`](INTENT.md). This file is the
short-horizon list — what is actively being worked on or queued next.

prosa follows [semantic versioning](https://semver.org). What a version 1.x keeps is in
[`docs/upgrading.md`](docs/upgrading.md#what-stays-the-same-in-1x).

## Next

Drafts that wait for a decision, each with a pull request:

- **Running agents** ([#390](https://github.com/c3-oss/prosa/pull/390),
  [guide](docs/running-agents.md), [design and threat model](docs/architecture/runner.md)):
  `prosa runner` makes a machine available, and the Agents page and `prosa run`
  start Claude Code, Codex and Grok Build there. Open:
  - [ ] Grok Build proven with a real login.
  - [ ] Questions from Codex, through its app server and not `codex exec`.
  - [ ] A message on the phone when a run needs you.
  - [ ] A pull request as one more way to settle a run.
- Organizations and teams, and who sees whose sessions
  ([#392](https://github.com/c3-oss/prosa/pull/392)).
- Boards, and agents of your own that work on them
  ([#394](https://github.com/c3-oss/prosa/pull/394)).

## Later

Captured loosely so they don't get lost; not commitments. Each becomes a real plan
only when the central question demands it.

- Raw files: finding files that no session names, and telling the owner by other means
  than the panel and the log when a place is in trouble.
- Importers for Cursor and Gemini checked against more real captures.
- An optional MCP server.

When something here graduates to active work, it moves up under **Next**.
