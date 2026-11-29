#!/usr/bin/env bash
# Checks a release tag before it is pushed. The release workflows run it again first thing.
#
#   scripts/check-release.sh agent/v0.2.0
#   scripts/check-release.sh extension/v0.3.0
#
# Run it on the commit you are about to tag. It changes nothing.
set -euo pipefail

tag="${1:?usage: check-release.sh <agent/vX.Y.Z | extension/vX.Y.Z>}"
cd "$(dirname "$0")/.."

fail() { echo "not ready: $*" >&2; exit 1; }
sort_versions() { sort -t. -k1,1n -k2,2n -k3,3n; }
# The newest non-pre-release version tagged <component>/vX.Y.Z, without the prefix.
latest_tag() { git tag -l "$1/v*" | sed "s|^$1/v||" | { grep -v -- - || true; } | sort_versions | tail -1; }

if ! [[ "$tag" =~ ^(agent|extension)/v([0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?)$ ]]; then
  fail "'${tag}' is not agent/vX.Y.Z or extension/vX.Y.Z"
fi
component="${BASH_REMATCH[1]}"
version="${BASH_REMATCH[2]}"

case "$component" in
  agent)
    have="$(tr -d '[:space:]' < agent/VERSION)"
    [ "$have" = "$version" ] || fail "agent/VERSION is ${have}, the tag says ${version}"
    scripts/changelog-section.sh agent/CHANGELOG.md "$version" >/dev/null
    # Users can install this helper only from an extension that speaks its lc api version.
    this_api="$(sed -n 's/^const apiVersion = \([0-9]*\)$/\1/p' agent/cmd/lc/apicmd.go)"
    ext="$(latest_tag extension)"
    if [ -n "$ext" ]; then
      ext_api="$(git show "extension/v${ext}:extension/src/compat.ts" 2>/dev/null | sed -n 's/^export const API_VERSION = \([0-9]*\);$/\1/p')"
      if [ -n "$ext_api" ] && [ "$ext_api" != "$this_api" ]; then
        echo "warning: this helper speaks lc api ${this_api}, the newest extension (${ext}) ${ext_api}. Until an extension with API_VERSION = ${this_api} is out, nobody can install this helper." >&2
      fi
    fi
    echo "agent ${version}: ready"
    ;;
  extension)
    have="$(node -p "require('./extension/package.json').version")"
    [ "$have" = "$version" ] || fail "extension/package.json is ${have}, the tag says ${version}"
    scripts/changelog-section.sh extension/CHANGELOG.md "$version" >/dev/null

    # The extension installs the newest helper release, so one that speaks its lc api version, and
    # is at least MIN_HELPER_VERSION, must already be out.
    api="$(sed -n 's/^export const API_VERSION = \([0-9]*\);$/\1/p' extension/src/compat.ts)"
    min="$(sed -n 's/^export const MIN_HELPER_VERSION = "\(.*\)";$/\1/p' extension/src/compat.ts)"
    latest="$(latest_tag agent)"
    [ -n "$latest" ] || fail "no helper has been released yet. Release the agent first (agent/vX.Y.Z)."
    agent_api="$(git show "agent/v${latest}:agent/cmd/lc/apicmd.go" | sed -n 's/^const apiVersion = \([0-9]*\)$/\1/p')"
    [ "$agent_api" = "$api" ] || fail "the newest helper (agent ${latest}) speaks lc api ${agent_api:-?}, this extension ${api}. Release a matching helper first."
    [ "$(printf '%s\n%s\n' "$min" "$latest" | sort_versions | head -1)" = "$min" ] \
      || fail "MIN_HELPER_VERSION is ${min}, but the newest helper release is ${latest}"
    grep -q 'HELPER_RELEASE_KEY = `-----BEGIN PUBLIC KEY-----' extension/src/releaseKey.ts \
      || fail "extension/src/releaseKey.ts has no release key: run scripts/new-signing-key.mjs"
    echo "extension ${version}: ready (works with helper ${min} and later; the newest is ${latest})"
    ;;
esac
