---
name: project-board
description: "Open, label and update GitHub issues, pull requests and cards on the organization board. Use when the repository has a `.github/board` file and work is asked for, found, started, blocked, handed over, put in review or finished, and before writing any issue or pull request there."
---

# Issues, pull requests and the board

An issue says what is wanted, a pull request says what changed, and the board
named in `.github/board` shows where each stands. Keep the three true while you
work, without asking. People read the board to see what is going on, and
other agents read it to take over.

Run the scripts from inside the repository. `S` stands for the `scripts` folder
of this skill, usually `.agents/skills/project-board/scripts`. For a repository
without `.github/board`, see [Setup](references/setup.md).

## What to do when

| When | Do | Column |
| --- | --- | --- |
| Work is asked for, or you find a bug | Search for a duplicate, open the issue, label it | `Inbox`, or `Ready` when anyone could start |
| You start | `$S/board.sh move 12 "In progress" "Claude Code, fix/login"` | `In progress` |
| You open the pull request | Write `Closes #12` in it and attach the evidence | `In review` |
| A check fails, or the review asks for changes | Comment the reason and go on | `In progress` |
| Only the owner can decide | Ask, as below | `Needs you` |
| You stop before the end | Leave a handoff, as below | Stays |
| The issue closed | `$S/board.sh sync` | `Done` |

Run `$S/board.sh sync` when you begin as well. Small work that a single pull
request explains needs no issue: give the pull request the card.

`board.sh` writes only for an admin of the organization whose token has the
`project` scope. For everybody else it prints `board: skipped`. Go on with the
issue and the pull request then, and leave the board alone.

Move cards with `board.sh`. All agents of an account share one GraphQL quota of
5,000 points an hour. A move takes one point of it, and one field changed with
`gh project item-edit` about 100.

**Merge only when the owner says so explicitly**, in the conversation or in
`AGENTS.md`. A green check or an approval of the plan is not that.

## Labels

Give every issue one type, one priority and at least one scope. A pull request
takes the labels of its issue. `.github/labels.yml` has all of
them, and `$S/labels.sh` creates what is missing.

| Dimension | How many | Labels |
| --- | --- | --- |
| Type | 1 | `bug`, `enhancement`, `documentation`, `question` |
| Priority | 1 | `priority:P0`, `priority:P1`, `priority:P2` |
| Scope | 1 or more | `scope:*` |
| Source | 0 or 1 | `source:audit`, `source:tech-debt`, `source:agent` |
| Notice | While it waits | `needs-human` |

## Writing

- Write in English, short and plain. Say what is different for whoever uses it.
- Open with `> **One sentence.**` that stands on its own.
- Keep the headings of the template, all of them and in its order. One with
  nothing to say gets one line with the reason, such as "No screen changed."
- Use a table for facts side by side, a list for steps, `<details>` for what
  only the reviewer needs. No emoji.
- Check the body before you send it: `$S/check-body.sh pr body.md`.
- Keep keys, private names and data of real people out of texts and prints.

### Issues

One problem each. `bug`, `feature` and `epic` in `.github/ISSUE_TEMPLATE/` have
the headings. `Done when` is a list of things that somebody can check.

```sh
gh issue create --title "Logout reads the body before the session" \
  --body-file body.md --type Bug --label bug,priority:P1,scope:panel
```

An epic holds the steps of a large piece of work. Each step is an issue of its
own with `--parent <epic>`, and `--blocked-by <issue>` when it waits.

### Pull requests

The title is `type(scope): subject`. The headings are always **Evidence**,
**Why**, **What changed**, **Checked** and **Review notes**.

**Evidence** proves the change. When a screen changed, show it before and after,
with made-up data. Wide prints go in rows, prints of a phone side by side. Add a
short video when the change moves. Everything else gets numbers before and
after, or the output of a terminal.

```markdown
| | |
| --- | --- |
| **Before** | ![Bar with a Settings link](./before.png) |
| **After** | ![Bar with the avatar](./after.png) |
```

`--attach` uploads the files that the body names. Commit no print that only the
pull request needs.

Tick in **Checked** only what ran on this branch, with its command. What nobody
has seen stays there without a tick.

```sh
gh pr create --title "fix(panel): check the session before the body" \
  --body-file body.md --label bug,priority:P1,scope:panel \
  --attach ./before.png --attach ./after.png
```

## Ask the owner

Comment one question with the options and the one you recommend. Add
`needs-human` and move the card to `Needs you`. Take up other work meanwhile.
After the answer, remove the label and move the card back.

## Handoff

Whoever comes next starts from the last handoff comment, without the
conversation before it. Write one when you stop, change sessions or pass work on:

```markdown
### Handoff

**Where it stands, in one sentence.**

| | |
| --- | --- |
| **Next action** | The first thing to do |
| **Start at** | Files or links |
| **Branch** | Its name and whether it is pushed |
| **Decided** | What holds, and who decided it |
| **Open question** | What nobody has answered, or "None" |
| **Watch out** | What already failed or costs time |
```

## Triage

To go through a whole repository at once, follow [Triage](references/triage.md).
The `project-manager` subagent does that.
