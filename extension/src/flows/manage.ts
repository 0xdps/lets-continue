import * as vscode from "vscode";
import type { Chat, Device, Project } from "../contract";
import type { Lc } from "../lc";
import type { StateStore } from "../state";
import { message, missingHelper, showRecoveryKey } from "./setup";

export async function syncNow(lc: Lc | undefined, state: StateStore): Promise<boolean> {
  if (!lc) return (missingHelper(), false);
  try {
    const res = await vscode.window.withProgress({ location: vscode.ProgressLocation.Window, title: "Syncing chats" }, () => lc.sync());
    await state.refresh();
    if (res.unreadable > 0) {
      void vscode.window.showWarningMessage(
        `${res.unreadable} synced ${res.unreadable === 1 ? "item" : "items"} couldn't be decrypted. They were written with a different key or changed on the server.`,
      );
    } else {
      vscode.window.setStatusBarMessage("$(check) Chats synced", 3000);
    }
    return true;
  } catch (err) {
    await state.refresh();
    void vscode.window.showErrorMessage(`Chats couldn't be synced: ${message(err)}`);
    return false;
  }
}

export async function deleteChat(lc: Lc | undefined, chat: Chat): Promise<boolean> {
  if (!lc) return (missingHelper(), false);
  const pick = await vscode.window.showWarningMessage(
    `Delete “${chat.title || "Untitled chat"}”?`,
    {
      modal: true,
      detail:
        "This removes LetsContinue's copy on this computer and in the cloud. The chat stays in your editor's chat list, and copies already continued on your other computers stay there.",
    },
    "Delete",
  );
  if (pick !== "Delete") return false;
  try {
    await lc.deleteChat(chat.id);
    return true;
  } catch (err) {
    void vscode.window.showErrorMessage(`The chat couldn't be deleted: ${message(err)}`);
    return false;
  }
}

export async function exportAll(lc: Lc | undefined): Promise<void> {
  if (!lc) return missingHelper();
  const uris = await vscode.window.showOpenDialog({
    canSelectFolders: true,
    canSelectFiles: false,
    canSelectMany: false,
    openLabel: "Export Here",
    title: "Choose where to save the export",
  });
  if (!uris?.[0]) return;
  const stamp = new Date().toISOString().slice(0, 16).replace(/[-:T]/g, "");
  const dir = vscode.Uri.joinPath(uris[0], `letscontinue-export-${stamp}`).fsPath;
  try {
    const res = await vscode.window.withProgress(
      { location: vscode.ProgressLocation.Notification, title: "Exporting your chats…" },
      () => lc.exportTo(dir),
    );
    const pick = await vscode.window.showInformationMessage(
      `Exported ${res.chats} chats and ${res.sessions} sessions. The files aren't encrypted, so keep them private.`,
      "Show in Finder",
    );
    if (pick) await vscode.commands.executeCommand("revealFileInOS", vscode.Uri.file(res.dir));
  } catch (err) {
    void vscode.window.showErrorMessage(`Your chats couldn't be exported: ${message(err)}`);
  }
}

const RULES: { rule: Project["rule"]; label: string; detail: string }[] = [
  { rule: "", label: "Sync to my other computers", detail: "Saved here and encrypted in the cloud" },
  { rule: "local-only", label: "Keep on this computer only", detail: "Saved here, never uploaded" },
  { rule: "exclude", label: "Don't save", detail: "LetsContinue ignores this project's chats" },
];

