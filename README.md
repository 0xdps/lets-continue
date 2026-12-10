<p align="center">
  <img src="assets/banner.png" alt="LetsContinue: your AI chats, on every machine" width="720">
</p>

# LetsContinue

**Start an AI chat on one computer. Continue it on the next.**

LetsContinue keeps your Cursor and VS Code chats in sync across your Macs. Work through a problem at the office, open your laptop at home, and the same conversation is in the editor's chat list, with its history, ready for your next message.

Your chats are encrypted on your computer before they go anywhere, and only your computers hold the key.

[Install](#install) · [How it works](#how-it-works) · [Privacy](#your-chats-stay-yours) · [Website](https://letscontinue.app) · [FAQ](https://letscontinue.app/faq)

## Why

A long chat holds what you tried, what failed and what you decided. It lives in one editor on one computer. Move desks and you start again, explaining everything to a model that has forgotten. LetsContinue makes the chat follow you instead.

## Install

You need a Mac and Cursor, VS Code or VS Code Insiders. One extension, no terminal.

| Editor | Get it |
|---|---|
| VS Code, VS Code Insiders | [Visual Studio Marketplace](https://marketplace.visualstudio.com/items?itemName=0xlabs-space.letscontinue) |
| Cursor | [Open VSX](https://open-vsx.org/extension/0xlabs-space/letscontinue) |

Then, in the editor:

1. Click the LetsContinue icon at the bottom right (the status bar) and choose **Set Up**.
2. Choose **Link This Machine**. Your browser opens. Sign in with the code or link sent to your email, then approve the code shown in the editor.
3. On your first computer, save the **recovery key** it shows. You'll enter it when you link your other computers.

Do the same on each computer. [Full setup guide](https://letscontinue.app/docs).

## How it works

Day to day you don't do anything. LetsContinue saves your chats in the background and sends them, encrypted, to your other computers.

When another computer has something new for this one, the status bar says so, the way source control does:

- **`2↓`** means two chats from your other computers are waiting: new conversations, or newer versions of ones you have.
- **`1↑`** means this computer has a change it hasn't sent yet. That happens by itself.

Click the icon to bring them in. The editor restarts once, because Cursor and VS Code only read their chat list when they start, and the chats are in the list when it reopens.

What happens when the same chat changed in two places:

| Situation | Result |
|---|---|
| Changed on the other computer only | This computer's copy is updated in place. You still have one chat. |
| Changed on both | Both versions are kept, side by side. Nothing that exists only here is overwritten. |
| Deleted here | Stays deleted, even if your other computers keep using it. |

You can also open one specific chat: click the icon, type to search, pick it.

## Claude Code terminal preview

Set `"captureClaudeCode": true` in `~/.lc/config.json` on each computer where you want to capture and sync local Claude Code sessions. The helper reads saved top-level transcripts from your Claude Code profile and applies the existing project rules and secret scan. If you use a custom `CLAUDE_CONFIG_DIR`, run `letscontinue capture` from the shell that sets it.

On your other linked computer, run `letscontinue continue --list`, then `letscontinue continue <chat> --into /path/to/checkout`. Run the Claude Code resume command it prints. Claude Code saves the continuation as a new local fork. Use `letscontinue restore <chat> --into /path/to/checkout` to try the same flow with an archive already on the machine.

This preview covers saved conversations and completed tool history in the Claude Code terminal. Claude Code uses the destination machine's settings and permissions. Staged transcripts are stored locally in `~/.lc/restores` and can be removed with the `letscontinue restore undo` command printed during setup. Codex and the extension chat picker are planned.

## Your chats stay yours

- **Encrypted on your computer.** Messages, chat titles, project names and folder paths are sealed before upload. The server stores bytes it can't open.
- **Only your computers hold the key.** It's made on your first computer and never sent to us. Lose the recovery key and every linked computer, and your synced chats can't be read by anyone, including us.
- **You decide what leaves.** Per project, choose to sync, keep on this computer only, or not save at all. The rule follows the project's git remote, so a work repository keeps its rule on any laptop.
- **Secrets are held back.** Chats that look like they contain keys or tokens stay on the computer.
- **No tracking.** The extension's only requests go to GitHub, to install and update the helper. The website sets only the cookies needed to sign you in.

More detail, including what the server stores and for how long: [letscontinue.app/security](https://letscontinue.app/security).

## Don't take our word for it

This repository is the code that runs on your computer: the extension, and the `letscontinue` helper it installs, which reads your chats, encrypts them, syncs them and writes them back. You can read it, and you can check that the helper in your editor was built from it:

```bash
git clone https://github.com/0xdps/lets-continue.git
cd lets-continue
./verify.sh
```

The helper is built reproducibly, so the script rebuilds it and compares it, byte for byte, with the copy in your installed extension. See [VERIFY.md](VERIFY.md). The sync server isn't published: it only ever receives data that is already encrypted, and it never has your key, so it doesn't need to be trusted.

## Good to know

- macOS only for now (Apple silicon and Intel). Linux is planned.
- Chats sync between the same editor on different computers. Moving a conversation between Cursor and VS Code isn't supported yet.
- The conversation comes back: your messages, the answers and the steps the agent took. Tool calls that were still waiting, pending approvals and the editor's file checkpoints stay behind.
- Editors store chats in undocumented formats. LetsContinue only writes into versions it has been tested with, and tells you when yours isn't one yet. Your chats still sync; they open once support is added.
- The cloud keeps one encrypted copy of each conversation until you delete it, so a new computer can get its chats back. Early access is free.

## Remove it

Choose **More → Remove from This Computer** in the LetsContinue menu, then uninstall the extension. **Export All Chats** saves everything as plain files first if you want a copy. Chats already saved stay in `~/.lc` until you delete that folder.

## For developers

| Folder | What it is |
|---|---|
| [`extension/`](extension) | The Cursor and VS Code extension (TypeScript). It runs the helper and shows its results. |
| [`agent/`](agent) | `letscontinue`, the helper (Go): capture, encryption, sync, restore. It also has a command line, used by the extension and handy for scripting. |

Where to look for what:

| Question | Read |
|---|---|
| How is the key made and kept? | [`agent/internal/crypt/crypt.go`](agent/internal/crypt/crypt.go), [`agent/internal/config/cloud.go`](agent/internal/config/cloud.go) |
| What is uploaded, and is it encrypted first? | [`agent/internal/syncer/syncer.go`](agent/internal/syncer/syncer.go) |
| Every request the helper can send | [`agent/internal/cloud/cloud.go`](agent/internal/cloud/cloud.go) |
| What counts as a secret? | [`agent/internal/scan/scan.go`](agent/internal/scan/scan.go) |
| What is written into the editor? | [`agent/internal/restore/`](agent/internal/restore) |
| Does the extension send anything? | [`extension/src/`](extension/src): it only runs the helper |

## Help and security

Questions: [letscontinue.app/faq](https://letscontinue.app/faq) or [open an issue](https://github.com/0xdps/lets-continue/issues). Found a security problem? Please report it privately: see [SECURITY.md](SECURITY.md).

Want to help? Read [CONTRIBUTING.md](CONTRIBUTING.md). See [SUPPORT.md](SUPPORT.md) for where to ask what.

## License

[Functional Source License 1.1, Apache 2.0 future license](LICENSE) (`FSL-1.1-ALv2`). You may read, build, run, modify and share it for any purpose, including at work, except offering a competing product or service. Each version becomes available under the Apache License 2.0 two years after it is published.
