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
