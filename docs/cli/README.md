# Prosa CLI Design

This directory defines the output design contract for the `prosa` CLI.

The CLI exists to answer one question quickly:

> What did I work on in the last few days?

The interface should feel like a quiet command surface: dense, readable,
scriptable, and carefully paced. It has two kinds of readers, people and AI agents, and no
change may serve one at the cost of the other. Prosa should borrow the polish of modern
agent CLIs without adopting their resident chat UI shape.

## Design Direction

Prosa is not a terminal app that stays open. It is a set of commands that run,
print well-structured output, and exit.

The right feel is:

- fast local recall;
- calm hierarchy;
- compact status;
- stable columns;
- short messages;
- precise progress;
- zero decorative noise.

Modern agent CLIs are useful references for craft:

- Charmbracelet-style terminal primitives: restrained color, spinners, tables,
  rails, and spacing.
- Codex-style automation discipline: progress and diagnostics separated from
  final command output.
- Claude Code-style status awareness: concise context, session identity, and
  useful activity verbs.
- Cursor-style environment context: cwd, project, branch, and mode surfaced
  early without dominating the screen.

These are references, not patterns to clone. Prosa read commands remain
one-shot renderers.

## Reference Inputs

- Charmbracelet Gum: compact shell-script UI primitives, including spinners,
  tables, styling, and structured logs.
  <https://github.com/charmbracelet/gum>
- Charmbracelet Crush: terminal-first agent polish, session awareness, and
  status-heavy developer workflows.
  <https://github.com/charmbracelet/crush>
- OpenAI Codex CLI: interactive terminal UI separated from scriptable
  non-interactive mode.
  <https://developers.openai.com/codex/cli>
- OpenAI Codex non-interactive mode: progress on `stderr`, final output on
  `stdout`, and JSONL for automation.
  <https://developers.openai.com/codex/noninteractive>
- Claude Code CLI: print mode, JSON/stream-JSON output, status lines, color,
  and spinner verb customization.
  <https://code.claude.com/docs/en/cli-reference>
- Claude Code terminal configuration: theme selection and terminal color
  compatibility.
  <https://code.claude.com/docs/en/terminal-config>
- Claude Code status line: semantic color usage for status, git, and context
  information.
  <https://code.claude.com/docs/en/statusline>
- Cursor CLI: terminal/headless split, environment context, and resize/truncate
  behavior for agent terminal surfaces.
  <https://cursor.com/en-US/cli>

## Output Anatomy

Human TTY output should usually follow this shape:

```text
context line

heading                                                   totals of the group
─────────────────────────────────────────────────────────────────────────────
content row                                                           numbers
  supporting row                                            id to copy

hint about the next command
```

What a person reads stands on the left, in the default foreground. Numbers stand on the
right, where they line up. What supports them is muted.

The context line is optional and belongs on `stderr` when it describes scope,
source, warnings, or diagnostics. Command data belongs on `stdout`.

Examples of context lines:

```text
prosa · local · scoped to c3-oss/prosa · last 7d
prosa · local · all projects · last 30d
search · local · scoped to c3-oss/prosa · "sqlite"
```

Use the context line to remove ambiguity. Do not turn it into a banner.

## Color Scheme

Prosa should use a soft semantic palette, closer to modern agent CLIs than to
traditional bright ANSI dashboards. Primary text should usually be the
terminal's default foreground. Color is for structure, identity, and state.

The palette should feel muted on dark terminals and still legible on light
terminals:

- no pure ANSI red, green, yellow, cyan, or blue for normal UI;
- no large saturated blocks;
- no rainbow agent identity system;
- no color-only meaning;
- no bold red search snippets unless the terminal is already high-contrast.

Every color has a value for dark and one for light backgrounds. The hues are those of the
web panel, and the [rendering contract](rendering-contract.md#semantic-tokens) lists them.
Projects are the only identities with a color of their own, because the question is what a
person worked on. Agents and devices are told apart by their names.

For 256-color terminals, use the nearest xterm indices. When color support is weak,
fall back to default foreground, bold, underline, and spacing.

## Command Surfaces

`prosa` renders a recent work timeline. It is optimized for scanning by day,
project, agent, and prompt.

`prosa search` renders evidence blocks. Each result should answer: where was
this match, who said it, and why is it relevant?

`prosa sync` is the primary animated surface. It should show the progress of each agent,
current work, errors, and a factual final result.

`prosa setup` and `prosa login` may use a short checklist flow. They should
feel like configuration commands, not onboarding screens.

`prosa show <session-id>` renders a transcript to read. It must keep raw output easy to
pipe and preserve, because it is also the audit command.

`prosa analytics <report>` is a compact operational table. Bars and charts are there to
compare numbers, not to decorate them.

## Terminal Grammar

Symbols carry structure, and each has one meaning. The
[rendering contract](rendering-contract.md#structural-symbols) lists them. `…` is the only
truncation marker.

Do not use emoji.

## TTY And Plain Modes

Interactive TTY output may use:

- semantic color;
- day headings with totals;
- rules, bars and charts;
- rails beside output, code and quotes;
- responsive truncation;
- compact spinners;
- in-place status updates;
- bounded error blocks.

Plain/script output must use:

- no ANSI escapes;
- no cursor movement;
- no spinners;
- stable rows;
- tab-separated text, structured logs, JSON, or NDJSON depending on command.

When output is piped, redirected, or requested with `--json`, Prosa should
prefer boring and parseable over pretty.

## Agents As Readers

An agent runs a command without a terminal, reads everything it prints, and decides from
that alone what to run next. So:

- every row leads somewhere: listings print the id that `show` takes, and hits the turn;
- an empty result says where prosa looked and how to look further, because "nothing" would
  read as "it never happened";
- an error is one line that names the fix, such as the valid reports or the command that
  was meant;
- output is as small as the question: `--limit`, `--turns` and `--max-output-lines` cut it,
  and a cut is always marked;
- help has examples that run as they stand, and `prosa help agents` explains the rest on
  one page. A test checks that its commands, flags and columns exist.

## Stdout And Stderr

`stdout` is for command data:

- timeline rows;
- search result rows;
- raw JSONL;
- analytics rows;
- final summaries;
- JSON/NDJSON streams.

`stderr` is for operational context:

- automatic project scope notices;
- progress;
- warnings;
- importer errors;
- cancellation notices;
- logs.

For automation, this mirrors the useful agent CLI pattern: progress can stream
while the final result remains easy to pipe.

## Non-TUI Boundary

The CLI must not implement these for read commands:

- `j/k` navigation;
- row selection;
- inline drill-down;
- side panels;
- drawers;
- persistent tabs;
- expand/collapse state;
- full-screen layouts.

The web panel owns richer interactivity. The CLI owns fast local recall.
