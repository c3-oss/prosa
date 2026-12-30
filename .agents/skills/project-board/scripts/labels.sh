#!/usr/bin/env bash
# Create or update the labels of .github/labels.yml. Labels that are not in the file stay as they are.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"

awk -F': ' '
  /^- name: /        { name = substr($0, 9) }
  /^  color: /       { color = $2; gsub(/"/, "", color) }
  /^  description: / { print name "\t" color "\t" substr($0, 16) }
' .github/labels.yml |
  while IFS=$'\t' read -r name color description; do
    gh label create "$name" --color "$color" --description "$description" --force
  done
