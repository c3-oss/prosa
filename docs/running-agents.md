# Running agents

prosa can start an agent on one of your machines and show the conversation
while it happens. You write what you want in the panel or in a terminal, answer
the agent's questions from wherever you are, and decide what becomes of its
changes.

It works with Claude Code, Codex and Grok Build. The agent runs on your machine
with your login. prosa only starts it.

To plan work on cards, and to have several agents of your own work on one, see
[boards](boards.md).

For how it is built and what protects you, see
[the runner](architecture/runner.md).

## Before you start

- A [prosa server and panel](self-hosting.md) that you own.
- A machine with macOS or Linux, prosa, and an agent that is signed in.
- That machine is logged in to your server: `prosa login --server <address>`.

## Make a machine available

Name the folder with your projects:

```sh
prosa runner on ~/code
```

At first agents only look there. Most people want them to change files soon. If you
do too, allow it on that machine:

```sh
prosa runner on --freedom edit
```

You still choose for each run whether it may. What the words mean is in
[how much it may do](#how-much-it-may-do).

The machine shows up under **Agents**, **Machines** a few seconds later, with the agents it
has. It stays there after a restart. The runner connects out to your server, so
no port is open and it works behind a router.

On Linux, services of a person end when that person logs out, unless the system
is told to let them linger. On a server that you only visit, turn that on for
your account, or the runner goes off when you leave.

What a machine allows is written on that machine, in `runner.json` next to
prosa's other settings. Nobody can change it from the panel. Where you choose how much
an agent may do, the panel and `prosa run` say what the machine does not allow, and the
command that changes it.

| Command | What it does |
| --- | --- |
| `prosa runner` | whether it is on, its agents, folders and limits |
| `prosa runner on [folder…]` | turns it on, with the folders you name |
| `prosa runner off` | turns it off, also after a restart |
| `prosa runner allow <folder>…` | opens one more folder |
| `prosa runner deny <folder>…` | closes a folder, and stops the agents in it |
| `prosa runner log` | who asked for what on this machine, and how it went |
| `prosa runner run` | runs in this terminal and not in the background |

`prosa runner on` takes these flags. It keeps them for the next time.

| Flag | Starts as | Meaning |
| --- | --- | --- |
| `--freedom look\|edit\|full` | `look` | the most freedom that a run may have here |
| `--agents claude,codex,grok` | all | the agents that may start |
| `--max-running N` | 3 | how many agents may work at the same time. One that waits for your answer does not count, and goes on when there is room |
| `--run-limit N` | 5 | the most dollars that one start may spend |
| `--day-limit N` | 25 | the most dollars that this machine may spend in a day |
| `--from-devices` | off | also take runs that your other machines ask for |

Allowing a folder means that you trust what is in it. An agent reads the
project's own instructions, and running its tests runs its code.

### When it runs without your settings

The service starts without the environment of your terminal. It takes along
where prosa and your agents keep their files (`PROSA_HOME`,
`CLAUDE_CONFIG_DIR` and the like) and your `PATH`. It does not take keys. An
agent that needs an API key from the environment has to be signed in instead.

## Start something

Under **Agents**, **Runs**, **New run** asks what should be done, in which project
and with which agent. **Model and limits** has the rest. **Start** starts it, and
**Save for later** keeps it without starting.

In a terminal:

```sh
prosa run "why does the login test fail?"
prosa run --freedom edit "fix the login test"
prosa run --on workshop --in dungeon --agent codex "explain the save format"
git diff | prosa run "review this" -
```

`prosa run` works in the project you are in and shows the conversation. Ctrl+C
stops the watching and not the agent.

### How much it may do

You choose this each time. It starts at the safest.

| | Claude Code | Codex and Grok Build |
| --- | --- | --- |
| **Can read** | reads and answers. A command that does more than read is refused | reads in the agent's own sandbox |
| **Can edit** | changes files, and asks you before a command that does more than read | changes files, and runs commands in the agent's own sandbox without asking |
| **Full access** | does anything on the machine without asking | the same |

In a git project, an agent that may change files works in a copy, unless you ask
for the project itself. In a folder without git there is no copy. See
[Decide about its changes](#decide-about-its-changes).

A new machine only allows **Can read**. `prosa runner on --freedom edit` on that
machine allows **Can edit** as well, and `--freedom full` allows all three. **Full
access** is never chosen for you.

### Limits

A run stops when it reaches its limit in dollars. The machine has a limit for a
start and one for a day, which nobody can go over from the panel. The spending
is calculated from the tokens in the conversation, a few seconds behind the
agent, so a run can end slightly above its limit.

When the machine is full, a run waits and is **Up next**. When the machine is
away, a run waits up to 12 hours and then is **saved for later**, so nothing old
starts by surprise. A reply waits as long, and then the run says that it was not
sent.

When a machine goes away while a run is on its way to it, nobody can tell whether
the agent started. Such a run is not saved for later. After 12 hours it is **Cut
off** and says why. Look at that machine before you run it again somewhere else.
When the machine is back and did start it, the run shows how it went.

**Take off this list** removes a machine that is away. What waits for it is
saved for later at once, where you can delete it or move it to another machine with
**Change**. What was on its way to it is **Cut off** at once. The machine comes
back when its runner is on again, and starts nothing of that. `prosa devices
revoke` does the same to a machine that you revoke.

## While it works

What needs you is in the inbox, the oldest first. The top of every page says how
much there is, such as "3 need you", and leads there.

| It says | Meaning |
| --- | --- |
| Saved | starts when you say so |
| Up next | waits for its turn, or for its machine |
| Working | an agent is at it |
| Needs you | the agent asks something and waits, for as long as it takes |
| To review | done, with changes for you to decide about |
| Done, Failed, Stopped | how it ended |
| Cut off | the runner or the machine went away in the middle, or before it said that it started. The run says which. Reply to go on |

- **Answer** a question with one press, or in your own words. **Always allow** holds until this run ends.
  When you refuse, you can tell the agent what to do instead. Enter in that field
  refuses.
- **Reply** at any time. A working agent reads it when it is done with what it
  does now. A reply may do as much as the run, but after
  **Full access** it starts at **Can edit**.
- **Stop** ends the agent and everything it started. What was said is saved, and
  a reply goes on from there.
- **Run again** fills the form with what was asked, so you can change it first.
- **Change** does the same for a saved run, and what you send takes its place.
  Replies that wait behind it stay as they are. The form shows them.

The conversation is an ordinary session. It is in Sessions, in search and in
Insights, once, with the same ID that the agent gives it. The details of a run
have the command to go on with it in a terminal.

## Decide about its changes

An agent that edits a git project works in a copy: a worktree on a branch of its
own. Your files stay as they are, and several agents can work in one project at
the same time. The copy begins at the last commit, so it does not have what you
have not committed. Files that git ignores are not part of the changes. They go
away with the copy, and Claude Code is told so.

When it is done, the run shows what changed, line by line. Three things are left
out, and the run still names each of these files:

- the lines of a file whose change is longer than 200 KiB
- the lines of all further files after the first 500, or after 2 MiB of changes
- what is not text

To see them before you decide, look at the copy on that machine. In the project,
`git worktree list` says where it is. In the copy, with `main` for the branch
that your project is on, `git diff --merge-base main` shows the lines and
`git status` names the new files.

- **Merge** commits them and merges them into the branch that your project is on.
  The button names that branch. When the project is on another one by then, or the
  changes do not fit, nothing changes and the run says why.
- **Keep on a branch** commits them on their branch and removes the copy. When
  you reply later, the agent goes on from there on a new branch.
- **Discard** removes the copy and its branch.

The machine looks for git itself, also in projects that are too deep in a folder
to be on the list. A folder without git has no copy. The agent works right in it, and there is
nothing to discard afterwards. In a git project you can ask for the same with
**Work right in the project** or `--in-place`.

## Go on with a session you already have

**Continue** on any session goes on with it. When the agent, the machine and the
folder are the same, the agent goes on in the same session, also when you
started that session yourself in a terminal. Otherwise a new session starts that
knows what was said before. On another machine prosa chooses the project for you
only when exactly one there is the same repository. So you can begin with Claude Code on one machine and
go on with Codex on another.

The form says which of the two it does. When that is not possible any more, such
as after you continued the session in another tab, nothing starts and the form
says what it would do now. `prosa run --continue` only goes on in the same
session, and `--with` always starts a new one.

prosa does not go on with a session that somebody used in the last 20 seconds,
so two agents never write to one conversation.

## The same from a terminal

| Command | What it does |
| --- | --- |
| `prosa run <what to do>` | starts and shows it |
| `prosa run --later <what to do>` | saves it for later |
| `prosa run --continue <session> <what to do>` | goes on in a session, where it is |
| `prosa run --with <session> <what to do>` | starts a new one that knows an earlier one |
| `prosa runs` | the latest runs, `--needs-you` for the ones that wait for you |
| `prosa runs <run>` | one run |
| `prosa runs watch <run>` | shows the conversation, and lets you answer |
| `prosa runs answer <run> yes\|always\|no [why]` | answers a question. With `--question <id>`, only the one you saw |
| `prosa runs reply <run> <text>` | says more |
| `prosa runs diff <run>` | what it changed |
| `prosa runs keep\|branch\|discard <run>` | decides about the changes |
| `prosa runs start\|stop\|delete <run>` | starts a saved one, stops one, deletes one that never started |
| `prosa runs machines` | the machines that take runs |

Every command takes `--json`, and then prints one line of JSON for each thing. A
run that failed still ends with an error. The first letters of a run's ID are
enough.

`prosa run` prints the conversation to the output and everything else beside it,
and it only ends without an error when the whole conversation has arrived.

## When something is off

| What you see | What to do |
| --- | --- |
| The machine is not under **Machines** | run `prosa runner` there. It says whether the runner is on and reaches the server |
| "… is not signed in on this machine" | sign in there: `claude auth login`, `codex login` or `grok login` |
| A project is missing in the list | open its folder on that machine: `prosa runner allow <folder>` |
| Edit or Full cannot be chosen | that machine does not allow it. Run there: `prosa runner on --freedom edit`, or `full` |
| "takes runs only from the panel and from itself" | allow your other machines there: `prosa runner on --from-devices` |

A runner does not work on Windows.
