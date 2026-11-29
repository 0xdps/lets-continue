# Changelog

The `lc` helper that the LetsContinue extension ships and runs. It has its own version, released as `agent/vX.Y.Z`, separate from the extension's. The extension names the helper version it ships in its own release notes.

## 0.1.0

First early-access release.

- Saves Cursor and VS Code chats on this computer.
- Encrypts them on this computer and syncs them between your computers; the server only ever holds ciphertext.
- Keeps one cloud copy per conversation and tells you what is waiting to come in (`N↓`) and what is going out (`N↑`).
- Restores chats into Cursor and VS Code, updating in place when only one computer changed a chat and keeping both versions when two did.
- Per-project rules for what syncs, stays local or isn't saved, and a scanner that keeps chats containing keys or tokens on this computer.
- Everything synced carries a format version. A computer that is behind holds back what a newer LetsContinue saved and asks to be updated, instead of dropping it.
- Reproducible build: the same source and version give the same bytes, so the helper in your extension can be checked against this source.
