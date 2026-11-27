# Verify the helper in your extension

The LetsContinue extension ships a helper program, `lc`, that does all the work: reading chats, encrypting them, syncing. This page shows how to confirm that the `lc` inside your installed extension was built from the source in this repository, with nothing added.

It works because the build is reproducible: [`agent/scripts/build-lc.sh`](agent/scripts/build-lc.sh) uses a pinned Go toolchain and flags that leave out anything machine-specific (paths, build ids, timestamps), so the same source and version give the same bytes everywhere.

## Automatic

You need `git` and [Go](https://go.dev/dl/). The pinned toolchain is downloaded automatically.

```bash
git clone https://github.com/0xdps/lets-continue.git
cd lets-continue
./verify.sh
```

`verify.sh` finds LetsContinue in Cursor, VS Code or VS Code Insiders, takes the version from its folder name (it never runs the helper), checks out the matching tag, rebuilds `lc` and compares the two:

```
Installed: ~/.cursor/extensions/letscontinue.letscontinue-0.1.0-darwin-arm64/bin/darwin-arm64/lc
Version:   0.1.0 (arm64)
Building from tag v0.1.0...
Installed  747e32b3aee019d3c3a68cd31be8f1a22b0ed5696f6da239bb819f8672c5c4c5
Rebuilt    747e32b3aee019d3c3a68cd31be8f1a22b0ed5696f6da239bb819f8672c5c4c5
Match: your helper was built from this source.
```

## By hand

1. Find the helper. Extensions live in `~/.cursor/extensions`, `~/.vscode/extensions` or `~/.vscode-insiders/extensions`, in a folder named `letscontinue.letscontinue-<version>-darwin-<arch>`. The helper is `bin/darwin-<arch>/lc` inside it.
2. Its version is in the folder name: `letscontinue.letscontinue-0.1.0-darwin-arm64` is 0.1.0. (Don't run the helper to ask it: it's the thing you are checking.)
3. Check out that version and build it:
   ```bash
   git checkout v0.1.0
   agent/scripts/build-lc.sh arm64 0.1.0 /tmp/lc   # amd64 on an Intel Mac
   ```
4. Compare the two files:
   ```bash
   shasum -a 256 ".../lc" /tmp/lc
   ```
   The two hashes must be equal.

   If a future release is signed with a distribution certificate, the files differ only in the signature. Then check that the installed signature is intact *first*, and compare without signatures:
   ```bash
   codesign --verify --strict ".../lc"          # must succeed
   cp ".../lc" /tmp/lc-installed
   codesign --remove-signature /tmp/lc-installed /tmp/lc
   shasum -a 256 /tmp/lc-installed /tmp/lc
   ```
   The order matters: removing a signature cuts the file short, so on its own it could hide bytes added to the end.

## The extension itself

The extension's code is plain JavaScript in the installed folder (`dist/`), compiled from [`extension/src`](extension/src). You can read it there directly. It runs the helper and shows its results; it makes no network requests of its own.
