# Architecture: boards

A project has a board, a board has cards, and people assign cards to agents. For how
to use it, see [boards](../boards.md). How an agent is started and kept inside its
limits is in [runner](runner.md), and everything there holds here too: a card
starts agents through the same door.

## Words

| Word | Means |
| --- | --- |
| **Board** | the cards of one project, in five fixed columns: Backlog, To do, In progress, Blocked, Done |
| **Card** | one task, with a description, comments, limits and the agents on it |
| **Agent** | something you made: a name, a face, what it runs on, the most it may do, a prompt and skills |
| **Skill** | a folder with a `SKILL.md`, in the open format that Claude Code and Codex read |
| **Run** | one conversation of an agent. On a card, an agent has one, and goes on in it |
| **Turn** | one time that an agent is started on a card, by you or by another agent |

## Three promises

1. **Nothing is spent that you did not allow.** Only starting spends money. Moving,
   writing and assigning a card to an agent do not. A person starts a card.
   Who may be asked there, how much in all and how many turns is on the card.
2. **You always know how it stands.** While agents work, a card is in In progress.
   When they stop, it goes to Blocked if something waits for you, and to Done if
   nothing does.
3. **Nothing lands without you.** All agents of a card change one copy of the
   project. You look at it once and decide once.

## Where a card is

The server applies the rule of the second promise after every report of a machine,
in the transaction that stores it, so a card cannot stay in In progress with nobody
at work. What waits for you is one of these, and the card says which:

| Reason | When |
| --- | --- |
| a question | an agent asks something, or wants a permission |
| stuck | an agent moved the card to Blocked and said why |
| failed | an agent failed or was cut off |
| limit | the money or the turns of the card are used up |
| changes | the agents are done, and there is something to look at |

One rule runs when nobody works on a card any more, whatever ended it: a report, a stop
of the whole card or of one conversation, a machine that says late that it never began,
or one that is away. The first row that fits counts:

| What happened since you started it | The card goes to | Who waits for its turn |
| --- | --- | --- |
| you moved it | nowhere: your move wins | as in the rows below |
| an agent asks, failed, was cut off, or used up a limit | Blocked, with the reason | waits for your answer |
| there are changes to look at, and nobody is next | Blocked | as in the rows below |
| nobody began | where it was, with the reason that it had | waits only if the card still waits for you |
| somebody was stopped | To do | does not start |
| everybody is done | Done, or it stays when somebody is next | starts |

Two things hold in every row. Stopping the card ends the order, also when an agent finished
at that moment. **Full access** ends with the work: when nobody works with it and nobody is
next, the card is back at **Can edit**. Work that is being stopped does not count, and an
answer is a new request. A card whose changes you discard goes to To do.

An agent may move its card too. It has to say why when it moves it to Blocked. It
cannot move a card to Done while changes wait for you. A person's move wins: after
it, neither agents nor the rule move the card until somebody starts it again. A
person who moves a card out of Blocked has dealt with its reason, so that goes, and with it
the order of those who waited. A move starts nothing and stops nobody at work.

## Several agents on one card

Each agent on a card has a place in the order: it starts **now**, **after** the ones
before it are done, or **when asked**. Later ones wait until everybody is done, and
do not start while the card waits for you. They keep their place: when you answer the
one that is stuck, the order goes on after it. Stopping the card ends the order.

**Assigning** is `AssignCard`: one agent on or off, with its place, while the card is locked.
So two people, or two quick presses, each change only what they meant. An agent that is at
work or waits for an answer cannot be taken off, and `AssignCard` never starts anybody.
**Starting** is `ControlCard` with an ID of the request, so a double press starts once. It
begins with whoever began and did not get to the end, also after you left the card for later,
and goes on with those who have not begun. When all are done, everybody starts again.
`boards.Next` decides that for the server and the panel. New limits can come along in the same
step.

**One copy.** The first agent that may change something gets a worktree of the
project for the whole card, `prosa/<title>-<board>-<number>`. One agent writes in it at
a time. The next one that wants to write waits for its turn, and what the last one
did is a commit with its name. Agents that only look may read it at the same time.
A copy for each agent would let them write at once, and then somebody has to merge
the results, and you would have to look at each. Work that can go on side by side
belongs on two cards.

In a folder without git there is no copy, and the same turns hold for the folder.

