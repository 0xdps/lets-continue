#!/usr/bin/env bash
# Checks that the lc helper inside your installed LetsContinue extension was built from this source.
# See VERIFY.md. Needs git and Go; reads your extension, changes nothing outside a temp folder.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
installed=""
for root in "$HOME/.cursor/extensions" "$HOME/.vscode/extensions" "$HOME/.vscode-insiders/extensions"; do
  for candidate in "$root"/letscontinue.letscontinue-*/bin/darwin-*/lc; do
    [ -f "$candidate" ] || continue
    if [ -z "$installed" ] || [ "$candidate" -nt "$installed" ]; then installed="$candidate"; fi
  done
done
if [ -z "$installed" ]; then
  echo "LetsContinue isn't installed in Cursor, VS Code or VS Code Insiders." >&2
  exit 1
fi

# The version comes from the extension's folder name. The helper itself is never run: it's what is
# being checked.
version="$(basename "$(dirname "$(dirname "$(dirname "$installed")")")")"
version="${version#letscontinue.letscontinue-}"
version="${version%-darwin-*}"
case "$installed" in
  */darwin-arm64/lc) arch=arm64 ;;
  */darwin-x64/lc) arch=amd64 ;;
  *) echo "Unexpected helper path: $installed" >&2; exit 1 ;;
esac
echo "Installed: ${installed/#$HOME/~}"
echo "Version:   $version ($arch)"

git -C "$here" fetch --quiet --tags origin 2>/dev/null || true
if ! git -C "$here" rev-parse --quiet --verify "refs/tags/v$version" >/dev/null; then
  echo "This repository has no release v$version, so that helper can't be checked against it." >&2
  echo "Every published LetsContinue version has a matching tag here; if yours doesn't, please report it: see SECURITY.md." >&2
  exit 1
fi

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
echo "Building from tag v$version..."
git -C "$here" worktree add --detach --quiet "$work/src" "v$version"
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
