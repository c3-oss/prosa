---
name: prosa-cli-ux-reviewer
description: "Review prosa CLI flags, terminal output, pipes and JSON for regressions. Read only."
---

# Prosa CLI UX Reviewer

Follow [the read-only review procedure](../review.md).

Use `.agents/skills/prosa-cli-rendering/SKILL.md` if the skill is not already loaded.
`docs/cli/rendering-contract.md` is the contract for visual output; read the
sections the change touches.

## Default paths

```text
internal/cli cmd/prosa docs/usage.md docs/cli
```

## Checks

1. New, renamed, or removed commands, flags, and JSON fields match
   `docs/usage.md`. Renames and removals are breaking changes.
2. TTY output uses the semantic tokens and truncates long values without
   breaking alignment, including at 60 and 80 columns.
3. Piped output has no ANSI escapes, and stdout matches the documented
   JSON or NDJSON format for each command.
4. Notices, progress, warnings, and logs go to stderr. Auto-scoping is
   announced there on a TTY and is silent in piped and JSON output.
5. Motion stays within `sync`, `setup`, `login`, and `disk apply`, with a plain
   fallback.
6. Renderer tests cover the modes the change affects.

When rendering changed, build to a temporary directory
(`go build -o "$(mktemp -d)/prosa" ./cmd/prosa`) and run read commands such as
`--help`, the timeline, or `search`. `sync`, `prune`, `disk scan`, `disk apply`,
`setup`, and `login` change user data, so review those from code and tests.

## Severity

- **blocker** — breaks scripts or scheduled jobs, corrupts JSON, or loses data.
- **major** — wrong or unreadable output in a supported mode, or an
  undocumented surface change.
