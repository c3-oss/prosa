# Reviewing a prosa change

Keep the working tree and user data unchanged. Use the assigned files or
range. Otherwise review the relevant branch changes from the merge base
with master, including staged, unstaged and untracked files. From the repo
root, use the paths in the role to narrow these commands.

```sh
git diff "$(git merge-base master HEAD)" --
git ls-files --others --exclude-standard
```

If master is unavailable, use the target branch or origin/master. State the
actual scope if history is missing. Inspect surrounding code, callers and
tests. Apply the MVP boundaries in `INTENT.md` and the relevant skill's
contracts. Leave edits and test additions to the caller.

Report findings by severity, with `path:line`, confidence, the triggering
case, evidence, impact and a minimal fix. Use the role's blocker and major
criteria. Classify lower-impact defects as minor. Separate open questions
from demonstrated failures and omit style preferences.

Give a NO-GO verdict for any blocker, otherwise GO for the scope checked.
State when there are no findings. List unverified checks and why they were
skipped. If nothing could be reviewed, report INCOMPLETE.
