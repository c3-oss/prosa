# Roadmap

The high-level direction lives in [`INTENT.md`](INTENT.md). This file is the
short-horizon list — what is actively being worked on or queued next.

prosa follows [semantic versioning](https://semver.org). What a version 1.x keeps is in
[`docs/upgrading.md`](docs/upgrading.md#what-stays-the-same-in-1x).

## Next

Pull requests that wait for a decision:

- Starting and controlling agents from prosa, a draft
  ([#390](https://github.com/c3-oss/prosa/pull/390)).
- Organizations and teams, and who sees whose sessions, a draft
  ([#392](https://github.com/c3-oss/prosa/pull/392)).
- Boards, and agents of your own that work on them, a draft
  ([#394](https://github.com/c3-oss/prosa/pull/394)).
- Choosing in the panel what leaves the disk, including session files of Claude Code
  and Codex ([#457](https://github.com/c3-oss/prosa/pull/457)).

Safer defaults that wait for a decision, because each changes something that works today:

- A logout that also ends copies of the session cookie
  ([#399](https://github.com/c3-oss/prosa/issues/399)).
- A limit for unfinished uploads on the temporary disk
  ([#400](https://github.com/c3-oss/prosa/issues/400)).
- A CLI that refuses plain HTTP to a remote server
  ([#438](https://github.com/c3-oss/prosa/issues/438)).

Smaller work is on the [C3 OSS board](https://github.com/orgs/c3-oss/projects/2).

## Later

Captured loosely so they don't get lost; not commitments. Each becomes a real plan
only when the central question demands it.

- Raw files: finding files that no session names, and telling the owner by other means
  than the panel and the log when a place is in trouble.
- Tokens and cost per project in the reports.
- The command that a tool ran, in the transcript. `prosa show --raw` has it.
- An index over the turns of a session, for faster search in very long ones.
- Importers for Cursor and Gemini checked against more real captures.
- An optional MCP server.

When something here graduates to active work, it moves up under **Next**.
