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

api() { gh api -H "X-GitHub-Api-Version: 2026-03-10" "$@"; }

read -r repo private < <(api "repos/{owner}/{repo}" --jq '"\(.full_name) \(.private)"')
org=${repo%%/*}
case $org in
  c3-oss) number=2 ;;
  c3-corp) number=1 ;;
  *) skip "$org has no board" ;;
esac
project="orgs/$org/projectsV2/$number"

role=$(api "user/memberships/orgs/$org" --jq .role 2>/dev/null) || role=none
[ "$role" = admin ] || skip "not an admin of $org"

board=$(api "$project" --jq '"\(.public) \(.node_id)"' 2>/dev/null) ||
  skip "the token cannot read projects, run: gh auth refresh -s project"
if [ "${board% *}" = true ] && [ "$private" = true ]; then
  skip "$repo is private and the board is public"
fi

# update <item id> <column> [priority] [agent]
update() {
  api "$project/fields?per_page=100" | jq -c --arg column "$2" --arg priority "${3:-}" --arg agent "${4:-}" '
    def field($name): .[] | select(.name == $name);
    def option($name; $value): field($name) | {id, value: (.options[] | select(.name.raw == $value).id)};
    {fields: [
      (option("Status"; $column) // error("no column named \($column)")),
      (if $priority != "" then option("Priority"; $priority) else empty end),
      (if $agent != "" then field("Agent") | {id, value: $agent} else empty end)
    ]}' | api -X PATCH "$project/items/$1" --input - --silent
}

move() {
  local ref=${1##*/} column=$2 agent=${3:-} node priority item
  case $1 in
    "https://github.com/$repo/"* | [0-9]*) ;;
    *) echo "board: $1 is not an issue or pull request of $repo" >&2; exit 2 ;;
  esac
  read -r node priority < <(api "repos/$repo/issues/$ref" --jq '
    [.node_id, ([.labels[].name | select(startswith("priority:")) | ltrimstr("priority:")][0] // "")] | join(" ")')
  # Returns the existing card when there is one.
  # shellcheck disable=SC2016
  item=$(gh api graphql -f board="${board#* }" -f node="$node" -f query='
    mutation($board: ID!, $node: ID!) {
      addProjectV2ItemById(input: {projectId: $board, contentId: $node}) { item { fullDatabaseId } }
    }' --jq .data.addProjectV2ItemById.item.fullDatabaseId)
  update "$item" "$column" "$priority" "$agent"
  echo "board: $ref is in $column"
}

sync() {
  local item node ref end
  api --paginate -X GET "$project/items" -f q="repo:$repo is:closed -status:Done" -f per_page=100 --jq '
    .[] | [.id, .node_id, .content.number,
      (if .content.pull_request.merged_at or .content.merged_at or .content.state_reason == "completed"
       then "finished" else "archived" end)] | @tsv' |
    while IFS=$'\t' read -r item node ref end; do
      if [ "$end" = finished ]; then
        update "$item" Done
      else
        gh project item-archive "$number" --owner "$org" --id "$node" >/dev/null
      fi
      echo "board: $ref $end"
    done
}

case ${1:-} in
  can) echo "board: you may write to https://github.com/orgs/$org/projects/$number" ;;
  move) [ $# -ge 3 ] || { sed -n '4,6p' "$0"; exit 2; }; move "$2" "$3" "${4:-}" ;;
  sync) sync ;;
  *) sed -n '4,6p' "$0"; exit 2 ;;
esac
