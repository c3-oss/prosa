#!/usr/bin/env bash
# Check that a body opens with its sentence and has the fixed headings, in order.
#
#   check-body.sh pr|bug|feature|epic <file>
set -euo pipefail
[ $# -eq 2 ] || { sed -n '4p' "$0"; exit 2; }
kind=$1 body=$2
root=$(git -C "$(dirname "$0")" rev-parse --show-toplevel)

headings() { awk '/^```/ { code = !code } !code && /^### / { print substr($0, 5) }' "$1"; }

if [ "$kind" = pr ]; then
  want=$(headings "$root/.github/pull_request_template.md")
else
  want=$(sed -n 's/^      label: //p' "$root/.github/ISSUE_TEMPLATE/$kind.yml" | grep -vx Summary)
fi

if ! diff <(echo "$want") <(headings "$body"); then
  echo "check-body: the headings differ from the $kind template (< template, > body)" >&2
  exit 1
fi
if ! awk 'NF && !/^<!--/ { exit !/^> / }' "$body"; then
  echo "check-body: open with '> **One sentence.**'" >&2
  exit 1
fi
if grep -nE '<!--|What it does now|#000' "$body"; then
  echo "check-body: text of the template is still there" >&2
  exit 1
fi
echo "check-body: ok"
