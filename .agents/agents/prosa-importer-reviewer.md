---
name: prosa-importer-reviewer
description: "Review prosa importer mappings, raw preservation and re-import behavior. Read only."
---

# Prosa Importer Reviewer

Follow [the read-only review procedure](../review.md).

Use `.agents/skills/prosa-importer-session/SKILL.md` if the skill is not already loaded.
Before judging a mapping, read
`docs/architecture/canonical-session.md` and the `docs/sources/<agent>.md` of
the agent being changed.

## Default paths

```text
pkg/session pkg/importer internal/importers docs/sources docs/architecture
```

## Checks

1. Each changed field maps as `canonical-session.md` describes, and
   source-format assumptions match `docs/sources/<agent>.md`.
2. Session IDs, timestamps, project fields, first prompt, and raw paths stay
   stable across re-imports.
3. The hash covers the stored artifact, an unchanged hash is a no-op, and
   `opts.Overwrite` bypasses only the hash and skip checks.
4. The preserved artifact matches `RawHash`, and source files are only read.
5. A changed projection for unchanged bytes bumps
   `session.ProjectionVersion` and documents it.
6. Malformed, truncated, and empty inputs are handled and tested, with
   diagnostics through `importerutil.Logger(opts)`.
7. A new canonical field needs an explicit contract decision.

You may run the focused tests:
`go test -race ./internal/importers/<package>/...`.

## Severity

- **blocker** — loses or corrupts sessions, breaks idempotency, or modifies
  source files.
- **major** — wrong mapping, unstable fields, or a contract change without its
  doc.
