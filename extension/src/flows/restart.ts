import * as vscode from "vscode";
import type { Lc } from "../lc";
import type { StateStore } from "../state";
import { thisProduct } from "../editor";

/** How long to wait for this editor to quit after asking it to, before assuming it was cancelled. */
const QUIT_GRACE_MS = 90_000;

export interface RestartRequest {
  product: string;
  /** Queued restore requests that need the editor closed. */
  requests: string[];
  question: string;
  detail: string;
  /** Shown if the editor didn't close after all. */
  notApplied: string;
}

/**
 * Writing chats needs their editor closed. For this editor, ask to restart and quit it; the agent
 * writes the chats and reopens it. For another editor, ask the person to quit it. If they say no,
 * the requests are withdrawn so the agent never reopens an editor that was closed on purpose.
 */
export async function restartFor(lc: Lc, state: StateStore, r: RestartRequest): Promise<void> {
  if (r.requests.length === 0) return;
  if (r.product === thisProduct()) {
    const pick = await vscode.window.showInformationMessage(r.question, { modal: true, detail: r.detail }, "Restart");
    if (pick !== "Restart") {
      await withdraw(lc, r.requests);
      void state.refresh();
      return;
    }
    // If this process is still alive after the grace period, the quit was cancelled.
    setTimeout(() => void notClosed(lc, state, r), QUIT_GRACE_MS).unref?.();
    await vscode.commands.executeCommand("workbench.action.quit");
    return;
  }
  const pick = await vscode.window.showInformationMessage(`${r.question.replace(/^Restart/, "Quit")} It reopens on its own.`, "Cancel");
  if (pick === "Cancel") {
    await withdraw(lc, r.requests);
    void state.refresh();
  }
}

async function notClosed(lc: Lc, state: StateStore, r: RestartRequest): Promise<void> {
  const withdrawn = await withdraw(lc, r.requests);
  if (withdrawn > 0) void vscode.window.showInformationMessage(r.notApplied);
  void state.refresh();
}

/** Cancels the requests that haven't run and forgets them. Returns how many were withdrawn. */
async function withdraw(lc: Lc, ids: string[]): Promise<number> {
  let n = 0;
  for (const id of ids) {
    try {
      const { request } = await lc.cancel(id);
      if (request.status === "cancelled") n++;
      await lc.dismiss(id);
    } catch {
      // Already finished or gone.
    }
  }
  return n;
}