export async function projectRules(lc: Lc | undefined): Promise<void> {
  if (!lc) return missingHelper();
  let projects: Project[];
  try {
    projects = (await lc.policy()).projects;
  } catch (err) {
    void vscode.window.showErrorMessage(`Projects couldn't be loaded: ${message(err)}`);
    return;
  }
  if (projects.length === 0) {
    void vscode.window.showInformationMessage("No projects yet. They appear here after your first chat in them.");
    return;
  }
  const picked = await vscode.window.showQuickPick(
    projects.map((p) => ({
      label: p.name,
      description: RULES.find((r) => r.rule === p.rule)?.label,
      detail: p.repo || "folder without a git remote",
      project: p,
    })),
    { title: "Choose what syncs", placeHolder: "Pick a project. Rules follow the project to every computer." },
  );
  if (!picked) return;
  const p = picked.project;
  const choice = await vscode.window.showQuickPick(
    RULES.map((r) => ({ label: r.label, detail: r.detail, description: r.rule === p.rule ? "current" : undefined, rule: r.rule })),
    { title: p.name },
  );
  if (!choice || choice.rule === p.rule) return;
  try {
    const policy = choice.rule === "" ? await lc.setRule("remove", p.pattern) : await lc.setRule(choice.rule, p.pattern);
    const now = policy.projects.find((x) => x.id === p.id);
    if (now && now.rule !== choice.rule) {
      // A broader rule, such as github.com/acme/*, still covers it.
      const broad = [...policy.excludeProjects, ...policy.localOnlyProjects].join(", ");
      void vscode.window.showWarningMessage(`${p.name} is still covered by a broader rule (${broad}). Edit ~/.lc/config.json to change it.`);
      return;
    }
    vscode.window.setStatusBarMessage(`$(check) ${p.name}: ${choice.label.toLowerCase()}`, 4000);
  } catch (err) {
    void vscode.window.showErrorMessage(`The rule couldn't be changed: ${message(err)}`);
  }
}

export async function revokeMachine(lc: Lc | undefined, state: StateStore, device: Device): Promise<boolean> {
  if (!lc) return (missingHelper(), false);
  const pick = await vscode.window.showWarningMessage(
    `Revoke ${device.label}?`,
    {
      modal: true,
      detail:
        "It stops syncing at once. Chats already on it stay on its disk. If the computer is lost or stolen, treat those chats like any other files on it.",
    },
    "Revoke",
  );
  if (pick !== "Revoke") return false;
  try {
    await lc.revoke(device.id);
    await state.refresh();
    return true;
  } catch (err) {
    void vscode.window.showErrorMessage(`${device.label} couldn't be revoked: ${message(err)}`);
    return false;
  }
}

export async function unlink(lc: Lc | undefined, state: StateStore): Promise<void> {
  if (!lc) return missingHelper();
  const pick = await vscode.window.showWarningMessage(
    "Unlink this computer?",
    { modal: true, detail: "It stops syncing. Chats already on it stay here. You can link it again later with your recovery key." },
    "Unlink",
  );
  if (pick !== "Unlink") return;
  try {
    const res = await lc.unlink();
    await state.refresh();
    if (res.warning) void vscode.window.showWarningMessage(`Unlinked on this computer, but ${res.warning}. Revoke it from your account page.`);
  } catch (err) {
    void vscode.window.showErrorMessage(`This computer couldn't be unlinked: ${message(err)}`);
  }
}

export async function recoveryKey(lc: Lc | undefined): Promise<void> {
  if (!lc) return missingHelper();
  try {
    await showRecoveryKey(await lc.recoveryKey(), false);
  } catch (err) {
    void vscode.window.showErrorMessage(message(err));
  }
}

/** Removes the background helper and editor hooks. Chats saved on this computer stay in ~/.lc. */
export async function removeFromComputer(lc: Lc | undefined, state: StateStore): Promise<void> {
  if (!lc) return missingHelper();
  const pick = await vscode.window.showWarningMessage(
    "Remove LetsContinue from this computer?",
    {
      modal: true,
      detail:
        "This stops the background helper and removes the editor hooks, so new chats aren't saved. Chats already saved stay in ~/.lc, and nothing is deleted from your account. Uninstall the extension afterwards if you want it gone completely.",
    },
    "Remove",
  );
  if (pick !== "Remove") return;
  try {
    await lc.uninstall();
    await state.refresh();
    void vscode.window.showInformationMessage("LetsContinue was removed from this computer. You can set it up again at any time.");
  } catch (err) {
    void vscode.window.showErrorMessage(`LetsContinue couldn't be removed: ${message(err)}`);
  }
}
