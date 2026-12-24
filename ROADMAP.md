# Roadmap

The high-level direction lives in [`INTENT.md`](INTENT.md). This file is the
short-horizon list — what is actively being worked on or queued next.

prosa is still unstable; versions live in the `0.y.z` range. The current
release is `0.11.0`; the next patch will be cut as a follow-up.

## Next

- **Local prune** (in progress): `prosa prune` deletes local raw copies of
  old sessions the server confirmed holding; sync records push state and
  advertises reclaimable disk; `show --raw` streams pruned raws from the
  server. Metadata, turns, and search stay local.

- **Running agents** ([guide](docs/running-agents.md),
  [design and threat model](docs/architecture/runner.md)): `prosa runner` makes a
  machine available, and the Agents page and `prosa run` start Claude Code, Codex
  and Grok Build there. Open:
  - [ ] Grok Build proven with a real login.
  - [ ] Questions from Codex, through its app server and not `codex exec`.
  - [ ] A message on the phone when a run needs you.
  - [ ] A pull request as one more way to settle a run.

- **Boards and your own agents** ([guide](docs/boards.md),
  [design and threat model](docs/architecture/boards.md)): each project has a board
  with five fixed columns. A card goes to one or more agents that you made, with a
  prompt and skills of their own. They share one copy, talk through comments, and
  stop at the limits of the card. Open:
  - [ ] MCP servers for an agent. The data has room for them. Who sees their
    credentials is not decided.
  - [ ] The board for agents on Grok Build, which cannot be told of a server for one
    run.
  - [ ] Images and files on a card.

The "After v0.11.0" list below is the open backlog — items move up here
when they become real plans.

## After v0.11.0

Captured loosely so they don't get lost; not commitments. Each of these
becomes a real plan only when the central question demands it.

- Cursor and Gemini importers stabilize against representative captures.
- Token / cost ingestion across importers (the data is in the raw; the
  canonical schema needs the slots).
- Optional MCP server (high-value, intentionally post-MVP per INTENT).
- Organizations / users (also intentionally post-MVP per INTENT — schema
  doesn't carry hooks yet).

When something here graduates to active work, it moves up under **Next** with
a concrete checklist.
