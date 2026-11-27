import * as vscode from "vscode";
import { findBinary } from "./binary";
import type { Chat, Device } from "./contract";
import { Lc } from "./lc";
import { StateStore } from "./state";
import { StatusItem } from "./statusBar";
import { ChatStore } from "./chats";
import { openMachines, openMenu, openMore, pickChat } from "./menu";
import { continueChat, reportFinished } from "./flows/continue";
import { link, setUp } from "./flows/setup";
import { pullUpdates } from "./flows/pull";
import { deleteChat, exportAll, projectRules, recoveryKey, removeFromComputer, revokeMachine, syncNow, unlink } from "./flows/manage";

const DEFAULT_WEB = "https://letscontinue.app";
const WELCOMED = "letscontinue.welcomed";

export function activate(context: vscode.ExtensionContext): void {
  const config = vscode.workspace.getConfiguration("letscontinue");
  const env = devEnvironment(config);
  const binary = findBinary({ configured: config.get<string>("binaryPath") || undefined, extensionPath: context.extensionPath, lcHome: env.LC_HOME });
  const lc = binary ? new Lc({ binary, env }) : undefined;

  const state = new StateStore(lc);
  const chats = new ChatStore(lc, state);

  // Finished restores are reported once, by the editor they were for.
  let reporting = false;
  state.onDidChange(async (s) => {
    if (!lc || !s || reporting || !s.restores.some((r) => r.status !== "queued")) return;
    reporting = true;
    try {
      await reportFinished(lc, s.restores);
    } finally {
      reporting = false;
    }
  });

  // When the extension updates, the helper it ships is newer than the one running in the
  // background. Reinstalling copies it into ~/.lc/bin and restarts the agent. Once per session.
  const bundled = Boolean(binary?.startsWith(context.extensionPath));
  let updatedAgent = false;
  state.onDidChange(async (s) => {
    if (!lc || !s || !bundled || updatedAgent || !s.agent.installed || s.agent.version === s.version) return;
    updatedAgent = true;
    try {
      await lc.install();
    } catch {
      // The status bar item reports a helper that is not running.
    }
    void state.refresh();
  });

  // Without a sidebar there is no welcome view, so say hello once, the first time it isn't set up.
  let greeted = context.globalState.get<boolean>(WELCOMED, false);
  state.onDidChange(async (s) => {
    if (greeted || !s || s.agent.installed) return;
    greeted = true;
    await context.globalState.update(WELCOMED, true);
    const pick = await vscode.window.showInformationMessage(
      "LetsContinue saves your AI chats and lets you continue them on your other computers. Set it up now?",
      "Set Up",
      "Later",
    );
    if (pick === "Set Up") await setUp(lc, state);
  });

  const web = env.LC_WEB || DEFAULT_WEB;
  const command = (id: string, fn: (...args: any[]) => unknown) => vscode.commands.registerCommand(id, fn);
  const asChat = (arg: unknown): Chat | undefined => (arg && typeof arg === "object" && "id" in arg && "editor" in arg ? (arg as Chat) : undefined);

  context.subscriptions.push(
    state,
    new StatusItem(state),
    command("letscontinue.menu", () => openMenu({ lc, state, chats })),
    command("letscontinue.more", () => openMore(state)),
    command("letscontinue.pull", () => pullUpdates(lc, state)),
    // Like the source control item: with updates waiting, a click syncs; otherwise it opens the menu.
    command("letscontinue.statusClick", () =>
      state.current?.linked && state.current.sync.incoming && !state.current.sync.lastError
        ? pullUpdates(lc, state)
        : openMenu({ lc, state, chats }),
    ),
    command("letscontinue.machines", () => openMachines(lc, (d: Device) => revokeMachine(lc, state, d))),
    command("letscontinue.setup", () => setUp(lc, state)),
    command("letscontinue.link", () => link(lc, state)),
    command("letscontinue.unlink", () => unlink(lc, state)),
    command("letscontinue.removeFromComputer", () => removeFromComputer(lc, state)),
    command("letscontinue.showRecoveryKey", () => recoveryKey(lc)),
    // Sync both ways; if other computers have chats for this one, bring them in too.
    command("letscontinue.syncNow", async () => {
      if (!(await syncNow(lc, state))) return;
      await chats.reload(false);
      if (state.current?.sync.incoming) await pullUpdates(lc, state);
    }),
    command("letscontinue.continueChat", async (arg?: unknown) => {
      const chat = asChat(arg) ?? (await pickChat(chats));
      if (chat) await continueChat(lc, state, chat);
    }),
    command("letscontinue.deleteChat", async (arg?: unknown) => {
      const chat = asChat(arg) ?? (await pickChat(chats));
      if (chat && (await deleteChat(lc, chat))) await chats.reload(false);
    }),
    command("letscontinue.exportAll", () => exportAll(lc)),
    command("letscontinue.projectRules", () => projectRules(lc)),
    command("letscontinue.openAccount", () => vscode.env.openExternal(vscode.Uri.parse(`${web}/account`))),
    command("letscontinue.addMachine", () => vscode.env.openExternal(vscode.Uri.parse(`${web}/docs#link`))),
    command("letscontinue.openDocs", () => vscode.env.openExternal(vscode.Uri.parse(`${web}/docs`))),
    vscode.workspace.onDidChangeConfiguration((e) => {
      if (e.affectsConfiguration("letscontinue")) {
        void vscode.window
          .showInformationMessage("Reload the window to apply the LetsContinue settings.", "Reload")
          .then((pick) => pick && vscode.commands.executeCommand("workbench.action.reloadWindow"));
      }
    }),
  );

  state.start();
}

/** Development overrides for lc's home, sync server and web site. Empty in normal use. */
function devEnvironment(config: vscode.WorkspaceConfiguration): Record<string, string> {
  const env: Record<string, string> = {};
  const set = (key: string, name: string) => {
    const v = config.get<string>(key)?.trim();
    if (v) env[name] = v.replace(/^~(?=\/)/, process.env.HOME ?? "~");
  };
  set("advanced.home", "LC_HOME");
  set("advanced.server", "LC_SERVER");
  set("advanced.web", "LC_WEB");
  return env;
}

export function deactivate(): void {}
