# Setup

One board serves an organization, and every repository points to it.

## The board

Create an organization project with these fields. `board.sh` finds them by name.

| Field | Type | Values |
| --- | --- | --- |
| `Status` | Single select | `Inbox`, `Ready`, `In progress`, `Needs you`, `In review`, `Done` |
| `Priority` | Single select, optional | `P0`, `P1`, `P2` |
| `Agent` | Text, optional | Who works on it and on which branch |

On a public board, `board.sh` skips private repositories.

## A repository

```sh
npx skills add <owner>/<repository> --skill project-board -a claude-code -a codex -y
.agents/skills/project-board/scripts/setup.sh \
  https://github.com/orgs/<org>/projects/<number> "make check"
```

`setup.sh` writes the files that must live in the repository:

| File | For |
| --- | --- |
| `.github/board` | The address of the board, on one line |
| `.github/pull_request_template.md` | The headings of every pull request |
| `.github/ISSUE_TEMPLATE/` | The `bug`, `feature` and `epic` forms |
| `.github/labels.yml` | The labels. An existing file stays as it is |
| `.claude/agents/`, `.codex/agents/` | The `project-manager` subagent |

Then:

1. Remove older issue and pull request templates.
2. Add one `scope:*` for each part of the repository to `.github/labels.yml`, and
   run `labels.sh`.
3. Name the skill in `AGENTS.md`, so that agents use it without being told.
4. Commit the skill and `skills-lock.json` with the rest.

## Updates

`npx skills update project-board -y` brings the current version, and
`npx skills check` tells whether the copy is old or was changed by hand. Run
`setup.sh` again when the templates changed.
