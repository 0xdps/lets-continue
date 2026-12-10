# Changelog

The `letscontinue` helper that the LetsContinue extension installs and runs. It has its own version, released as `va-X.Y.Z`, separate from the extension's.

## Unreleased

- Preview Claude Code session sync in the terminal. Enable capture on your linked machines, then use `letscontinue continue` to prepare a local Claude Code fork in the destination checkout.

## 0.2.1

- A chat edited while an incoming update is waiting stays intact. LetsContinue brings in the other copy separately, and updates leave deleted local chats alone.
- When several chats are queued for the same editor, LetsContinue writes the batch before reopening it.

- Restoring a Cursor chat only ever writes that chat. A chat that holds rows of another chat, or data that doesn't match its own fingerprint, is refused and nothing is written. Undoing a restore only removes the chat it added, including restores made by earlier versions.
- Your exclude and local-only rules now apply to every folder of a multi-root workspace: if any folder is excluded, the chat isn't saved, and if any is local-only, the chat stays on this computer.
- Chats in a remote folder (Remote SSH, a dev container or WSL), in a folder that isn't on this computer, or in a window without a folder can't be checked against rules about repositories. If you have rules of your own, these chats now stay on this computer instead of syncing. Set `"unknownWorkspaces": "sync"` in `~/.lc/config.json` to sync them anyway. Without rules of your own nothing changes.

## 0.2.0

- The command is now `letscontinue` instead of `lc`, which other tools often use. It's installed as `~/.lc/bin/letscontinue`; installing replaces the old `lc`, its editor hooks and its background service. Your chats and settings in `~/.lc` stay as they are.
- Needs LetsContinue extension 0.0.2 or later. Older extensions ask to be updated before installing it.

## 0.1.0

First early-access release.

- Saves Cursor and VS Code chats on this computer.
- Encrypts them on this computer and syncs them between your computers; the server only ever holds ciphertext.
- Keeps one cloud copy per conversation and tells you what is waiting to come in (`N↓`) and what is going out (`N↑`).
- Restores chats into Cursor and VS Code, updating in place when only one computer changed a chat and keeping both versions when two did.
- Per-project rules for what syncs, stays local or isn't saved, and a scanner that keeps chats containing keys or tokens on this computer.
- Everything synced carries a format version. A computer that is behind holds back what a newer LetsContinue saved and asks to be updated, instead of dropping it.
- Reproducible build: the same source and version give the same bytes, so the helper in your extension can be checked against this source.
