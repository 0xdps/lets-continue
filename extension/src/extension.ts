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
import { HelperUpdates, configureHelper, updateHelper } from "./flows/helper";
import { initOnboarding, openSetupGuide, openSetupGuideOnce } from "./onboarding";
import { pullUpdates } from "./flows/pull";
import { deleteChat, exportAll, projectRules, recoveryKey, removeFromComputer, revokeMachine, syncNow, unlink } from "./flows/manage";

const DEFAULT_WEB = "https://letscontinue.app";

export function activate(context: vscode.ExtensionContext): void {
  initOnboarding(context);
  const config = vscode.workspace.getConfiguration("letscontinue");
  const env = devEnvironment(config);
  // The helper (lc) is not part of the extension: setting up downloads it from GitHub releases into
  // ~/.lc/bin, and the extension offers updates (flows/helper.ts).
  const binary = findBinary({ configured: config.get<string>("binaryPath") || undefined, extensionPath: context.extensionPath, lcHome: env.LC_HOME });
  const lc = new Lc({ binary: binary.path, env });
  configureHelper({ env, custom: binary.custom });

  const state = new StateStore(lc, binary.custom);
  const chats = new ChatStore(lc, state);
  const updates = new HelperUpdates(context, state);
  const helperUpdate = () => updates.available?.version;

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

  // If the background helper still runs an older lc than the one installed (its restart after an
  // update failed, say), set up again to restart it. Once per session.
  let updatedAgent = false;
  state.onDidChange(async (s) => {
    if (!s || binary.custom || updatedAgent || !s.agent.installed || !s.agent.version || s.agent.version === s.version) return;
    updatedAgent = true;
    try {
      await lc.install();
    } catch {
      // The status bar item reports a helper that is not running.
    }
    void state.refresh();
  });

  // The first time LetsContinue starts without being set up and linked, open the setup checklist.
  // It stays available as "LetsContinue: Getting Started".
  let checkedOnboarding = false;
  state.onDidChange(async (s) => {
    if (checkedOnboarding) return;
    const code = state.problem?.code;
    const notDone = s ? !s.agent.installed || !s.linked : code === "not_installed" || code === "helper_too_old";
    if (!s && !notDone) return; // still loading, or an error to show first
    checkedOnboarding = true;
    if (notDone) await openSetupGuideOnce();
  });

  const web = env.LC_WEB || DEFAULT_WEB;
  const command = (id: string, fn: (...args: any[]) => unknown) => vscode.commands.registerCommand(id, fn);
  const asChat = (arg: unknown): Chat | undefined => (arg && typeof arg === "object" && "id" in arg && "editor" in arg ? (arg as Chat) : undefined);

  context.subscriptions.push(
    state,
    updates,
    new StatusItem(state, helperUpdate),
    command("letscontinue.menu", () => openMenu({ lc, state, chats, helperUpdate })),
    command("letscontinue.more", () => openMore(state)),
    command("letscontinue.pull", () => pullUpdates(lc, state)),
    // Like the source control item: with chats waiting, a click syncs; otherwise it opens the menu.
    // When something needs installing or updating, the item says so and a click does it.
    command("letscontinue.statusClick", () => {
      const s = state.current;
      const code = state.problem?.code;
      if (code === "not_installed") return setUp(lc, state);
      if (code === "helper_too_old" || (s?.linked && s.sync.heldForUpdate && !s.sync.lastError)) return updateHelper(state, updates);
      if (code === "extension_too_old") return showExtension(context.extension.id);
      return s?.linked && s.sync.incoming && !s.sync.lastError ? pullUpdates(lc, state) : openMenu({ lc, state, chats, helperUpdate });
    }),
    command("letscontinue.updateHelper", () => updateHelper(state, updates)),
    command("letscontinue.gettingStarted", () => openSetupGuide()),
    command("letscontinue.updateExtension", () => showExtension(context.extension.id)),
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
  updates.start();
}

/** Opens this extension's page in the Extensions view, where an available update is offered. */
async function showExtension(id: string): Promise<void> {
  try {
    await vscode.commands.executeCommand("extension.open", id);
  } catch {
    await vscode.commands.executeCommand("workbench.extensions.search", `@id:${id}`);
  }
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
