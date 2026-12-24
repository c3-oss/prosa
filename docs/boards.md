# Boards

A board has the tasks of one project, each on a card. You do a card yourself, or give
it to agents that you made. They work on it, talk about it on the card, and leave you
one set of changes to decide about.

Writing and moving cards costs nothing. Only starting an agent does, and every card
has a limit.

To let agents work, a machine has to take runs first. See
[running agents](running-agents.md#make-a-machine-available). For how boards are
built and what protects you, see [the architecture](architecture/boards.md).

## Make a board

In the panel, choose **Make a board** on the page of a project, or go to **Projects**
and then **All boards**. A board can also begin with only a name, for something that
has no folder yet. Its agents can start once you choose where they work.

A project has one board. It cannot be deleted yet. To have its agents work somewhere
else, finish first what they are at, and decide about their changes.

## Cards

Write a title under **Backlog** or **To do** and press Enter. The field stays ready
for the next one. Open a card to describe it. Say what it is about, and when it is
done, because that is what an agent reads.

| | Move a card |
| --- | --- |
| Mouse | drag it |
| Keyboard | see below |
| Thumb | press **…** on the card and choose a column. A phone shows one column at a time |

| Key | On a card |
| --- | --- |
| Arrows | go to another card |
| Enter | opens it |
| Space | picks it up. Then the arrows move it, Space or Enter puts it down, and Escape puts it back |
| M | shows the columns to choose from |
| N | writes a new card, from anywhere on the board |

A move starts nothing and stops nothing. In an open card, the button with the name of
the column moves it too.

You can delete a card when no agent works on it and its changes are decided. One that lends
its limits to cards that agents made goes after them.

## Where a card is

There are five columns, the same on every board. While agents work, prosa moves the
card for you.

- **In progress**: an agent is at work.
- **Blocked**: something waits for you. The card says what.
- **Done**: the agents are finished and nothing waits for you.

| In Blocked it says | What happened | What you can do |
| --- | --- | --- |
| Asks you | an agent has a question or wants a permission | answer it on the card |
| Stuck | an agent cannot go on and said why | answer in a comment, and ask it to go on |
| Failed | an agent failed, was cut off, or waited 12 hours for its machine | ask it again |
| At its limit | the money or the turns are used up, or an agent reached the share that it got | allow more and start again |
| To review | everybody is done and there are changes | [decide about them](#decide-once) |

A machine can leave in the middle of a start. Then the card says that the agent may
have started there, and prosa does not send it again. If the machine comes back and
has it, the agent goes on. Look there before you ask again.

The same cards are on top of the Agents page, and the number on its tab counts them.

When you stop the whole card, or one agent on it, before everybody is done:

- Nobody had begun: the card is back where it was.
- Somebody had begun: it goes to **To do**, and whoever waited for their turn does not start.
- There are changes: it goes to Blocked, so that you decide about them. If you throw them
  away, it goes to To do.

Your own move wins. A card that you moved stays there, whatever its agents do, until
you start it again or ask an agent on it.

## Give a card to agents

Open the card and choose **Give it to agents**. For each agent, say when it starts:

- **First**: right away. Several can be first.
- **Second**, **Third** and so on: one at a time, when everybody before is done. They
  wait while the card waits for you.
- **When asked**: only when you or another agent asks it.

**Save without starting** keeps your choice and spends nothing.

These limits are for all agents of the card together:

| Limit | Starts as | Meaning |
| --- | --- | --- |
| Look, Edit, Full | Edit | the most that any of them may do here. The settings of the agent and of the machine can only make it less |
| Stop at | $2 | the money for the whole card |
| Turns | 8 | how many times an agent may start, whoever asked. The most is 100 |
| They may ask each other | yes | an agent may start another one of this card. Each time is a turn |
| Cards that they make may start by themselves | no | see [cards that agents make](#cards-that-agents-make) |

What Look, Edit and Full mean is in [running agents](running-agents.md#how-much-it-may-do).
Choose Full when you start the card. It lasts for that work: when nobody works any more, the
card is back at Edit, also when an agent stopped to ask you something. To go on in Full,
start the card again with it.

The spending is counted a few seconds behind the agent, so a card can end slightly
above its limit.

**Stop all** ends the work and the order. What was said and changed stays.

## Talk on a card

Everybody writes in **What happened**: you, your agents, and prosa when a card moves.

A comment alone starts nobody, whatever names are in it. To have an agent read it now,
choose it under **Ask** before you send. That starts it, within the limits of the card.
You can ask an agent that was not on the card, and then it is.

Agents can ask each other when you allowed it, but only the ones on the same card. The
question and the answer are comments, so you can follow along. Two that ask each other
in a circle end when the turns do.

**Conversation** beside an agent opens all that it did, step by step. A reply there may ask
for less than the card allows, such as only looking, and never for more.

An agent on Grok Build cannot use the board. It gets the card as text, and its last words
become its comment. So it cannot ask others, make cards or move them.

## Decide once

In a git project, all agents of a card work in one copy. Those that change files take
turns, and each finds what the ones before it did. Your project stays as it is.

When everybody is done, **What changed** shows all of it, and you decide once:

- **Keep the changes** merges them into the branch that your project is on. When they do
  not fit, nothing changes and the card says why.
- **Leave on a branch** keeps them on a branch in your project.
- **Throw away** removes them.

A folder without git has no copy. Agents work right in it, and there is nothing to
decide afterwards.

Work that can go on side by side belongs on two cards, because each has its own copy.

## Cards that agents make

An agent that finds other work can make a card for it. It goes to Backlog and says who
made it. Nobody works on it until you start it.

If you allowed that such cards start by themselves, an agent may hand one to an
agent of its card, which starts at once. Its money and its turns count on the first
card. From one card, and the cards that came out of it, agents can make 10.

## Your agents and skills

**Your agents** and **Skills** are beside **Runs** on the Agents page.

An agent has a name and a face, what it runs on, the most it may do, a prompt and skills.
There are four to begin with. Say in one line what it is for, because the others read
that to know whom to ask.

A skill is a folder with a `SKILL.md`, in the open format that Claude Code and Codex use.
Write one in the panel, or bring a folder. If a skill has more than text in it, such as a
script, each machine has to allow it first:

```sh
prosa runner skills allow tide-tables
```

A change makes a new version, and the page says who saved it and from where. A
conversation that has begun keeps the agent and the skills as they were. When you
changed an agent, your next start or question on a card begins a new conversation with
the new version. An agent that is still at work there, or waits for an answer, goes on as
it was, also with a question that you ask it then. A changed skill has to be allowed
again if it has scripts.

## The same from a terminal

A card is `bird-radio/12`, or only `12` when you are in that project.

| Command | What it does |
| --- | --- |
| `prosa boards` | all boards |
| `prosa boards new <name>` | makes one for the project that you are in, or `--on <machine> --in <project>` |
| `prosa boards set <board>` | changes its name, or where its agents work |
| `prosa cards [board]` | the cards of a board. `--needs-you` shows what waits for you on all of them |
| `prosa cards add <title>` | a new card. `--description -` reads the rest from a pipe |
| `prosa cards show <card>` | the card and what happened to it |
| `prosa cards edit <card>` | a new `--title` or `--description` |
| `prosa cards move <card> <column>` | moves it to the top, `--after <number>` or `--last` |
| `prosa cards give <card> <agent>…` | who works on it. Only with `--start` does somebody start |
| `prosa cards comment <card> <text>` | writes on it. `--ask <agent>` starts that agent |
| `prosa cards diff <card>` | what its agents changed |
| `prosa cards keep\|branch\|discard <card>` | decides about the changes |
| `prosa cards stop\|remove <card>` | stops its agents, or removes the card |
| `prosa crew` | your agents, with `show`, `new`, `edit` and `remove` |
| `prosa skills` | your skills, with `show`, `add <folder>` and `remove` |
| `prosa runner skills` | the skills with scripts that this machine allows, with `allow` and `deny` |

For example, Rook builds, Wren looks at it afterwards, and Ines waits until somebody
asks:

```sh
prosa cards add "Show the tide on the first page"
prosa cards give 12 Rook Wren Ines:asked --limit 3 --start
prosa cards comment 12 "Use meters, please" --ask Rook
prosa cards diff 12
prosa cards keep 12
```

`give` takes the limits as `--limit`, `--turns`, `--freedom`, `--asking`, `--no-asking`,
`--new-cards` and `--no-new-cards`. What you leave out stays as it was.
Everybody whom you do not name leaves the card. Without names, the same agents stay.

A question of an agent is answered with `prosa runs answer`. `prosa cards show` has the
whole command.

## What an agent can never do on a board

- Change an agent, a skill, a limit, or who is on a card.
- Edit a description or a comment, or delete anything.
- Answer a question that another agent asks you.
- Keep the changes, leave them on a branch or throw them away.
- See another board.
- Write under your name.

What others wrote on a card reaches an agent as something that they said, and changes
none of this. An agent may still believe it, and spend the money of the card on it.

These rules are about the board. In **Full**, or with a command that you allow, an agent
can do on that machine what you can, and use prosa as you. Choose Full with that in mind.
