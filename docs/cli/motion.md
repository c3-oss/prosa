# CLI Motion And Progress

Motion in Prosa exists to answer one question:

> Is this command still doing useful work?

Animations must be compact, bounded, and easy to ignore. They are never the
primary product surface.

## Where Motion Is Allowed

Motion is allowed for:

- `prosa sync`;
- `prosa setup`;
- `prosa login`;
- future long-running import or upload commands.

Motion is not allowed for:

- `prosa`;
- `prosa search`;
- `prosa show`;
- `prosa analytics`.

Read commands render once and exit.

## Progress Model

`prosa sync` draws one row per agent that has sessions, and one for the server when the
device is logged in:

```text
prosa sync                                             401 of 561 · 2s · 1s left
────────────────────────────────────────────────────────────────────────────────
✓ claude-code  ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━      357  357 new
⠹ codex        ━━━━────────────────                 44/204  44 new
· server       waiting

  codex · …/rollout-2026-04-02T22-32-00-f0e47a9b.jsonl
```

The import sends each session to the server as it goes. After it, sync compares both
sides and sends what is missing. The server row then counts too:

```text
✓ claude-code  ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━      357
✓ codex        ━━━━━━━━━━━━━━━━━━━━                    204
⠹ server       ━━━━━━━───────────────                12/37  12 sent
```

Required parts:

- the operation, with the banner of a legacy bundle when there is one;
- how far the run is, how long it has taken, and how long it still needs;
- one row per agent: its state, a track, how many sessions are done of how many, and what
  came of them. Sessions that did not change go unsaid;
- one line with the current agent and file;
- the bounded error region.

The states are a spinner while a row works, `·` before that, `✓` after it, and `✗` when
something in the row failed. The server row goes from `waiting` to `comparing`.
Only a successful comparison with no work left shows `up to date`. If the server
cannot be reached, the row says `unavailable`. Other comparison errors show
`comparison failed` and the summary omits unknown session counts.

A track is as long as the number of sessions of its agent next to the others. Tracks go
away in terminals too narrow for them, and the numbers stay.

The view must not grow with total work size. A sync touching thousands of files
uses the same number of lines, apart from the bounded error list. There are at most as
many rows as agents.

The last frame stays on screen as the account of what each agent brought. The totals
follow below it, without what is zero. One blank line separates the shell prompt from the
header.

Do not rotate whimsical or celebratory copy.

## Errors During Motion

Errors stay visible while the command continues. Keep the latest five errors.

```text
errors
  +3 earlier errors hidden
  cursor       …/chats/2026-05-29/session-c.jsonl
               parse message: missing timestamp
```

The message of an importer often repeats the path. The view writes `…` there, because the
line above has it.

The command should finish with a non-zero exit status only when the requested
operation cannot complete. Per-file importer errors can be summarized at the
end while allowing the rest of the import to proceed.

Warn-level diagnostics are counted rather than printed while the frame is
live — an out-of-band write desyncs the in-place repaint — and the tally
lands in the final summary. Plain and `--json` mode stream them to `stderr`
as they happen.

## Cancellation

In a terminal, `ctrl+c`, `q` and `SIGTERM` cancel a sync. What is saved or sent stays, the session on its way is left
for the next sync, and nothing is half written. The command waits until the work has
stopped, releases the terminal, prints one short line to `stderr`, and exits with status 1:

```text
error: sync canceled
```

Both `ctrl+c` and `SIGTERM` cancel a login waiting for browser approval, including during setup.

Do not leave alternate-screen artifacts, hidden cursors, or partial control
sequences behind.

## Plain And Script Mode

Plain mode is selected when either `stdout` or `stderr` is not an interactive
TTY, or when a verbose/plain flag explicitly requests it.

Plain mode must not use:

- alternate screen;
- cursor movement;
- spinner frames;
- ANSI color;
- animated rewrites.

Plain sync should stream progress and errors as structured logs to `stderr`.
Final summaries may go to `stdout` when they are the command result.

```text
time=2026-05-30T16:31:22-03:00 level=INFO msg=imported agent=codex session=codex-2026-05-30-1342 status=done legacy=false dur=41ms
time=2026-05-30T16:31:22-03:00 level=INFO msg=imported agent=claude-code session=claude-2026-05-29-2118 status=skipped legacy=false dur=12ms
Live:     imported 44 · skipped 51 · errors 1
```

## Setup And Login Motion

Setup and login use a short checklist. Each step prints once and stays. Only the line of the
step that waits for the browser moves:

```text
✓ server      https://prosa.example.com
· notice      sessions are sent to this server unredacted, secrets included

Open this URL if the browser did not start:
https://prosa.example.com/cli/authorize?request_id=abc123

⠹ auth        waiting for browser approval · ctrl+c cancels
```

That line becomes `✓ auth        approved`. The URL stays as it was printed: a terminal
wraps a long one, and a redraw that counts lines would then erase the wrong ones.

## Resize Behavior

Progress must tolerate terminal width changes.

When width shrinks:

- truncate paths from the left;
- shorten the tracks, then drop them;
- preserve the state, the counts and the errors of each row;
- never wrap a row.

When width grows, restore detail on the next frame.

## Performance Constraints

Rendering must be independent of total work size. The progress view should be
computed from counters, the current item, and a bounded error list.

Long paths are truncated from the left so the session id or filename remains
visible:

```text
…/2026/05/30/session-a.jsonl
```

