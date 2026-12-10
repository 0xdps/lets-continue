import * as vscode from "vscode";

/** This editor as lc names it ("Cursor", "VS Code", "VS Code Insiders"). */
export function thisProduct(): string {
  const name = vscode.env.appName;
  if (/cursor/i.test(name)) return "Cursor";
  if (/insiders/i.test(name)) return "VS Code Insiders";
  return "VS Code";
}

/** The chat format family of this editor. */
export function thisEditor(): "cursor" | "vscode" {
  return thisProduct() === "Cursor" ? "cursor" : "vscode";
}

/** The .app bundle this editor runs from, so the agent can reopen exactly this application. */
export function thisAppBundle(): string | undefined {
  const m = /^(.*?\.app)(\/|$)/.exec(vscode.env.appRoot);
  return m?.[1];
}

export async function chooseChatFolder(): Promise<string | undefined> {
  const uris = await vscode.window.showOpenDialog({ canSelectFolders: true, canSelectFiles: false, canSelectMany: false, openLabel: "Use This Folder" });
  return uris?.[0]?.fsPath;
}

export async function openChatFolder(text: string, product?: string, folder?: string): Promise<void> {
  const canOpen = product === thisProduct() && folder;
  const action = await vscode.window.showWarningMessage(text, ...(canOpen ? ["Open Folder"] : []));
  if (action === "Open Folder" && folder) {
    await vscode.commands.executeCommand("vscode.openFolder", vscode.Uri.file(folder), { forceNewWindow: true });
  }
}
