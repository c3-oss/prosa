#!/usr/bin/env bash
# Cards on the organization board. Prints "board: skipped" and exits 0 when you may not write there.
#
#   board.sh can                                  say whether you may write
#   board.sh move <number|url> <column> [agent]   add the card if needed and move it
#   board.sh sync                                 settle the cards of closed work in this repository
set -euo pipefail

usage() { sed -n '4,6p' "$0"; exit 2; }
fail() { echo "board: $1" >&2; exit "${2:-1}"; }
skip() { echo "board: skipped, $1"; exit 0; }
api() { gh api -H "X-GitHub-Api-Version: 2026-03-10" "$@"; }

case ${1:-} in
  can | sync) ;;
  move) [ $# -ge 3 ] || usage ;;
  *) usage ;;
esac

file=$(git rev-parse --show-toplevel)/.github/board
[ -f "$file" ] || skip "this repository has no .github/board"
url=$(tr -d '[:space:]' < "$file")
[[ $url =~ ^https://github\.com/orgs/([A-Za-z0-9-]+)/projects/([0-9]+)$ ]] ||
  fail ".github/board must hold https://github.com/orgs/<org>/projects/<number>"
org=${BASH_REMATCH[1]} project="orgs/${BASH_REMATCH[1]}/projectsV2/${BASH_REMATCH[2]}"

read -r repo private < <(api "repos/{owner}/{repo}" --jq '"\(.full_name) \(.private)"')
[ "${repo%%/*}" = "$org" ] || skip "$repo is outside $org"

role=$(api "user/memberships/orgs/$org" --jq .role 2>/dev/null) || role=none
[ "$role" = admin ] || skip "not an admin of $org"

read -r public board < <(api "$project" --jq '"\(.public) \(.node_id)"' 2>/dev/null) ||
  skip "the token cannot read projects, run: gh auth refresh -s project"
if [ "$public" != false ] && [ "$private" != false ]; then
  skip "$repo is private and the board is public"
fi

# values <column> [priority] [agent]: the body that sets the fields of a card
values() {
  api "$project/fields?per_page=100" | jq -ce --arg column "$1" --arg priority "${2:-}" --arg agent "${3:-}" '
    def field($name): .[] | select(.name == $name);
    def option($name; $value): field($name) | {id, value: (.options[] | select(.name.raw == $value).id)};
    {fields: [
      (option("Status"; $column) // error("no column named \($column)")),
      (if $priority != "" then option("Priority"; $priority) else empty end),
      (if $agent != "" then field("Agent") | {id, value: $agent} else empty end)
    ]}'
}

update() { api -X PATCH "$project/items/$1" --input - --silent <<< "$2"; }

move() {
  local ref=${1##*/} column=$2 agent=${3:-} node priority body item
  case $1 in
    "https://github.com/$repo/"*) ;;
    *[!0-9]* | "") fail "$1 is not an issue or pull request of $repo" 2 ;;
  esac
  read -r node priority < <(api "repos/$repo/issues/$ref" --jq '
    [.node_id, ([.labels[].name | select(startswith("priority:")) | ltrimstr("priority:")][0] // "")] | join(" ")')
  body=$(values "$column" "$priority" "$agent")
  # Returns the existing card when there is one.
  # shellcheck disable=SC2016
  item=$(gh api graphql -f board="$board" -f node="$node" -f query='
    mutation($board: ID!, $node: ID!) {
      addProjectV2ItemById(input: {projectId: $board, contentId: $node}) { item { fullDatabaseId } }
    }' --jq .data.addProjectV2ItemById.item.fullDatabaseId)
  update "$item" "$body"
  echo "board: $ref is in $column"
}

sync() {
  local settled item node ref end
  settled=$(values Done)
  api --paginate -X GET "$project/items" -f q="repo:$repo is:closed -status:Done" -f per_page=100 --jq '
    .[] | [.id, .node_id, .content.number,
      (if .content.pull_request.merged_at or .content.merged_at or .content.state_reason == "completed"
       then "finished" else "archived" end)] | @tsv' |
    while IFS=$'\t' read -r item node ref end; do
      if [ "$end" = finished ]; then
        update "$item" "$settled"
      else
        # shellcheck disable=SC2016
        gh api graphql --silent -f board="$board" -f item="$node" -f query='
          mutation($board: ID!, $item: ID!) {
            archiveProjectV2Item(input: {projectId: $board, itemId: $item}) { item { id } }
          }'
      fi
      echo "board: $ref $end"
    done
}

case $1 in
  can) echo "board: you may write to $url" ;;
  move) move "$2" "$3" "${4:-}" ;;
  sync) sync ;;
esac
