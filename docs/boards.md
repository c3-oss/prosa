# Boards

A board has the tasks of one project, each on a card. You do a card yourself, or assign
it to agents that you made. They work on it, talk about it on the card, and leave you
one set of changes to decide about.

Writing, moving and assigning cards costs nothing. Only starting an agent does, and every
card has a limit.

To let agents work, a machine has to take runs first. See
[running agents](running-agents.md#make-a-machine-available). For how boards are
built and what protects you, see [the architecture](architecture/boards.md).

## Make a board

Go to **Boards** and choose **New board**. It needs a name, and the folder that its agents
work in. A board without a folder is fine too: its cards are yours to do, and agents can
start once you choose a folder under **Board settings**.

**Boards** opens the one that you used last. Its name leads to the others.

A project has one board. To have its agents work somewhere else, finish first what they
are at, and decide about their changes. **Delete board** takes the cards along and leaves
the project as it is. It is refused while agents work there or changes wait for you.

## Cards

Press **+** on **Backlog** or **To do**, write a title and press Enter. The field stays
ready for the next one. **New card** has room for a description and for who does it. Say
what the card is about, and when it is done, because that is what an agent reads.

Move a card with the mouse or the keyboard, or open it and choose its **Status**. A phone
shows one column at a time.

| Key | On a card |
| --- | --- |
| Arrows | go to another card |
| Enter | opens it |
| Space | picks it up. Then the arrows move it, Space or Enter puts it down, and Escape puts it back |
| N | a new card, from anywhere on the board |

A move starts nothing and stops nothing.

You can delete a card when no agent works on it and its changes are decided. One that lends
its limits to cards that agents made goes after them. If its machine is gone for good, take
the machine off the list. Then you can stop what it had and discard its changes from here.

## Assign it to agents

Press the face on a card. Your agents open in a list with a search, and each press assigns
one or takes it off. The numbers say who comes first: the second starts when the first is
done. Nothing starts yet.

**Start** is below the list and on the card. It begins with whoever did not get to the end
last time, and says whom it starts. It says how much the card may spend, and is the
only thing there that costs money.

An agent can also be dragged from the top of the board onto a card. A press on it there
shows only its cards.

In the open card, the menu beside an agent says when it starts:

- **in turn**, after the ones before it. They wait while the card waits for you;
- **together** with the ones before it;
- **only when asked**, by you or by another agent.

It also has **Take off this card**. An agent that is at work has to be stopped first.

## Limits

A new card may spend $2 in 8 turns. **Change limits** in the open card changes that, for
all its agents together:

| Limit | Starts as | Meaning |
| --- | --- | --- |
| Can read, Can edit, Full access | Can edit | the most that any of them may do here. The settings of the agent can only make it less |
| Stop at | $2 | the money for the whole card |
| Turns | 8 | how many times an agent may start, whoever asked. The most is 100 |
| They may ask each other | yes | an agent may start another one of this card. Each time is a turn |

What the three kinds of access mean is in [running agents](running-agents.md#how-much-it-may-do).
A new machine only allows reading. If you start more than the machine allows, prosa says what
to run there to change that.

Full access is for the work that you start with it, with **Save and start**. When nobody
works any more, the card is back at Can edit, also when an agent stopped to ask you
something.

The spending is counted a few seconds behind the agent, so a card can end slightly
above its limit.

## Where a card is

There are five columns, the same on every board. While agents work, prosa moves the
card for you.

- **In progress**: an agent is at work.
- **Blocked**: something waits for you. The card says what to do.
- **Done**: the agents are finished and nothing waits for you.

| On the card in Blocked | What happened |
| --- | --- |
| Answer Mason | an agent has a question |
| Allow a command | an agent wants a permission |
| Help Mason | an agent cannot go on and said why. Your answer starts it again |
| See what failed | an agent failed, was cut off, or waited 12 hours for its machine |
| Raise the limit | the money or the turns are used up |
| Review 3 files | everybody is done and there are changes to [decide about](#review-the-changes) |

It opens the card, with what to do on top. **Leave it for now** puts the card back in To do.

The same things are under **need you** at the top of every page, the oldest first.

A machine can leave in the middle of a start. Then the card says that the agent may
have started there, and prosa does not send it again. If the machine comes back and
has it, the agent goes on. Look there before you ask again.

When you stop the whole card, or one agent on it, before everybody is done:

- Nobody had begun: the card is back where it was.
- Somebody had begun: it goes to **To do**, and whoever waited for their turn does not start.
- There are changes: it goes to Blocked, so that you decide about them. If you discard
  them, it goes to To do.

Your own move wins. A card that you moved stays there, whatever its agents do, until
you start it again or ask an agent on it.

## Talk on a card

You and your agents write on the card, and prosa adds a line for what else happens.

When you answer a question, the card keeps the question and your answer, or that you let
the agent decide. It also keeps why you did not allow something, when you said it. Agents
that come later on the card read all of this.

**Comment** starts nobody, whatever names are in it. To have an agent read it now, send it
with **Ask**. That starts the agent, within the limits of the card. You can ask an agent
that was not on the card, and then it is.

Agents can ask each other when you allowed it, but only the ones on the same card. The
question and the answer are comments, so you can follow along. Two that ask each other
in a circle end when the turns do.

**See its work** in the menu of an agent opens all that it did, step by step. A reply there
may ask for less than the card allows, such as only reading, and never for more.

An agent on Grok Build cannot use the board. It gets the card as text, and its last words
become its comment. So it cannot ask others, make cards or move them.

## Review the changes

In a git project, all agents of a card work in one copy. Those that change files take
turns, and each finds what the ones before it did. Your project stays as it is.

When everybody is done, the card shows all of it, and you decide once:

- **Merge into main**, or whatever branch your project is on. Only that branch: if the
  project is on another one by then, or the changes do not fit, nothing changes and the
  card says why.
- **Keep on a branch** leaves them on a branch in your project.
- **Discard** removes them.

A folder without git has no copy. Agents work right in it, and there is nothing to
decide afterwards.

Work that can go on side by side belongs on two cards, because each has its own copy.

## Cards that agents make

An agent that finds other work can make a card for it. It goes to Backlog and says who
made it. It may say which agent of its card should do it. Nobody works on it until you
start it, and it has limits of its own. From one card, agents can make 10.

## Your agents

**Agents** has all of them, with what each does now. **New agent** begins with an empty
page, or with a builder, a reviewer, a writer or a scout that you change as you like.

| Page of an agent | Has |
| --- | --- |
| Overview | its cards: at work, waiting for you, assigned, and the latest. **Assign a card** gives it one more |
| Instructions | what it does, what it leaves alone and how it ends, with every version |
| Skills | a switch for each. It saves at once |
| Settings | name, face, role, what it runs on, and its access |

The other agents read the role too, to know whom to ask.

A change makes a new version, which says who saved it and from where. A conversation that
has begun keeps the agent and the skills as they were. When you changed an agent, your
next start or question on a card begins a new conversation with the new version. An agent
that is still at work there, or waits for an answer, goes on as it was, also with a
question that you ask it then.

## Skills

A skill has the instructions for one kind of task, such as writing release notes. An agent
reads it when it needs it. It is a folder with a `SKILL.md`, in the open format that Claude
Code and Codex use. Write one under **Agents**, **Skills**, or bring a folder.

If a skill has more than text in it, such as a script, each machine has to allow it first,
and again after each change:

```sh
prosa runner skills allow tide-tables
```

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
| `prosa cards assign <card> <agent>…` | who works on it. Only with `--start` does somebody start |
| `prosa cards comment <card> <text>` | writes on it. `--ask <agent>` starts that agent |
| `prosa cards diff <card>` | what its agents changed |
| `prosa cards keep\|branch\|discard <card>` | merges the changes, keeps them on a branch or discards them |
| `prosa cards stop\|remove <card>` | stops its agents, or removes the card |
| `prosa crew` | your agents, with `show`, `new`, `edit` and `remove` |
| `prosa skills` | your skills, with `show`, `add <folder>` and `remove` |
| `prosa runner skills` | the skills with scripts that this machine allows, with `allow` and `deny` |

For example, Rook builds, Wren looks at it afterwards, and Ines waits until somebody
asks:

```sh
prosa cards add "Show the tide on the first page"
prosa cards assign 12 Rook Wren Ines:asked --limit 3 --start
prosa cards comment 12 "Use meters, please" --ask Rook
prosa cards diff 12
prosa cards keep 12
```

`assign` takes the limits as `--limit`, `--turns`, `--freedom`, `--asking` and
`--no-asking`. What you leave out stays as it was. Everybody whom you do not name
leaves the card. Without names, the same agents stay.

A question of an agent is answered with `prosa runs answer`. `prosa cards show` has the
whole command.

## What an agent can never do on a board

- Change an agent, a skill, a limit, or who is on a card.
- Edit a description or a comment, or delete anything.
- Answer a question that another agent asks you.
- Merge the changes, keep them on a branch or discard them.
- See another board.
- Write under your name.

What others wrote on a card reaches an agent as something that they said, and changes
none of this. An agent may still believe it, and spend the money of the card on it.

These rules are about the board. With **Full access**, or with a command that you allow, an
agent can do on that machine what you can, and use prosa as you.
