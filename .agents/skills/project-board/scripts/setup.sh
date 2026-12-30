#!/usr/bin/env bash
# Write the files that GitHub and the agents read from the repository itself. Keeps an existing labels.yml.
#
#   setup.sh <board url> <check command>
set -euo pipefail
[ $# -eq 2 ] || { sed -n '4p' "$0"; exit 2; }
url=$1 check=$2
[[ $url =~ ^https://github\.com/orgs/([A-Za-z0-9-]+)/projects/([0-9]+)$ ]] ||
  { echo "setup: the board is https://github.com/orgs/<org>/projects/<number>" >&2; exit 2; }
project=${BASH_REMATCH[1]}/${BASH_REMATCH[2]}
assets=$(cd "$(dirname "$0")/../assets" && pwd)
cd "$(git rev-parse --show-toplevel)"

mkdir -p .github/ISSUE_TEMPLATE .claude/agents .codex/agents
echo "$url" > .github/board
template=$(< "$assets/pull_request_template.md.tmpl")
printf '%s\n' "${template%%@@CHECK@@*}$check${template#*@@CHECK@@}" > .github/pull_request_template.md
for form in "$assets"/ISSUE_TEMPLATE/*.yml; do
  sed "s|@@PROJECT@@|$project|" "$form" > ".github/ISSUE_TEMPLATE/${form##*/}"
done
[ -f .github/labels.yml ] || cp "$assets/labels.yml" .github/labels.yml
cp "$assets/agents/project-manager.md" .claude/agents/
cp "$assets/agents/project-manager.toml" .codex/agents/
echo "setup: done. Add the scopes of this repository to .github/labels.yml, then run labels.sh"
