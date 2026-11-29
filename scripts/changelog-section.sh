#!/usr/bin/env bash
# Prints the changelog entry for one version: the lines under "## <version>" up to the next "## ".
#
#   scripts/changelog-section.sh extension/CHANGELOG.md 0.2.0
#
# Fails if the entry is missing or empty, so a release can't go out without release notes.
set -euo pipefail

file="${1:?usage: changelog-section.sh <changelog-file> <version>}"
version="${2:?version, for example 0.2.0}"

body="$(awk -v v="$version" '
  /^## / {
    if (on) exit
    h = $0; sub(/^## +\[?/, "", h); sub(/\]?([ ].*)?$/, "", h)
    if (h == v) { on = 1; next }
  }
  on { print }
' "$file")"

if [ -z "$(printf '%s' "$body" | tr -d '[:space:]')" ]; then
  echo "${file} has no entry for ${version}: add a \"## ${version}\" section with what changed." >&2
  exit 1
fi
printf '%s\n' "$body" | sed -e :a -e '/^[[:space:]]*$/{$d;N;ba' -e '}' | sed '/./,$!d'
