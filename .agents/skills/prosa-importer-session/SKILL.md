---
name: prosa-importer-session
description: Use when implementing or reviewing prosa source mappings, canonical session fields, raw preservation or re-imports.
---

# Prosa Importer Session

## Sources of truth

Read these before editing parser behavior:

- `docs/architecture/canonical-session.md`: the mapping every importer fills.
- `docs/architecture/importers.md`: interface, idempotency, raw preservation.
- `docs/sources/<agent>.md`: the source format of the agent being changed.

Registered importers are listed in `registeredImporters()`
(`internal/cli/agents.go`).

## Interface

`pkg/importer/importer.go` defines:

- `Importer`: `Name`, `DefaultRoots`, `RootsUnder(base)`, `Walk(ctx, root)`,
  `Import(ctx, path, sink, opts)`.
- `Sink`: `WriteSession`, `LastHash`.
- `SkipCache`: optional `Sink` extension that remembers policy skips.
- `SourceFiles`: optional `Sink` extension that remembers what source files
  looked like, so `RunSingleFile` does not read an unchanged one.

Importers that map one source file to one session go through
`importerutil.RunSingleFile`, which owns hashing, idempotency, skips, raw
preservation, project identity, and the write. `internal/importers/claudecode/`
is the model. Hermes `state.db`, OpenCode, and Grok Build have their own flow
because their sources do not map one file to one session.

## Import sequence

1. Compute the sha256 of the artifact to be stored. Single-file sources are
   hashed before parsing; projected sources are hashed after projection.
2. Unless `opts.Overwrite` is set, return a no-op result when
   `sink.LastHash` matches or `SkipCache` holds a skip for the same hash.
3. Parse, then classify usage with `importpolicy.ClassifyForImport`. Sessions
   with explicitly zero usage are recorded as skips.
4. Preserve the raw artifact.
5. Call `sink.WriteSession`, which stores the session, usage, tools, turns,
   and hash in one transaction.

A new hash means a full re-import of that session. This keeps importers
simple.

## Raw preservation

- The artifact lives under
  `paths.RawRoot(agent)/<YYYY>/<MM>/<session-id>.<ext>`, because the agent may
  delete its own file later. Source files are read-only to prosa.
- Single-file sources are copied byte for byte. Multi-session databases and
  multi-file sessions store a canonical per-session JSONL projection.
- `RawHash` is the sha256 of the stored artifact. The server rejects uploads
  where the two differ.

## Mapping rules

- Session IDs, timestamps, project fields, first prompt, and raw path stay
  stable across re-imports.
- `projectid.Apply` (`internal/projectid`) resolves the git remote and the
  `.prosa.yaml` marker from the session's cwd. Bespoke importers call it
  directly.
- When projected output changes for unchanged source bytes, bump
  `session.ProjectionVersion` and document it in `canonical-session.md`;
  otherwise stored sessions keep the old projection.
- If a useful source field has no canonical slot, propose a contract change
  and wait for a decision.
- Send diagnostics to `importerutil.Logger(opts)`, because the sync progress
  frame relies on capturing them. Report malformed records once per file, with
  a count and the first offending line.

## Tests

Cover what the change touches: session ID extraction, first prompt,
timestamps, tool calls, usage, malformed and truncated input, sessions with no
turns, and the no-op on an unchanged hash.

```bash
go test -race ./internal/importers/<package>/...
go test -race ./internal/store/...
just test-race
```
