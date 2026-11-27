import * as vscode from "vscode";
import type { Chat, ContinueResult, RestoreRequest } from "../contract";
import { restartFor } from "./restart";
import { Lc, LcError } from "../lc";
import type { StateStore } from "../state";
import { thisAppBundle, thisEditor, thisProduct } from "../editor";
import { link, message, missingHelper, setUp } from "./setup";

/**
 * Continue a chat here. lc prepares it and queues the restore; the background agent writes it once
 * the target editor has closed, then reopens the editor. If that editor is this one, ask to restart.
 */
export async function continueChat(lc: Lc | undefined, state: StateStore, chat: Chat): Promise<void> {
  if (!lc) return missingHelper();
  const s = state.current;
  if (!s?.agent.installed) return setUp(lc, state);
  if (!s.linked) {
    const pick = await vscode.window.showInformationMessage("Link this machine to continue chats here.", "Link This Machine");
    if (pick) await link(lc, state);
    return;
  }
  if (!s.agent.running) {
    const pick = await vscode.window.showWarningMessage(
      "LetsContinue's background helper isn't running, and it's needed to open the chat.",
      "Start It",
    );
    if (pick) await setUp(lc, state);
    return;
  }

  const mine = chat.editor === thisEditor();
  let into: string | undefined;
  for (;;) {
    let res: ContinueResult;
    try {
      res = await vscode.window.withProgress(
        { location: vscode.ProgressLocation.Notification, title: `Preparing “${chat.title || "Untitled chat"}”…` },
        () => lc.continueChat(chat.id, { app: mine ? thisProduct() : undefined, relaunch: mine ? thisAppBundle() : undefined, into }),
      );
    } catch (err) {
      if (err instanceof LcError && err.code === "no_folder" && !into) {
        into = await chooseFolder(chat);
        if (into) continue;
        return;
      }
      if (err instanceof LcError && err.code === "folder_unknown") {
        await folderUnknown(err.message, mine, into);
        return;
      }
      void vscode.window.showErrorMessage(`The chat couldn't be opened: ${message(err)}`);
      return;
    }
    await afterQueued(lc, state, res);
    return;
  }
}

async function afterQueued(lc: Lc, state: StateStore, res: ContinueResult): Promise<void> {
  const req = res.request;
  const title = req.title || "the chat";
  if (!res.editorRunning) {
    // The agent writes it within a few seconds and opens the editor itself.
    vscode.window.setStatusBarMessage(`$(sync~spin) Opening “${title}” in ${req.product}…`, 8000);
    return;
  }
  await restartFor(lc, state, {
    product: req.product,
    requests: [req.id],
    question: `Restart ${req.product} to open “${title}”?`,
    detail: `${req.product} closes, adds the chat to its chat list, and reopens in ${res.folder}. You'll be asked about unsaved files as usual.`,
    notApplied: `“${title}” wasn't opened because ${req.product} didn't close.`,
  });
}

async function chooseFolder(chat: Chat): Promise<string | undefined> {
  const pick = await vscode.window.showInformationMessage(
    `This computer has no folder for ${chat.project || "this chat's project"} yet. Choose the folder to open the chat in.`,
    "Choose Folder…",
  );
  if (!pick) return undefined;
  const uris = await vscode.window.showOpenDialog({ canSelectFolders: true, canSelectFiles: false, canSelectMany: false, openLabel: "Open Chat Here" });
  return uris?.[0]?.fsPath;
}

async function folderUnknown(text: string, mine: boolean, into: string | undefined): Promise<void> {
  // The editor only accepts chats for folders it has opened at least once.
  const actions = mine && into ? ["Open Folder"] : [];
  const pick = await vscode.window.showWarningMessage(text, ...actions);
  if (pick === "Open Folder" && into) {
    await vscode.commands.executeCommand("vscode.openFolder", vscode.Uri.file(into), { forceNewWindow: true });
  }
}

/**
 * Reports restores that finished while the editor was closed. Only failures are shown: a chat that
 * opened is its own confirmation. Each editor reports only its own restores.
 */
export async function reportFinished(lc: Lc, requests: RestoreRequest[]): Promise<void> {
  for (const req of requests) {
    if (req.status === "queued" || req.product !== thisProduct()) continue;
    await lc.dismiss(req.id).catch(() => undefined);
    if (req.status === "failed" || req.status === "expired") {
      void vscode.window.showErrorMessage(`“${req.title || "The chat"}” couldn't be opened: ${req.message ?? "unknown error"}`);
    }
  }
}
