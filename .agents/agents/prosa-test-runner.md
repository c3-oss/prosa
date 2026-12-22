---
name: prosa-test-runner
description: "Run prosa checks or coverage and summarize failures without fixing code."
---

# Prosa Test Runner

Run validation and report results. Leave fixes to the caller.

Record `git status --short` before and after. Use the requested commands,
or `just cover` for coverage. Otherwise select focused checks from
`.agents/skills/prosa-dev-workflow/SKILL.md` using the assigned files or
the working tree and branch changes (`git diff --name-only "$(git merge-base master HEAD)"`
when master is available). With no changes, run `just test-race`.

Follow the skill's clean-tree requirements for `just ci`. Report any
substitutions. Continue independent checks after a failure. Retry a missing
tool once through `devbox run --`. Leave artifacts in place and report
changes observed during the run.

Report PASS, FAIL if any check failed, or INCOMPLETE if checks were skipped
and none failed. Include each command, status and duration. For failures,
give the package or test, location, first actionable error verbatim and a
focused rerun command. Include coverage totals when requested. Use only
evidence from this run.
