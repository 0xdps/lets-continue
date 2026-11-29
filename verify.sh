#!/usr/bin/env bash
# Checks that the LetsContinue helper installed on this Mac (~/.lc/bin/letscontinue) was built from
# this source. See VERIFY.md. Needs git and Go; reads the helper, changes nothing outside a temp folder.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
lc_home="${LC_HOME:-$HOME/.lc}"
installed="$lc_home/bin/letscontinue"
# Helpers before 0.2.0 were installed as lc.
[ -f "$installed" ] || [ ! -f "$lc_home/bin/lc" ] || installed="$lc_home/bin/lc"
if [ ! -f "$installed" ]; then
  echo "The LetsContinue helper isn't installed (no ${installed/#$HOME/~}). Set up LetsContinue in Cursor or VS Code first." >&2
  exit 1
fi

# The helper is never run: it's what is being checked. Setting up writes its version next to it
# (VERSION); if that were wrong, the rebuild below would simply differ.
version_file="$lc_home/bin/VERSION"
if [ ! -f "$version_file" ]; then
  echo "${version_file/#$HOME/~} is missing, so the helper can't be matched to a release. Update the helper and try again." >&2
  exit 1
fi
version="$(tr -d '[:space:]' < "$version_file")"
case "$(file -b "$installed")" in
  *arm64*) arch=arm64 ;;
  *x86_64*) arch=amd64 ;;
  *) echo "${installed/#$HOME/~} is not a Mac helper binary." >&2; exit 1 ;;
esac
tag="va-$version"
echo "Installed: ${installed/#$HOME/~}"
echo "Helper:    $version ($arch)"

git -C "$here" fetch --quiet --tags origin 2>/dev/null || true
if ! git -C "$here" rev-parse --quiet --verify "refs/tags/$tag" >/dev/null; then
  echo "This repository has no release $tag, so that helper can't be checked against it." >&2
  echo "Every published helper has a matching tag here; if yours doesn't, please report it: see SECURITY.md." >&2
  exit 1
fi

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
echo "Building from tag $tag..."
git -C "$here" worktree add --detach --quiet "$work/src" "$tag"
trap 'git -C "$here" worktree remove --force "$work/src" >/dev/null 2>&1 || true; rm -rf "$work"' EXIT
"$work/src/agent/scripts/build-lc.sh" "$arch" "$version" "$work/rebuilt"

sha() { shasum -a 256 "$1" | awk '{print $1}'; }
a="$(sha "$installed")"
b="$(sha "$work/rebuilt")"
echo "Installed  $a"
echo "Rebuilt    $b"
if [ "$a" = "$b" ]; then
  echo "Match: your helper was built from this source."
  exit 0
fi

# A helper signed for distribution (Developer ID) differs only in its signature. Accept that only
# if the installed signature is intact, and the code without signatures is identical. Removing a
# signature truncates the file, so the integrity check must come first or appended bytes would hide.
if codesign --verify --strict "$installed" 2>/dev/null; then
  cp "$installed" "$work/installed"
  codesign --remove-signature "$work/installed" "$work/rebuilt"
  if [ "$(sha "$work/installed")" = "$(sha "$work/rebuilt")" ]; then
    signer="$(codesign -dv "$installed" 2>&1 | awk -F= '/^Authority=/{print $2; exit}')"
    echo "Match: identical to this source apart from its code signature${signer:+ ($signer)}."
    exit 0
  fi
fi
echo "MISMATCH: your helper is not the one this source builds. Please report it: see SECURITY.md." >&2
exit 1