The copy stays on the machine where it was made. While its changes wait for you, nobody
starts on the card from another machine, because a second copy would hide the first.
The card knows which machine holds the copy: the one of the newest message that could
change something. When an earlier machine comes back with changes that nobody knew of, the card stops and
names the machine and the branch, and the review stays about the newer ones.

**They talk through comments.** A comment alone wakes nobody, whatever names are in
it, because text that looks like an order must not be one. To wake somebody, an agent
uses a tool, `ask_agent`, with the agent and the question. The question becomes a
comment. The other agent answers with a comment, and if the first one asked for it,
the answer wakes it again. It does not wait meanwhile, so it holds no place and no
turn to write.

**What a person answers stays on the card.** The question of a run goes away with its
answer, so the answer becomes a line on the card (`asked`), with the question. A refusal
of a permission gets one only with a reason, and an allowed command none. What a stuck
agent needs is on the card already, and so is the comment that helps it, also when
somebody wrote it in the conversation of the agent. The others on the card get these lines
with their next turn, among the comments.

**What limits them.** A call is refused unless all of these hold:

- the card was started by a person and has not been stopped or settled since;
- its owner let agents ask each other on this card;
- the other agent is on the card, and is not the one that asks;
- there are turns left, and money.

Every start counts, whoever asked, so two agents that ask each other in a circle
end when the turns do. The card then goes to Blocked and says so.

**Money.** The limit of a card holds for all its agents together. A start gets what
is left, less what the agents at work may still spend, divided by the starts that
wait. The machine ends an agent at that amount, as it does for any run.

**Cards from agents.** An agent may create cards on its board, up to ten for one card.
They go to Backlog and wait for a person, who starts them with limits of their own. An
agent may name an agent of its card for the work, and that starts nobody.

## Agents and skills

An agent has versions. A change makes a new one, and a run names the version that it
used, with the version of every skill. So history shows what an agent was told at
that time. A conversation keeps its version. A new start by a person takes the
newest one and a new conversation. A skill that changed alone reaches an agent with its
next conversation.

