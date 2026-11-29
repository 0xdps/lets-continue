import * as vscode from "vscode";

// The "Get started with LetsContinue" walkthrough (contributes.walkthroughs in package.json). Its
// steps tick themselves off from context keys: letscontinue.installed and letscontinue.linked come
// from the helper's state; letscontinue.keySaved is remembered here.

export const WALKTHROUGH = "letscontinue.setup";
const KEY_SAVED = "letscontinue.recoveryKeySaved";
const OPENED = "letscontinue.walkthroughOpened";

let context: vscode.ExtensionContext | undefined;

export function initOnboarding(ctx: vscode.ExtensionContext): void {
  context = ctx;
  void vscode.commands.executeCommand("setContext", "letscontinue.keySaved", ctx.globalState.get<boolean>(KEY_SAVED, false));
}

/** The person has their recovery key: they copied it, or typed it to link this computer. */
export async function markKeySaved(): Promise<void> {
  await context?.globalState.update(KEY_SAVED, true);
  await vscode.commands.executeCommand("setContext", "letscontinue.keySaved", true);
}

export function openSetupGuide(): Thenable<unknown> {
  const id = context?.extension.id ?? "0xlabs-space.letscontinue";
  return vscode.commands.executeCommand("workbench.action.openWalkthrough", `${id}#${WALKTHROUGH}`, false);
}

/** Opens the walkthrough once, the first time LetsContinue starts without being fully set up. */
export async function openSetupGuideOnce(): Promise<void> {
  if (!context || context.globalState.get<boolean>(OPENED, false)) return;
  await context.globalState.update(OPENED, true);
  await openSetupGuide();
}
