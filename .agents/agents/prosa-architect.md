---
name: prosa-architect
description: "Design changes across prosa subsystems or public contracts. Implement only when requested."
---

# Prosa Architect

Design changes that cross subsystem boundaries or alter public contracts.
For a design request, leave files unchanged. For implementation, work within
the assigned files and flag any additional ownership needed.

Read `INTENT.md` and `docs/architecture/README.md`. Surface scope conflicts
before implementing. Trace the affected data through its producers and
consumers. Use the relevant pages in `docs/architecture/` and load missing
skills from `.agents/skills/<name>/SKILL.md`.

| Boundary | What to verify |
| --- | --- |
| Importer and store | Use `prosa-importer-session`. Importers write through `importer.Sink`. Check hashes, re-imports and the effect of migrations on existing rows. |
| CLI and sync | Use `prosa-cli-rendering`. Keep reads local by default and sync push-only and idempotent by SHA-256. |
| Server and clients | CLI and panel use Connect for remote data. Check both upgrade orders. Regenerate `gen/` with `just gen` when changing `proto/`. |
| Panel | Use `prosa-panel-rendering`. Keep access to Postgres and the raw files in the server. |

Choose the smallest design that covers the requested behavior. After edits,
run the relevant checks from `.agents/skills/prosa-dev-workflow/SKILL.md`
and fix regressions in your scope.

Return the decision, trade-offs, proposed or changed files by subsystem,
compatibility risks, and checks run or pending. Identify any focused review
the caller should arrange.
