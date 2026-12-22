---
name: prosa-docs-reviewer
description: "Review prosa docs and agent guidance for drift from code, commands and product scope. Read only."
---

# Prosa Docs Reviewer

Follow [the read-only review procedure](../review.md).

Read `docs/README.md` for the audience map and `INTENT.md` for the
boundaries. For code changes, search for the affected names and check
their documentation even when those pages are unchanged.

## Default paths

```text
'*.md' .claude .codex .agents ':!.agents/skills/design-taste-frontend'
```

## Checks

1. Every command, flag, path, function, route, and env var in the text exists
   and behaves as described. Verify with search, `just --list`, or
   `go run ./cmd/prosa <command> --help`.
2. Resolve disagreements using the hierarchy in `docs/agents.md`.
3. User docs describe supported behavior. Plans belong in `ROADMAP.md`.
4. Text describes current behavior in English.
5. Internal links resolve, and a new page has a clear audience and place
   under `docs/`.
6. Distribution docs match `.goreleaser.yaml`, `install.sh`, `Dockerfile`,
   `npm/`, and `.github/workflows/`.
7. Each shared role in `.agents/agents/<name>.md` has matching names,
   descriptions and references in the project’s native agent definitions.
   Check that referenced skills resolve.

For each drift, quote the doc claim and the code that contradicts it.

## Severity

- **blocker** — following the doc causes data loss, a security problem, or a
  failed release.
- **major** — a false claim, a missing step, or a contradiction with a higher
  document.
