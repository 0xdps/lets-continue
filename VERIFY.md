# Verify your helper

LetsContinue's helper, `letscontinue`, does all the work: reading chats, encrypting them, syncing. The extension doesn't contain it. When you set LetsContinue up, the extension downloads the helper from this repository's [releases](https://github.com/0xdps/lets-continue/releases) and installs it as `~/.lc/bin/letscontinue`. This page shows how that download is protected, and how to confirm that the helper on your computer was built from the source here, with nothing added.

## What the extension checks before running a helper

Each helper release has a manifest, `lc-release.json`, listing the version and the SHA-256 of the helper for each kind of Mac, and a signature of it, `lc-release.json.sig`. The extension carries the public key ([`extension/src/releaseKey.ts`](extension/src/releaseKey.ts)) and:

1. downloads the manifest and its signature, and stops unless the signature is valid for that key;
2. downloads the helper for your Mac, and stops unless its SHA-256 and size match the manifest;
3. only then runs it, to install itself into `~/.lc/bin`.

The code is in [`extension/src/helper.ts`](extension/src/helper.ts). Updates go through the same steps, and only when you choose **Update**.

## Rebuild and compare

The signature shows a helper was published by LetsContinue. Rebuilding shows what it contains. The build is reproducible: [`agent/scripts/build-lc.sh`](agent/scripts/build-lc.sh) uses a pinned Go toolchain and flags that leave out anything machine-specific (paths, build ids, timestamps), so the same source and version give the same bytes everywhere.

### Automatic

You need `git` and [Go](https://go.dev/dl/). The pinned toolchain is downloaded automatically.

```bash
git clone https://github.com/0xdps/lets-continue.git
cd lets-continue
./verify.sh
```

`verify.sh` finds the installed helper, reads its version from `~/.lc/bin/VERSION` (it never runs the helper), checks out the matching `va-…` tag, rebuilds the helper and compares the two:

```
Installed: ~/.lc/bin/letscontinue
Helper:    0.2.0 (arm64)
Building from tag va-0.2.0...
Installed  7b3b70d1cf9a4ad4ea3076dfa9b2985fa0ffbf4ecf93b837661a2f3ea9fa94b4
Rebuilt    7b3b70d1cf9a4ad4ea3076dfa9b2985fa0ffbf4ecf93b837661a2f3ea9fa94b4
Match: your helper was built from this source.
```

### By hand

1. The helper is `~/.lc/bin/letscontinue`. Its version is in `~/.lc/bin/VERSION`. (Don't run the helper to ask it: it's the thing you are checking.) `file ~/.lc/bin/letscontinue` says whether it is for `arm64` (Apple silicon) or `x86_64` (Intel).
2. Check out that version and build it:
   ```bash
   git checkout va-0.2.0
   agent/scripts/build-lc.sh arm64 0.2.0 /tmp/letscontinue   # amd64 on an Intel Mac
   ```
3. Compare the two files:
   ```bash
   shasum -a 256 ~/.lc/bin/letscontinue /tmp/letscontinue
   ```
   The two hashes must be equal. They also match the checksums in that version's release notes.

   If a future release is signed with a distribution certificate, the files differ only in the signature. Then check that the installed signature is intact *first*, and compare without signatures:
   ```bash
   codesign --verify --strict ~/.lc/bin/letscontinue      # must succeed
   cp ~/.lc/bin/letscontinue /tmp/letscontinue-installed
   codesign --remove-signature /tmp/letscontinue-installed /tmp/letscontinue
   shasum -a 256 /tmp/letscontinue-installed /tmp/letscontinue
   ```
   The order matters: removing a signature cuts the file short, so on its own it could hide bytes added to the end.

## The extension itself

The extension's code is plain JavaScript in its installed folder (`dist/`), compiled from [`extension/src`](extension/src). You can read it there directly. It runs the helper and shows its results. Its only network requests go to GitHub, to download the helper and check for helper updates.

## Versions and tags

The helper (`agent/`) and the extension (`extension/`) are released separately and tagged separately:

- `va-X.Y.Z` is a helper release (`va` for version of the agent): the helpers, `lc-release.json` and its signature, and checksums. The newest one is this repository's "latest" release, which is where the extension downloads from. [`agent/CHANGELOG.md`](agent/CHANGELOG.md) says what changed.
- `vx-X.Y.Z` is the source of an extension release (`vx` for version of the extension), published to the VS Code Marketplace and Open VSX. [`extension/CHANGELOG.md`](extension/CHANGELOG.md) says what changed.
