import * as vscode from "vscode";
import { Lc, LcError } from "../lc";
import type { StateStore } from "../state";
import { downloadAndInstall, helperMessage } from "./helper";
import { markKeySaved } from "../onboarding";

export async function setUp(lc: Lc | undefined, state: StateStore): Promise<void> {
  if (!lc) return missingHelper();
  try {
    await state.refresh();
    // The first time, the helper itself is downloaded from GitHub and installed; after that,
    // setting up again just runs it.
    const res = await vscode.window.withProgress(
      { location: vscode.ProgressLocation.Notification, title: "Setting up LetsContinue…" },
      (progress) => (state.problem?.code === "not_installed" ? downloadAndInstall(progress) : lc.install()),
    );
    if (!res) return;
    await state.refresh();
    if (!res.agentRunning) {
      void vscode.window.showErrorMessage(
        `LetsContinue is set up, but its background helper didn't start${res.agentError ? `: ${res.agentError}` : "."} Chats are saved once it runs. Try setting up again, or restart your computer.`,
      );
      return;
    }
  } catch (err) {
    void vscode.window.showErrorMessage(`LetsContinue couldn't be set up: ${helperMessage(err)}`);
    return;
  }
  if (!state.current?.linked) {
    const pick = await vscode.window.showInformationMessage(
      "LetsContinue now saves your chats on this computer. Link it to your account to continue chats on your other computers.",
      "Link This Machine",
      "Not Now",
    );
    if (pick === "Link This Machine") await link(lc, state);
  }
}

export async function link(lc: Lc | undefined, state: StateStore): Promise<void> {
  if (!lc) return missingHelper();
  if (!state.current?.agent.installed) {
    await setUp(lc, state);
    return;
  }
  let session: ReturnType<Lc["link"]> | undefined;
  try {
    const result = await vscode.window.withProgress(
      { location: vscode.ProgressLocation.Notification, title: "Link this machine", cancellable: true },
      (progress, token) => {
        progress.report({ message: "Starting…" });
        session = lc.link({
          onCode: (url, code) => {
            progress.report({ message: `Approve code ${code} in your browser.` });
            void vscode.env.openExternal(vscode.Uri.parse(url));
          },
          onApproved: () => progress.report({ message: "Approved. Finishing…" }),
          askRecoveryKey: (previous) =>
            vscode.window.showInputBox({
              title: "Enter your recovery key",
              prompt: previous
                ? `${capitalize(previous)}. Check the key and try again.`
                : "Your account already has an encryption key. Enter the recovery key you saved when you linked your first machine.",
              placeHolder: "lc1-…",
              password: true,
              ignoreFocusOut: true,
              validateInput: (v) => (v.trim() && !v.trim().toLowerCase().startsWith("lc1-") ? "Recovery keys start with lc1-" : undefined),
            }),
        });
        token.onCancellationRequested(() => session?.cancel());
        return session.result;
      },
    );
    await state.refresh();
    if (result.recoveryKey) {
      await showRecoveryKey(result.recoveryKey, true);
    } else if (!result.alreadyLinked) {
      // Linked with the account's existing key, so the person has their recovery key.
      await markKeySaved();
      void vscode.window.showInformationMessage("This machine is linked. Your chats now follow you to your other computers.");
    }
  } catch (err) {
    if (err instanceof LcError && err.code === "cancelled") return;
    if (err instanceof LcError && err.code === "recovery_key_needed") {
      void vscode.window.showWarningMessage(
        "Linking stopped because no recovery key was entered. On a linked machine, run “LetsContinue: Show Recovery Key” to see it.",
      );
      return;
    }
    void vscode.window.showErrorMessage(`This machine couldn't be linked: ${message(err)}`);
  }
}

export async function showRecoveryKey(key: string, firstTime: boolean): Promise<void> {
  const detail = firstTime
    ? `${key}\n\nThis key unlocks your synced chats. You need it to link your other computers. LetsContinue never receives it and can't recover it for you, so keep it somewhere safe, such as a password manager.`
    : `${key}\n\nYou need it to link another computer. Keep it private.`;
  const pick = await vscode.window.showInformationMessage(
    firstTime ? "Save your recovery key" : "Your recovery key",
    { modal: true, detail },
    "Copy Key",
  );
  if (pick === "Copy Key") {
    await vscode.env.clipboard.writeText(key);
    await markKeySaved();
    vscode.window.setStatusBarMessage("$(check) Recovery key copied", 4000);
  }
}

export function missingHelper(): void {
  void vscode.window.showErrorMessage(
    "The LetsContinue helper isn't installed on this computer yet. Choose Set Up LetsContinue in the status bar.",
  );
}

export function message(err: unknown): string {
  const text = err instanceof Error ? err.message : String(err);
  return text.replace(/\.$/, "");
}

function capitalize(s: string): string {
  return s.charAt(0).toUpperCase() + s.slice(1);
}
