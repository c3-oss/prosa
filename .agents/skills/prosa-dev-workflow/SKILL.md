---
name: prosa-dev-workflow
description: Use when choosing prosa checks, regenerating protobufs, changing repository tooling or preparing commits.
---

# Prosa Dev Workflow

`AGENTS.md` has the repository map and coding conventions, `INTENT.md` has
the scope, and `docs/architecture/README.md` describes the shape of the code.
This skill covers how to pick a validation lane and land a change.

## Toolchain

Tools are pinned in `devbox.json`, and `.justfile` holds every recipe
(`just --list`). Outside `devbox shell`, prefix a command with
`devbox run --` when a tool is missing from `PATH`. GoReleaser and Docker are
installed separately.

## Validation lanes

Run the focused check first, then widen.

| Change | Focused | Before finishing |
| --- | --- | --- |
| Importer | `go test -race ./internal/importers/<package>/...` | `just test-race` |
| Store, search | `go test -race ./internal/store/...` | `just test-race` |
| CLI | `go test -race ./internal/cli/...` | `just test-race`, `just test-integration` |
| Server | `go test -race ./internal/server/...` | `just test-race` |
| Raw file storage | `just test-storage` | `just test-race` |
| Panel | `go test -race ./internal/panel/...` | `just test-race` |
| Proto | `just gen`, then inspect `gen/` | `just test-race` |
| Markdown, agent config | `just lint-md`, `just lint-agents` | `just quality` |
| Release, Docker, npm | `just npm-check` | `just snapshot`, `just docker-build` |

Run `just lint` on any Go change; the pre-push hook covers only the non-Go
gates in `just quality`.

`just ci` is the full local lane. It runs `go mod tidy` and `just gen`, which
write to the tree, and ends with `git diff --exit-code`. Run it on a clean
tree, after committing. With work in progress, run `just vet`, `just lint`,
`just test-race`, `just test-integration`, and `just build`.

`just docker-build` builds three images, one per binary. A direct
`docker build` needs `--target prosa`, `--target prosa-server`, or
`--target prosa-panel`; without one, Docker builds the last stage,
`prosa-panel`.

## Generated code

`gen/` is generated from `proto/` and committed. Regenerate with `just gen`
in the same change as the proto edit. `just gen-check` passes once the
regenerated files are committed.

## Commits

- `type(scope): subject`, imperative. Accepted scopes are listed in
  `commitlint.config.cjs`, for example `feat(importers): …`,
  `fix(panel): …`, `chore(tooling): …`.
- Body lines stay within 100 characters.
- Split large refactors into several commits grouped by category of change.

## References

- `docs/agents.md`: decision checklist and starting points per area.
- `docs/contributing.md`: conventions in narrative form.
- `docs/distribution/release.md`: release runbook.
