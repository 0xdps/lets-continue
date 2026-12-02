# LetsContinue

![LetsContinue: your AI chats, on every machine](https://raw.githubusercontent.com/0xdps/lets-continue/trunk/assets/banner.png)

**Start a chat on one computer. Continue it on another.**

LetsContinue saves your AI chats from Cursor and VS Code, encrypts them on your computer, and puts them back in the editor's own chat list on your other computers. Open the chat there and keep typing. The model sees the earlier turns.

## Get started

1. Click the LetsContinue icon in the status bar, at the bottom right, and choose **Set Up LetsContinue**. This installs a small background helper (downloaded from LetsContinue's GitHub releases and checked against its signature before it runs) and editor hooks that save each chat as you work.
2. Choose **Link This Machine**. Your browser opens; sign in and approve the code.
3. Save the **recovery key** shown on your first computer. You need it to link the others.
4. Do the same on your other computers. On those, enter the recovery key when asked.

## Stay in sync

Like source control, the status bar shows what's waiting: **2↓** means your other computers have chats this one doesn't (new ones, or newer versions of chats here), **1↑** means this computer has changes not sent yet. Sending happens on its own. Click the icon to bring chats in: LetsContinue downloads them and restarts the editor once to add them.

- A chat that changed on the other computer only is **updated in place**, so you keep one copy.
- A chat that changed on both computers is **kept twice**, so nothing is lost.
- A chat you delete here doesn't come back from your other computers.

## Continue a chat

Click the LetsContinue icon in the status bar and pick a chat: chats from the project you have open come first, and typing searches all of them. LetsContinue downloads it if it's from another computer and asks to restart the editor. The editor closes, the chat is added to its chat list as a new chat, and the editor reopens in that project.

Nothing is overwritten. The conversation comes back: your messages, the answers, and the steps the agent took. Tool calls that were still waiting, pending approvals and file snapshots stay behind.

## Privacy

- Chats are encrypted on your computer with a key only your computers hold. The server stores data it can't read.
- **Choose What Syncs** keeps a project on this computer only, or stops saving it altogether. Rules follow the project's git remote, so a work repository on a personal laptop follows the work rules.
- A scanner holds back messages that look like keys or tokens.

More detail: [letscontinue.app/security](https://letscontinue.app/security).

## Requirements

- macOS (Apple silicon or Intel)
- Cursor, VS Code or VS Code Insiders

## Commands

Hover the status bar icon to see whether everything is synced. Click it for the menu. Everything is also in the Command Palette under **LetsContinue**: Continue a Chat, Sync Now, Machines, Choose What Syncs, Export All Chats, Show Recovery Key, Unlink This Machine, Open Account Page.

## Support

[letscontinue.app/faq](https://letscontinue.app/faq) · [Report a problem](https://github.com/0xdps/lets-continue/issues)
