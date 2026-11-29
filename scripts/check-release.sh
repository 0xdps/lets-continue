#!/usr/bin/env bash
# Checks a release tag before it is pushed. The release workflows run it again first thing.
#
#   scripts/check-release.sh va-0.2.0     a helper (agent) release
#   scripts/check-release.sh vx-0.3.0     an extension release
#
# Tags are va-X.Y.Z (agent) and vx-X.Y.Z (extension), with plain numbers: no suffixes. Run it on the
# commit you are about to tag. It changes nothing.
set -euo pipefail

tag="${1:?usage: check-release.sh <va-X.Y.Z | vx-X.Y.Z>}"
cd "$(dirname "$0")/.."

fail() { echo "not ready: $*" >&2; exit 1; }
sort_versions() { sort -t. -k1,1n -k2,2n -k3,3n; }
# The newest version tagged <prefix>-X.Y.Z (prefix va or vx), without the prefix. A second argument
# leaves that version out.
latest_tag() { git tag -l "$1-*" | sed "s|^$1-||" | { grep -E '^[0-9]+\.[0-9]+\.[0-9]+$' || true; } | { grep -vx "${2:-^$}" || true; } | sort_versions | tail -1; }

if ! [[ "$tag" =~ ^(va|vx)-([0-9]+\.[0-9]+\.[0-9]+)$ ]]; then
  fail "'${tag}' is not va-X.Y.Z (agent) or vx-X.Y.Z (extension): three plain numbers, no suffix"
fi
prefix="${BASH_REMATCH[1]}"
version="${BASH_REMATCH[2]}"
case "$prefix" in va) component=agent ;; vx) component=extension ;; esac

# A release moves forward: never a tag that is somewhere else already, and never a version at or
# below the newest other one. (When the workflow runs, the tag exists and is this commit.)
if git rev-parse --quiet --verify "refs/tags/${tag}" >/dev/null \
  && [ "$(git rev-parse "refs/tags/${tag}^{commit}")" != "$(git rev-parse HEAD)" ]; then
  fail "${tag} already exists on another commit"
fi
newest="$(latest_tag "$prefix" "$version")"
if [ -n "$newest" ] && [ "$(printf '%s\n%s\n' "$newest" "$version" | sort_versions | tail -1)" = "$newest" ]; then
  fail "${version} is not newer than the latest ${component} release, ${newest}"
fi

case "$component" in
  agent)
    have="$(tr -d '[:space:]' < agent/VERSION)"
    [ "$have" = "$version" ] || fail "agent/VERSION is ${have}, the tag says ${version}"
    scripts/changelog-section.sh agent/CHANGELOG.md "$version" >/dev/null
    # Users can install this helper only from an extension that speaks its letscontinue api version.
    this_api="$(sed -n 's/^const apiVersion = \([0-9]*\)$/\1/p' agent/cmd/letscontinue/apicmd.go)"
    ext="$(latest_tag vx)"
    if [ -n "$ext" ]; then
      ext_api="$(git show "vx-${ext}:extension/src/compat.ts" 2>/dev/null | sed -n 's/^export const API_VERSION = \([0-9]*\);$/\1/p')"
      if [ -n "$ext_api" ] && [ "$ext_api" != "$this_api" ]; then
        echo "warning: this helper speaks letscontinue api ${this_api}, the newest extension (${ext}) ${ext_api}. Until an extension with API_VERSION = ${this_api} is out, nobody can install this helper." >&2
      fi
    fi
    echo "agent ${version}: ready"
    ;;
  extension)
    have="$(node -p "require('./extension/package.json').version")"
    [ "$have" = "$version" ] || fail "extension/package.json is ${have}, the tag says ${version}"
    scripts/changelog-section.sh extension/CHANGELOG.md "$version" >/dev/null

    # The extension installs the newest helper release, so one that speaks its letscontinue api version, and
    # is at least MIN_HELPER_VERSION, must already be out.
    api="$(sed -n 's/^export const API_VERSION = \([0-9]*\);$/\1/p' extension/src/compat.ts)"
    min="$(sed -n 's/^export const MIN_HELPER_VERSION = "\(.*\)";$/\1/p' extension/src/compat.ts)"
    latest="$(latest_tag va)"
    [ -n "$latest" ] || fail "no helper has been released yet. Release the agent first (va-X.Y.Z)."
    # The command was lc before helper 0.2.0, so older tags keep it in agent/cmd/lc.
    agent_api="$( { git show "va-${latest}:agent/cmd/letscontinue/apicmd.go" 2>/dev/null || git show "va-${latest}:agent/cmd/lc/apicmd.go"; } | sed -n 's/^const apiVersion = \([0-9]*\)$/\1/p')"
    [ "$agent_api" = "$api" ] || fail "the newest helper (agent ${latest}) speaks letscontinue api ${agent_api:-?}, this extension ${api}. Release a matching helper first."
    [ "$(printf '%s\n%s\n' "$min" "$latest" | sort_versions | head -1)" = "$min" ] \
      || fail "MIN_HELPER_VERSION is ${min}, but the newest helper release is ${latest}"
    grep -q 'HELPER_RELEASE_KEY = `-----BEGIN PUBLIC KEY-----' extension/src/releaseKey.ts \
      || fail "extension/src/releaseKey.ts has no release key: run scripts/new-signing-key.mjs"
    echo "extension ${version}: ready (works with helper ${min} and later; the newest is ${latest})"
    ;;
esac
