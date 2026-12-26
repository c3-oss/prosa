# Roadmap

The high-level direction lives in [`INTENT.md`](INTENT.md). This file is the
short-horizon list — what is actively being worked on or queued next.

prosa follows [semantic versioning](https://semver.org). What a version 1.x keeps is in
[`docs/upgrading.md`](docs/upgrading.md#what-stays-the-same-in-1x).

## Next

Drafts that wait for a decision, each with a pull request:

- Starting and controlling agents from prosa
  ([#390](https://github.com/c3-oss/prosa/pull/390)).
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
- Single sign-on for organizations: another way to prove an address, and a place
  to say which domains join which organization
  ([what it needs](docs/architecture/access.md#what-a-single-sign-on-needs)).
- Invitations by mail. Today the panel gives a link to pass on.

When something here graduates to active work, it moves up under **Next**.