What a run may do is the least of three: the agent's own most, the card's, and the
machine's. When a person asks for more than the machine allows, it is refused with what to
change there. What an agent asks for is made to fit. A reply in a conversation can ask for
less for that turn. **Full access** is chosen on
the card with each start and ends [with the work](#where-a-card-is).

A version has room for connections to MCP servers (`mcp`). It stays empty and is not in
the interface. Before it is, somebody has to decide who may see their credentials,
and a machine has to be able to refuse them, as it does scripts.

### How an agent gets them

| | Claude Code | Codex | Grok Build |
| --- | --- | --- | --- |
| Prompt | `--append-system-prompt-file` | `developer_instructions` | `--rules` |
| Skills | a plugin folder of the run | their names, what they are for and where they are, in the instructions | the same as Codex |
| Board | `--mcp-config` with only this server | `mcp_servers.board` | not yet: it cannot be told of a server for one run |

An agent without the board works on a card all the same: it gets the card as text, and
its last words become its comment.

## How an agent reaches the board

`prosa board-mcp` is a small MCP server inside prosa that talks over its input and
output. It has the operations that people have as `prosa cards`: read the board, read a
card, comment, move, create a card, and ask another agent.

A command would have been simpler to build. It does not work in Codex when it only
looks, because its sandbox has no network. In Claude Code every command passes the gate
or asks a person. And the credential would be in the environment of every program that
the agent starts.

The server makes the credential when it hands out a start, and keeps only its hash. The
machine writes it to a file that only its owner can read, and tells the MCP server
where. It opens one board. It ends with the message that it was made for.

## Threat model

What [runner](runner.md#threat-model) says stays true. A board adds text that agents
read and other agents wrote, agents that start agents, and scripts inside skills.

### Rules

1. **What an agent may do comes from its settings, the card's and the machine's.** It
   never comes from what the agent reads. No text changes a setting, wakes an agent
   or answers a question.
2. **Who said something comes from the credential.** The server knows the run from it,
   and the run knows its agent. A name in the request does not count.
3. **An agent has fewer operations than a person, and not the same ones with a check
   in front.** Its credential opens a short list of procedures. Everything else is
   refused before it reaches a handler.

### What an agent cannot do

Create or change an agent or a skill. Raise a freedom. Change a limit, who is on a
card, or who may be asked. Edit somebody else's words, or any description. Answer a
question of an agent. Merge changes, keep them on a branch or discard them. See another
board, a session or a machine. Remove anything.

### Who could attack, and what stops them

| Who | What they could try | What stops them | What is left |
| --- | --- | --- | --- |
| Text on a card, in a comment, in a file or on a web page | make an agent do something else | the freedom of the run, and your look at the changes. What others wrote on a card reaches an agent between marks that say who wrote it, and the marks cannot be closed from inside | an agent may believe it, and spend the card's money on it |
| An agent that was talked into something | flood the board, wake others in a circle | turns and money of the card, 30 comments in a turn, 10 new cards for a card, and the length of each | noise on one board, under its own name |
| | pass on the bad text to a freer agent | the other one has its own freedom and asks before commands as always | with **Full access** nobody asks. So it is chosen on the card each time |
| | take the credential and use it later, or elsewhere | it ends with the message, opens one board, and has the rights that the agent has anyway | during the message, a program that the agent starts could write as the agent |
| | find prosa's own login on the machine | as in runner: the gate and the sandboxes | with **Full access**, or in a command that you allow, it can read what you can, and that login can change agents too |
| A skill | bring a script that runs | a skill with more than text in it runs only after the owner of the machine allowed exactly that content there. A changed one is a new one. With Can read and Can edit its scripts pass the same gate as any command | text in a skill is a prompt, and has its power |
| | write outside of its folder | names are checked by the server and again by the machine: no `..`, no absolute path, no link | |
| A stolen device token | change an agent that later runs on another machine | every version says who saved it and from where, and the page shows it. Scripts need the machine's say. Starting on another machine needs that machine's say | it can change prompts. `prosa devices revoke` ends it |
| A server that was taken over | send any prompt and any skill | as in runner, and scripts are refused | as in runner |

### When many write at once

- A comment is a new row. Nobody replaces another one's.
- A new title or description names the version that it changes. If somebody else was
  faster, it is refused, and the page shows both.
- A move says after which card, and not at which number. The board is locked for the
  moment that it takes to find the place.
- Each new thing carries an ID of the request, so sending it again makes nothing new.
- Two reports about one card are applied one after the other, so the last agent to end
  is the one that finds the card without others.

## Merging

Merging changes the code of a person, so it says what it does and does only that:

- **The branch goes along.** The page names the branch that the project is on, and the order
  carries that name (`onto`). The machine compares it at the moment of merging. When the
  project is on another branch by then, nothing is merged and the card says so. A decision
  that names no branch, as from the terminal, gets the one that the machine reported last.
- **A failed merge leaves everything as it was.** The machine tries it first and undoes the try.
  The changes stay open for a decision.
- **The card says "merged" when the machine did it**, and by whom it was decided.

## Data

Migration `0042_boards`:

- `boards`: key, name, and where its agents work (a machine and a folder), which a project
  may not have yet.
- `cards`: number on its board, title, description, column, place, limits, what waits for
  you, and what the agents changed in all.
- `card_agents`: who is on a card, in which order, when it starts and its run.
- `card_notes`: comments, moves and everything else that happened, each with who did it.
- `card_orders`: merge, branch and discard for a card, until its machine has done them.
- `agents`, `agent_versions`, `skills`, `skill_versions`. Versions do not change.
- `runs` names its card, its agent, the version, and the skills it used. `run_messages`
  names the run that asked, and whether the answer wakes it.
- `run_keys`: the hashes of the credentials.

A board that is deleted stays in the table, and its cards with it. Its project can have a new
one. Deleting is refused while an agent works there or changes wait for a decision.

A machine may still have something to say about what was deleted. Its reports are taken, and
nothing starts from them. When it turns out to have work that nobody knew of, the card comes
back, and so does its board unless the project has a new one. Then the work goes on under
**Runs**, where it can be stopped.

A machine that is taken off the list holds nothing for ever: **Stop** ends its work at once
as interrupted, a decision that it had not carried out is open again, and **Discard** works
without it. When the machine comes back, it gets the stop and the discard, and what it says
about the work counts. An agent that is deleted stays on the cards where it worked, and a
start passes over it.

A board belongs to the project with the same repository or folder. So there is one kind
of project, and its page has the board. One that has no folder yet is only a board,
and becomes the project of the folder that it gets.
