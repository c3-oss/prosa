#!/usr/bin/env bash
# Cards on the organization board. Prints "board: skipped" and exits 0 when you may not write there.
#
#   board.sh can                                  say whether you may write
#   board.sh move <number|url> <column> [agent]   add the card if needed and move it
#   board.sh sync                                 settle the cards of closed work in this repository
set -euo pipefail

skip() {
  echo "board: skipped, $1"
  exit 0
}

repo=$(gh repo view --json nameWithOwner --jq .nameWithOwner)
org=${repo%%/*}
case $org in
  c3-oss) number=2 ;;
  c3-corp) number=1 ;;
  *) skip "$org has no board" ;;
esac

role=$(gh api "user/memberships/orgs/$org" --jq .role 2>/dev/null) || role=none
[ "$role" = admin ] || skip "not an admin of $org"

board_public=$(gh api "orgs/$org/projectsV2/$number" --jq .public 2>/dev/null) ||
  skip "the token cannot read projects, run: gh auth refresh -s project"
if [ "$board_public" = true ] && [ "$(gh repo view --json isPrivate --jq .isPrivate)" = true ]; then
  skip "$repo is private and the board is public"
fi

edit() {
  gh project item-edit "$number" --owner "$org" --url "$1" --field "$2" "$3" "$4" >/dev/null
}

move() {
  local ref=$1 column=$2 agent=${3:-} url priority
  case $ref in
    "https://github.com/$repo/"*) url=$ref ;;
    *[!0-9]* | '') echo "board: $ref is not an issue or pull request of $repo" >&2; exit 2 ;;
    *) url=$(gh api "repos/$repo/issues/$ref" --jq .html_url) ;;
  esac
  gh project item-add "$number" --owner "$org" --url "$url" >/dev/null
  edit "$url" Status --value "$column"
  priority=$(gh api "repos/$repo/issues/${url##*/}" \
    --jq '[.labels[].name | select(startswith("priority:")) | ltrimstr("priority:")][0] // empty')
  if [ -n "$priority" ]; then edit "$url" Priority --value "$priority"; fi
  if [ -n "$agent" ]; then edit "$url" Agent --text "$agent"; fi
  echo "board: ${url##*/} is in $column"
}

# shellcheck disable=SC2016
items='query($org: String!, $number: Int!, $endCursor: String) {
  organization(login: $org) { projectV2(number: $number) {
    items(first: 100, after: $endCursor) {
      pageInfo { hasNextPage endCursor }
      nodes {
        id
        fieldValueByName(name: "Status") { ... on ProjectV2ItemFieldSingleSelectValue { name } }
        content {
          ... on Issue { url state stateReason repository { nameWithOwner } }
          ... on PullRequest { url state repository { nameWithOwner } }
        }
      }
    }
  } }
}'

sync() {
  local id url end
  gh api graphql --paginate -f query="$items" -f org="$org" -F number="$number" --jq "
    .data.organization.projectV2.items.nodes[]
    | select(.content.repository.nameWithOwner == \"$repo\" and .content.state != \"OPEN\")
    | select(.fieldValueByName.name != \"Done\")
    | [.id, .content.url,
       (if .content.state == \"MERGED\" or .content.stateReason == \"COMPLETED\" then \"finished\" else \"archive\" end)]
    | @tsv" |
    while IFS=$'\t' read -r id url end; do
      if [ "$end" = finished ]; then
        edit "$url" Status --value Done
      else
        gh project item-archive "$number" --owner "$org" --id "$id" >/dev/null
      fi
      echo "board: ${url##*/} $end"
    done
}

case ${1:-} in
  can) echo "board: you may write to https://github.com/orgs/$org/projects/$number" ;;
  move) [ $# -ge 3 ] || { sed -n '2,7p' "$0"; exit 2; }; move "$2" "$3" "${4:-}" ;;
  sync) sync ;;
  *) sed -n '2,7p' "$0"; exit 2 ;;
esac
