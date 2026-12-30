---
name: prosa-cli-rendering
description: Use when implementing or reviewing prosa CLI flags, TTY rendering, piped output, JSON or progress.
---

# Prosa CLI Rendering

## Public surface

`docs/usage.md` is the user-facing reference and
`go run ./cmd/prosa <command> --help` shows the current flags. Commands:

- Read: `prosa` (timeline), `search`, `show`, `analytics <report>`.
- Import and sync: `sync`, `prune`, `profiles`, `schedule`.
- Server: `setup`, `login`, `logout`, `devices`.

Report names live in `validAnalyticsReports`
(`internal/cli/analytics.go`). Global flags are registered in
`internal/cli/root.go`.

Scripts and scheduled jobs depend on this surface. Renaming or removing a
command, flag, or JSON field is a breaking change: surface it before making
it, and update `docs/usage.md` in the same change.

## Output modes

| Mode | When | Rules |
| --- | --- | --- |
| TTY | interactive terminal | Lipgloss semantic tokens, responsive truncation |
| Plain | piped or redirected | no ANSI, no cursor movement, no spinner |
| JSON | `--json` | only documented JSON/NDJSON on stdout, no scope notice |
| Text | `show --text` | the transcript without layout, equal in a terminal and a pipe |

- stdout carries the command's result. Notices, progress, warnings, and logs
  go to stderr, so pipelines stay parseable.
- Colors and symbols come from the tables in
  `docs/cli/rendering-contract.md`. Output stays understandable with color
  disabled.
- 80 columns is the baseline. Truncate prompt and snippet text before
  structural metadata, with `…` as the only marker.

- People and AI agents read this CLI. For an agent, a listing prints ids, an empty
  result says where it looked, and an error names the fix. New columns go at the end.
  Keep `prosa help agents` (`internal/cli/agents_topic.go`) true.

## Motion

`sync`, `setup`, and `login` may animate on a TTY, each with a plain
fallback for cron, LaunchAgent, and systemd. Read commands render once and
exit. While a progress frame is live, only the renderer writes to the
terminal, because any other line desyncs its cursor accounting.
`docs/cli/motion.md` has the full contract.

## Project scoping

Without `--all`, read commands may auto-scope to the project detected from
cwd: git remote, then `.prosa.yaml` marker, then the longest stored project
path that contains cwd. Interactive output announces the scope on stderr;
piped and JSON output is scoped without a notice.

## Validation

1. Add or update tests beside the renderer in `internal/cli/render/`;
   `timeline_test.go` is the model. Cover TTY, plain, and JSON when the
   change affects them.
2. Run `go test -race ./internal/cli/...`.
3. For visual changes, run the binary in a pseudo-terminal at 60, 80, 100,
   and 140 columns, and check alignment and truncation.
4. Pipe the command through `cat` and, where supported, `--json` through
   `jq`.

## References

- `docs/architecture/cli.md`: handler files, render pipeline, sync internals.
- `docs/cli/rendering-contract.md`: tokens, channels, truncation order.
- `docs/cli/screens.md`: screen mocks.
- `docs/cli/motion.md`: progress model and fallbacks.
