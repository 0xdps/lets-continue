import * as vscode from "vscode";
import type { PullResult } from "../contract";
import type { Lc } from "../lc";
import type { StateStore } from "../state";
import { chooseChatFolder, openChatFolder, thisAppBundle, thisProduct } from "../editor";
import { message, missingHelper } from "./setup";
import { restartFor } from "./restart";

const plural = (n: number, one: string, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;

/**
 * Brings in what other machines have: newer copies replace the chats here, new conversations are
 * added, and when both machines changed a chat both copies are kept. Writing needs the editor
 * closed, so this ends with one restart for everything.
 */
export async function pullUpdates(lc: Lc | undefined, state: StateStore): Promise<void> {
  if (!lc) return missingHelper();
  const s = state.current;
  if (!s?.linked) return;
  if (!s.agent.running) {
    void vscode.window.showWarningMessage("LetsContinue's background helper isn't running, and it's needed to bring chats in.");
    return;
  }

  const target = { app: thisProduct(), relaunch: thisAppBundle() };
  let result: PullResult;
  try {
    result = await vscode.window.withProgress(
      { location: vscode.ProgressLocation.Notification, title: "Syncing chats", cancellable: false },
      async (progress) => {
        progress.report({ message: "Checking your other computers…" });
        await lc.sync().catch(() => undefined); // send this machine's changes first; a failure here is reported below
        progress.report({ message: "Downloading…" });
        return lc.pull(target);
      },
    );
  } catch (err) {
    void vscode.window.showErrorMessage(`Chats couldn't be synced: ${message(err)}`);
    void state.refresh();
    return;
  }
  await offerWorkspace(lc, result, target);
  await state.refresh();
  if (result.queued.length === 0) {
    if (!result.skipped.length) vscode.window.setStatusBarMessage("$(check) Chats are up to date", 3000);
    return;
  }

  // Group what waits on a running editor; chats for closed editors are written right away.
  const byProduct = new Map<string, typeof result.queued>();
  for (const q of result.queued) {
    if (!result.editorsRunning[q.product]) continue;
    byProduct.set(q.product, [...(byProduct.get(q.product) ?? []), q]);
  }
  if (byProduct.size === 0) {
    vscode.window.setStatusBarMessage(`$(sync~spin) ${plural(result.queued.length, "chat")} queued`, 4000);
    return;
  }
  // This editor last, since restarting it ends this session.
  const order = [...byProduct.keys()].sort((a, b) => Number(a === thisProduct()) - Number(b === thisProduct()));
  for (const product of order) {
    const items = byProduct.get(product)!;
    const updates = items.filter((q) => q.kind === "update").length;
    const added = items.filter((q) => q.kind === "new").length;
    const both = items.filter((q) => q.kind === "conflict").length;
    const parts = [
      updates && `${plural(updates, "chat")} updated`,
      added && `${plural(added, "new chat")} added`,
      both && `${plural(both, "chat")} changed on both computers, kept as two copies`,
    ].filter(Boolean);
    await restartFor(lc, state, {
      product,
      requests: items.map((q) => q.request),
      question: `Restart ${product} to bring in ${plural(items.length, "chat")}?`,
      detail: `${parts.join(", ")}. ${product} closes, LetsContinue writes the chats, and ${product} reopens with your windows. You'll be asked about unsaved files as usual.`,
      notApplied: `The chats weren't brought in because ${product} didn't close. Sync again when you're ready.`,
    });
  }
}

async function offerWorkspace(lc: Lc, result: PullResult, target: { app: string; relaunch?: string }): Promise<void> {
  const first = result.skipped[0];
  if (!first) return;
  const text = `${plural(result.skipped.length, "chat")} couldn't be brought in. “${first.title}”: ${first.reason}`;
  if (first.code === "folder_unknown") {
    void openChatFolder(text, first.product, first.folder);
    return;
  }
  const chat = first.id;
  if (first.code !== "no_folder" || first.kind !== "new" || !chat) {
    void vscode.window.showWarningMessage(text);
    return;
  }
  const action = await vscode.window.showWarningMessage(text, "Choose Folder…");
  if (action !== "Choose Folder…") return;
  const folder = await chooseChatFolder();
  if (!folder) return;
  try {
    const retry = await vscode.window.withProgress(
      { location: vscode.ProgressLocation.Notification, title: `Preparing “${first.title}”…` },
      () => lc.pull({ ...target, destination: { chat, folder } }),
    );
    result.queued.push(...retry.queued);
    result.skipped.splice(0, 1, ...retry.skipped);
    for (const [product, running] of Object.entries(retry.editorsRunning)) {
      result.editorsRunning[product] ||= running;
    }
    for (const skip of retry.skipped) {
      void openChatFolder(`“${skip.title}”: ${skip.reason}`, skip.product, skip.folder);
    }
  } catch (err) {
    void vscode.window.showWarningMessage(`“${first.title}” couldn't be brought in: ${message(err)}`);
  }
}
