# Architecture: runner

The runner is `prosa` itself, kept on by the system on a machine with agents.
It takes work from the server, starts agents, and brings what they write into
prosa. For how to use it, see [running agents](../running-agents.md).

## Shape

```
internal/runs/            words and rules that every side shares: states, freedoms
internal/runner/
├─ runner.go              asks for orders, checks them, counts the running ones
├─ config.go              what the owner of the machine allows (runner.json)
├─ agents.go              finds agents, and turns a freedom into their flags
├─ work.go                one message from start to end
├─ task.go                reports, imports, retries, and clean-up after a restart
├─ ask.go, gate.go        questions of the agent, and what it may do unasked
├─ git.go                 the copy of a project, its changes, and what becomes of it
├─ proc.go                turns into the agent, and ends all it started
├─ record.go              what is on the disk: runs, the log, the spending of a day
├─ service.go             systemd user unit and LaunchAgent
└─ fakeagent/             stands in for Claude Code in tests
internal/cli/runner_import.go   the ordinary importer and push, for a few files
internal/server/handlers/       runs.go for people, runner.go for machines, run_feed.go
```

[`codexcw`](https://github.com/c3-oss/codexcw) starts the agents and reads what
they say. Where it has no option for something, the runner uses
`WithExecutable`: codexcw starts prosa, which sets the folder, more flags, a
process group and a clean environment, and then turns into the agent.

## One conversation, one session

A conversation has two streams, and only one of them is kept.

```
agent ──▶ its session file ──▶ importer ──▶ store ──▶ push ──▶ transcript
   └────▶ events ──▶ what it does now, its questions, text still being written
```

- The session file that the agent writes is the only source of the transcript.
  The runner imports it with the same importer that `prosa sync` uses, each time
  it grew, and pushes it. A session is imported whole and replaced by its ID, so
  nothing doubles, whoever imports it and how often.
- The runner knows the session's ID. Claude Code gets one before it starts, and
  Codex and Grok Build say theirs first. The run stores it.
- Codex sessions are persistent. Without that there is no file to import.
- A message knows its place in the transcript. The runner reads the session
  before it hands a message over, so it knows how many turns there are, and says
  so in its reports (`turns_before`). What belongs to the message begins after
  that many. In a new session that is 0. It is -1 until the agent gets the
  message. A machine that does not say leaves it out, and only then is the place
  guessed from the words and the time.
- Events only say how the run stands. When they are lost, the transcript is
  still complete.
- Text that is being written shows below the transcript, and goes when the
  transcript has it.

### When something goes away in the middle

| What goes away | What happens |
| --- | --- |
| The server | the agent goes on. Reports and pushes are tried again until they arrive, soon at first and then every minute |
| The runner, turned off | it stops its agents, imports what they said, and the run is **Cut off** |
| The runner, killed | on its return it ends what it left behind, imports the files, and reports the run as cut off |
| The way to the server, at the very end | the run is done and marked as `unsent` until the rest of its conversation is there. The page says so, and `prosa run` waits for it |
| The panel or the browser | nothing. The page reads the state again when it is back |

`TestOneConversationIsOneSession` in `internal/cli` runs this through the real
importer, server and Postgres.

## Orders and reports

`RunnerService.Poll` waits up to half a minute for orders: start, stop, answer,
keep, branch, discard. `RunnerService.Report` sends the state of a run.

- An order comes again until the machine acknowledges it, which it does after
  writing it to its disk. A start that is on the disk never happens a second
  time.
- A report carries a number that grows. The server ignores an older one.
- An end that comes again, because changes were settled or an answer got lost,
  does not touch a reply that waits by then.
- An answer makes an agent work again, so it takes a place under
  `--max-running` like a start does. Without one it waits on the machine, and it
  goes before new starts.
- A decision about the changes has two steps: the changes go where they belong, and
  the copy goes away. The record says when the first one is done, so a runner that
  stops in between does nothing twice.
- Before a merge, the record says which branch it goes into and where that branch was.
  A runner that stopped in the middle finishes on that branch only. When the branch has
  the work already, the decision is done, whatever the project is on by then. When the
  project is on another branch, nothing is merged and you decide again. The record also
  says which order it was, so the same one that comes again after a restart is not a
  new decision.
- When git refuses to take the copy away, as it does with a locked one, keep and branch
  still count: the copy stays on the disk, the log says where, and the next message gets
  a new one.
- The first decision about the changes counts. Another one is refused until the
  machine says how it went.
- A start that was not sent is free: it can be stopped, deleted, changed and
  moved without its machine. It goes to Later when it waited for 12 hours, and at
  once when the machine leaves the list, forgotten or revoked.
- The server looks every minute for what waited too long, so the 12 hours also end
  while the machine is away. Several servers can share one database.
- A start that was sent and never acknowledged may be at work on the machine. After
  the same 12 hours, or when the machine leaves the list, the run is **Cut off** and
  says so. It stays with that machine, does not go out again and cannot be
  deleted, so nothing starts twice unless somebody asks for it again. That is also so
  for a reply behind it that waits too long: the run does not go to Later. When the
  machine says later that it has it, that counts, and the run goes on from there.
- A request that comes again, such as after an answer that got lost, gets the run
  that it made or changed, and changes nothing. A change does not make the run
  forget the requests before it.
- One session has one run. Two requests to continue it at once get the same
  answer as two that come one after the other.
- The queue is the rows of `run_messages` that no machine has. A machine gets as
  many as it has room for, and one per run at a time.
- Postgres notifications wake machines and open pages. They may get lost, so
  everybody who waits also looks again by themselves.

Migration `0040_runs` has `runners` (the machines), `runs`, `run_messages`
(every start, with who asked) and `run_orders`. `0041_run_places` adds the columns
about where a run works and where its messages are in the conversation, and
`0043_run_releases` the ones about which requests changed it and who let a saved
message start.

## Copies of a project

The machine decides whether a run gets a copy: always when the folder is in a git
project, unless somebody asked to work in place. What the server says about it is
a guess from the list of projects.

A run that may change a git project gets a worktree of its last commit, on a
branch `prosa/<title>-<id>`, under prosa's data folder. What it changed is the
difference to that commit, taken through an index of its own, so the project's
index is not touched. Keeping commits on the branch and merges it. A merge that
does not fit is undone, and one that would replace a file that git ignores does
not begin. A branch that exists is never reset. A reply after **Leave on a
branch** goes on from that branch, on a new one.

An agent can write a repository's settings, and some of them start programs. So
git runs here without hooks, file monitors and external diffs, and the runner
notes the settings that name a program before the agent starts. When they are
different afterwards, it does not touch the repository and says so. An agent
that left its branch for a commit further on is brought back to it. When the two
have nothing in common, prosa keeps the copy and says so. It does the same when
a submodule, or a git project that the agent made inside, has work that is only
in the copy, because git would keep its name and lose its files.

## Runs on a card

A start with a kit belongs to a card of a [board](boards.md). The kit has the prompt of
the agent, its skills, the text of the card and a key for the board.

**The files of a run.** `kit.go` writes them to `runner/kits/<run>/`, which only you can
read. They go away when the message ends, and at the next start of the runner if it was
killed.

| | Claude Code | Codex | Grok Build |
| --- | --- | --- | --- |
| Prompt and how to use the board | `--append-system-prompt-file` | `developer_instructions` | `--rules` |
| Skills | a plugin of the run, `--plugin-dir` | name, description and path in the instructions | the same |
| Board | `--mcp-config`, tools allowed by name | `mcp_servers.board` | none, the card's text has to do |

In Look and Edit the board is the only connection that Claude Code gets. In Full your
own stay too, as in every run in Full.

The text of the card stands at the end of the prompt between `<card>` marks, and text
from the card cannot close them. The head of each `SKILL.md` is written again with only
its name and description, because in Claude Code a head can also allow tools and start
programs.

**The board.** `prosa board-mcp` is a small MCP server on stdin and stdout. The agent
starts it, and it finds the address and the key in the file that `PROSA_BOARD_CRED`
names. The key is not in an argument, a record or a log, and it ends with its message.
A call that is sent twice carries the same request id, so that it counts once.

**Skills are checked again.** The machine counts the hash of a skill itself. One with
more than text in it only starts when `runner.json` has that name with that hash. The
refusal says which command allows it, and `prosa runner log` keeps it.

**One copy.** `cards/<board>-<n>.json` has the workspace of a card, and its runs have
none. The first run that may change something opens it. One run at a time may write in
it, and the machine checks that too. After each turn of a writer, what changed becomes a
commit `<agent>: <title>` on the branch of the card. When that is not possible, it stays
in the copy without a commit. A copy without changes goes away when nobody is in it. A
run that only looks works in the copy when there is one, and otherwise in the project.

**What the server hears.** `ReportCard` says what the card changed: while a writer works,
and before the last report of a run, because the server places the card by it. It is
sent again like a report, also after a restart. Orders to keep, branch or discard a card
go through the same code as those of a run. The last words of an agent go with the end
of its turn, at most 20 KB.

## Threat model

Starting an agent from a web page means running code on a machine from a web
page. This section says who could abuse that, what stops them, and what does
not.

### What there is to protect

The machine: its files, its logins and its network. The project's code. The
money that agents spend. The conversations.

### Who decides

The owner of the machine, in `runner.json` on that machine. The runner reads it
again for each order and checks the order against it, whatever the server says:
starts, replies, and also bringing changes into a project. An empty or broken
file allows nothing. Only `prosa runner` on that machine changes it. No order
can. A new machine lets agents only look, until its owner allows more there.

What is refused stays on the machine: a session is sent only after its folder
turned out to be allowed. Closing a folder stops the agents in it, and nothing
more of their conversations and changes is sent, also not what waited for the
server. A run stays in the folder and with the agent it began with. A session that this
machine did not start is only continued when its own folder is allowed. Nobody's
session is continued within 20 seconds after somebody else wrote to it.

### Who could attack, and what stops them

| Who | What they could try | What stops them | What is left |
| --- | --- | --- | --- |
| Someone on the internet | reach the runner | it opens no port. It connects out to your server | the server and the panel are as safe as you host them |
| Another website in your browser | start or allow something in your name | every form carries a token bound to your login, cookies are `SameSite`, and the page cannot be framed | |
| Someone with your panel login, or an open browser | start agents | allowed folders, agents, the most freedom and the spending limits of the machine. Every start is in the machine's own log | inside those limits they can do what you can |
| A stolen device token | start agents on your other machines, or answer their questions | a machine takes orders from itself and the panel only, unless it was turned on with `--from-devices` | it can start agents on the machine it was stolen from. `prosa devices revoke` ends it |
| An app token | anything about runs | it cannot reach the runs at all | |
| A server that was taken over | send any order | the runner refuses folders, agents, freedoms and limits that the machine does not allow, and logs the refusal | it can start agents inside those limits, answer their questions, and read all that they say. With `full` allowed, that is the machine |
| Text that an agent reads: a web page, an issue, a file | make the agent do something else | **Can read** refuses what does more than read. **Can edit** works in a copy of a git project. Claude Code asks there before each command that does more than read, and the others stay in their sandbox. Nothing gets from a copy into your branch before you keep it | an agent in **Can read** can read what it is allowed to and say it in the conversation. You are the check in **Can edit**, and the sandbox is for an agent that does not ask. In a folder without git, or in place, changes are there at once |
| The project itself | run its own code as soon as an agent starts | in **Can read** and **Can edit**, Claude Code starts without the project's settings, hooks and connections to other services | tests and builds that you allow run its code. So allow only folders you trust |

### How much each freedom is worth

- **Can read** in Claude Code is a list of tools that read, inside the project. A
  shell command goes through when `gate.go` knows the command and each of its
  options as ones that only read. Everything else is refused, also what would
  have been harmless. That includes names that the shell would fill in at the
  start of a word, because a file can be called like an option. Git is refused
  when the project's settings name a program, and runs without hooks.
- **Can edit** in Claude Code lets it change files in its folder. Every command that
  does more than read, and everything outside of the folder, asks.
  **Always allow** covers what its button says, until the run ends.
- **Can read** and **Can edit** in Codex and Grok Build are the sandboxes of those agents.
  prosa adds nothing to them, and they do not ask.
- **Full access** has no protection. The machine has to allow it, and it has to be
  chosen each time. It is not carried over to a reply or to another run.

The gate is not a sandbox. A process that you allow has your rights. For work
that you do not trust, run the runner as another user or in a virtual machine.

### What is written down

`runner/log.jsonl` in prosa's data folder has every start, refusal, answer and
end with who asked and from where. Only the machine writes it, so a server that
was taken over cannot change it. `prosa runner log` shows it. The server keeps
who asked for each message of a run, from where and when. Starting a saved run
does not change that: who started it, and when, is kept next to it, and the
machine's log names that person. A run that started cannot be deleted.

The server gets the names of the folders you allow and the addresses of their
repositories, without the names, passwords and tokens that some people keep in
such an address.

The settings, the records and the log can only be read by you. The service file
has paths and no keys. An agent does not get prosa's own settings in its
environment, but it runs as you, so in **Full access**, or in a command that you allow, it
can read prosa's login like any other file of yours.

### What is not covered

- Someone who already is you on the machine.
- An agent that spends money faster than its session file shows it. The limit
  works a few seconds behind.
- What the company behind the agent does with what the agent sends.

## The page and the person

A page changes while somebody uses it, and that must never do more than they
chose.

- A form that starts something has no default button. Enter in a field starts
  nothing, and Enter in the note to an agent refuses.
- A choice in the form for a new run is sent to the server to draw the rest. What
  was chosen meanwhile is asked again. Starting waits for the answer, and stops
  when it changed something that was in sight, or when the person went on writing.
  Of two buttons pressed meanwhile, the last one counts.
- A form that goes on with a session sends how it said it would: in the same one,
  or in a new one that knows it. When that does not fit any more, nothing starts.
- A form that somebody writes in stays while the page around it changes.
- Sending takes the keyboard of a phone away at once. What the person goes to
  while it is on its way keeps the focus.
- A button that came or moved in the last 0.7 seconds takes no click, because it
  is not the one that somebody aimed at.
- An answer names its question. The server refuses one for another question, one
  that leaves a question open, and one that allows with a note, because the note
  would be lost.

## Tests

`fakeagent` speaks the lines of Claude Code and writes the same kind of file. A
prompt tells it what to do: say something, slowly, ask, write a file, print
nonsense, fail, hang, leave a process behind, or call a tool of the board. The tests of the runner put it
on the `PATH` as `claude`. No test starts a real agent.
