import * as vscode from "vscode";
import type { Chat, Device, State } from "./contract";
import type { Lc } from "./lc";
import type { StateStore } from "./state";
import type { ChatStore } from "./chats";
import { ago } from "./time";
import { thisEditor } from "./editor";

const EDITOR_NAMES: Record<Chat["editor"], string> = { cursor: "Cursor", vscode: "VS Code" };
const RECENT = 5;

type Action = () => unknown;

interface Item extends vscode.QuickPickItem {
  run?: Action;
  chat?: Chat;
}

const separator = (label: string): Item => ({ label, kind: vscode.QuickPickItemKind.Separator });

const DELETE_BUTTON: vscode.QuickInputButton = { iconPath: new vscode.ThemeIcon("trash"), tooltip: "Delete LetsContinue's copy" };

export interface MenuDeps {
  lc: Lc | undefined;
  state: StateStore;
  chats: ChatStore;
  /** The version of a newer helper that can be installed, if any. */
  helperUpdate: () => string | undefined;
}

/**
 * The popup behind the status bar item: recent chats first (type to search all of them), then
 * the few things a person manages. Opens at once with what is known and fills in as it loads.
 */
export async function openMenu({ state, chats, helperUpdate }: MenuDeps): Promise<void> {
  const qp = vscode.window.createQuickPick<Item>();
  qp.title = "LetsContinue";
  qp.matchOnDescription = true;
  qp.matchOnDetail = true;

  const render = () => {
    const s = state.current;
    const searching = qp.value.trim().length > 0;
    qp.placeholder = s?.agent.installed ? "Search your chats to continue one here" : "LetsContinue isn't set up yet";
    qp.items = buildItems(s, state, chats, searching, helperUpdate());
  };

  render();
  qp.busy = true;
  qp.onDidChangeValue(render);
  qp.onDidTriggerItemButton(async (e) => {
    if (e.item.chat) {
      qp.hide();
      await vscode.commands.executeCommand("letscontinue.deleteChat", e.item.chat);
    }
  });
  qp.onDidAccept(() => {
    const item = qp.selectedItems[0];
    qp.hide();
    if (item?.chat) void vscode.commands.executeCommand("letscontinue.continueChat", item.chat);
    else void item?.run?.();
  });
  qp.onDidHide(() => qp.dispose());
  qp.show();

  await state.refresh();
  render();
  await chats.reload(true);
  qp.busy = false;
  render();
}

function buildItems(s: State | undefined, state: StateStore, chats: ChatStore, searching: boolean, helperUpdate: string | undefined): Item[] {
  const cmd = (id: string, ...args: unknown[]) => () => vscode.commands.executeCommand(id, ...args);

  if (state.problem?.code === "not_installed") {
    return [
      {
        label: "$(rocket) Set Up LetsContinue",
        detail: "Save your AI chats and continue them on your other computers. Installs a small helper from LetsContinue's GitHub releases.",
        run: cmd("letscontinue.setup"),
      },
      { label: "$(checklist) Setup Checklist", run: cmd("letscontinue.gettingStarted") },
      { label: "$(info) How it works", run: cmd("letscontinue.openDocs") },
    ];
  }
  if (state.problem?.code === "helper_too_old") {
    return [{ label: "$(arrow-circle-up) Update the LetsContinue helper", detail: state.problem.message, run: cmd("letscontinue.updateHelper") }];
  }
  if (state.problem?.code === "extension_too_old") {
    return [{ label: "$(arrow-circle-up) Update the LetsContinue extension", detail: state.problem.message, run: cmd("letscontinue.updateExtension") }];
  }
  if (!s) return [{ label: "$(loading~spin) Loading…" }];
  if (!s.agent.installed) {
    return [
      {
        label: "$(rocket) Set Up LetsContinue",
        detail: "Save your AI chats and continue them on your other computers. Adds a small background helper.",
        run: cmd("letscontinue.setup"),
      },
      { label: "$(info) How it works", run: cmd("letscontinue.openDocs") },
    ];
  }

  const items: Item[] = [];
  // Anything that needs the person comes first.
  if (!s.agent.running) {
    items.push({ label: "$(warning) Start the background helper", detail: "New chats aren't being saved while it's stopped.", run: cmd("letscontinue.setup") });
  }
  if (s.linked && s.sync.lastError) {
    items.push({ label: "$(error) Sync failed", detail: s.sync.lastError, run: cmd("letscontinue.syncNow") });
  }
  if (s.linked && s.sync.heldForUpdate) {
    const n = s.sync.heldForUpdate;
    items.push({
      label: "$(arrow-circle-up) Update the LetsContinue helper",
      detail: `${n} ${n === 1 ? "item" : "items"} from your other computers were saved by a newer version. Update to get them.`,
      run: cmd("letscontinue.updateHelper"),
    });
  } else if (helperUpdate) {
    items.push({
      label: `$(arrow-circle-up) Update the helper to ${helperUpdate}`,
      detail: `You have ${s.version}. Installs it from LetsContinue's GitHub releases.`,
      run: cmd("letscontinue.updateHelper"),
    });
  }
  if (s.linked && s.sync.incoming) {
    items.push({
      label: `$(cloud-download) Sync ${s.sync.incoming} ${s.sync.incoming === 1 ? "chat" : "chats"} from your other computers`,
      detail: "Brings them in and restarts the editor once.",
      run: cmd("letscontinue.pull"),
    });
  }
  if (!s.linked) {
    items.push({
      label: "$(link) Link This Machine",
      detail: "Sign in to sync chats between your computers, end-to-end encrypted.",
      run: cmd("letscontinue.link"),
    });
  }

  const { here, other } = chats.split();
  if (searching) {
    // While typing, every chat is searchable.
    if (here.length) items.push(separator("This project"), ...here.map(chatItem));
    if (other.length) items.push(separator("Other projects"), ...other.map(chatItem));
  } else {
    if (here.length) items.push(separator("Continue in this project"), ...here.slice(0, RECENT).map(chatItem));
    const recent = other.slice(0, here.length ? 3 : RECENT);
    if (recent.length) items.push(separator(here.length ? "Recent elsewhere" : "Recent chats"), ...recent.map(chatItem));
    const total = here.length + other.length;
    if (total === 0) items.push({ label: "$(comment-discussion) No chats yet", detail: "They appear here after your first conversation in Cursor or VS Code." });
    else if (total > RECENT) items.push({ label: `$(search) All ${total} chats…`, run: cmd("letscontinue.continueChat") });
  }
  if (searching) return items;

  items.push(separator(s.linked ? syncLine(s) : "On this computer"));
  if (s.linked) {
    items.push({ label: "$(sync) Sync Now", run: cmd("letscontinue.syncNow") });
    items.push({ label: "$(vm) Machines", description: "see and revoke linked computers", run: cmd("letscontinue.machines") });
  }
  items.push({ label: "$(shield) Choose What Syncs", description: savedLine(s), run: cmd("letscontinue.projectRules") });
  items.push({ label: "$(ellipsis) More", run: cmd("letscontinue.more") });
  return items;
}

function chatItem(c: Chat): Item {
  const where = c.location === "local" || c.originIsMe ? "" : `from ${c.origin || "the cloud"}`;
  const editor = c.editor !== thisEditor() ? EDITOR_NAMES[c.editor] : "";
  return {
    label: `${c.supported ? (c.location === "cloud" ? "$(cloud)" : "$(comment-discussion)") : "$(warning)"} ${c.title || "Untitled chat"}`,
    description: [c.project, where, editor, ago(c.updatedAt)].filter(Boolean).join(" · "),
    chat: c,
    buttons: [DELETE_BUTTON],
  };
}

function syncLine(s: State): string {
  if (s.sync.lastError) return "Sync";
  return s.sync.lastSyncAt ? `Synced ${ago(s.sync.lastSyncAt)}` : "Not synced yet";
}

function savedLine(s: State): string {
  const parts = [`${s.chats.captured} saved`];
  if (s.chats.localOnly) parts.push(`${s.chats.localOnly} kept local`);
  if (s.chats.blockedSecret) parts.push(`${s.chats.blockedSecret} held back for secrets`);
  return parts.join(" · ");
}

/** Less frequent actions, one level down. */
export async function openMore(state: StateStore): Promise<void> {
  const s = state.current;
  const cmd = (id: string) => () => vscode.commands.executeCommand(id);
  const items: Item[] = [];
  if (s?.linked) {
    items.push({ label: "$(key) Show Recovery Key", run: cmd("letscontinue.showRecoveryKey") });
    items.push({ label: "$(globe) Open Account Page", run: cmd("letscontinue.openAccount") });
  }
  items.push({ label: "$(desktop-download) Export All Chats…", run: cmd("letscontinue.exportAll") });
  items.push({ label: "$(checklist) Setup Checklist", run: cmd("letscontinue.gettingStarted") });
  items.push({ label: "$(book) Help", run: cmd("letscontinue.openDocs") });
  items.push(separator(""));
  if (s?.linked) items.push({ label: "$(debug-disconnect) Unlink This Machine", run: cmd("letscontinue.unlink") });
  if (s?.agent.installed) items.push({ label: "$(trash) Remove from This Computer", run: cmd("letscontinue.removeFromComputer") });
  const pick = await vscode.window.showQuickPick(items, { title: "LetsContinue" });
  await pick?.run?.();
}

/** Linked computers, with revoke. */
export async function openMachines(lc: Lc | undefined, revoke: (d: Device) => Promise<boolean>): Promise<void> {
  if (!lc) return;
  const qp = vscode.window.createQuickPick<Item & { device?: Device }>();
  qp.title = "Machines";
  qp.placeholder = "Computers linked to your account";
  qp.busy = true;
  const revokeButton: vscode.QuickInputButton = { iconPath: new vscode.ThemeIcon("circle-slash"), tooltip: "Revoke" };
  qp.buttons = [{ iconPath: new vscode.ThemeIcon("add"), tooltip: "Add another computer" }];
  qp.onDidTriggerButton(() => {
    qp.hide();
    void vscode.commands.executeCommand("letscontinue.addMachine");
  });
  qp.onDidTriggerItemButton(async (e) => {
    if (!e.item.device) return;
    qp.hide();
    await revoke(e.item.device);
  });
  qp.onDidAccept(() => qp.hide());
  qp.onDidHide(() => qp.dispose());
  qp.show();
  try {
    const devices = (await lc.devices()).filter((d) => !d.revokedAt);
    devices.sort((a, b) => Number(b.current) - Number(a.current) || (b.lastSeenAt ?? "").localeCompare(a.lastSeenAt ?? ""));
    qp.items = devices.map((d) => ({
      label: `${d.current ? "$(device-desktop)" : "$(vm)"} ${d.label}`,
      description: d.current ? "this computer" : d.lastSeenAt ? `seen ${ago(d.lastSeenAt)}` : "never synced",
      device: d,
      buttons: d.current ? [] : [revokeButton],
    }));
  } catch (err) {
    qp.items = [{ label: "$(error) Your machines couldn't be loaded", detail: err instanceof Error ? err.message : String(err) }];
  }
  qp.busy = false;
}

/** Every chat, searchable. Returns the one picked. */
export async function pickChat(chats: ChatStore): Promise<Chat | undefined> {
  const qp = vscode.window.createQuickPick<Item>();
  qp.title = "Continue a chat";
  qp.placeholder = "Search by title or project";
  qp.matchOnDescription = true;
  const fill = () => {
    const { here, other } = chats.split();
    qp.items = [
      ...(here.length ? [separator("This project"), ...here.map(chatItem)] : []),
      ...(other.length ? [separator(here.length ? "Other projects" : "All chats"), ...other.map(chatItem)] : []),
    ];
  };
  fill();
  qp.busy = true;
  const picked = new Promise<Chat | undefined>((resolve) => {
    qp.onDidAccept(() => {
      resolve(qp.selectedItems[0]?.chat);
      qp.hide();
    });
    qp.onDidTriggerItemButton(async (e) => {
      if (!e.item.chat) return;
      qp.hide();
      await vscode.commands.executeCommand("letscontinue.deleteChat", e.item.chat);
    });
    qp.onDidHide(() => {
      resolve(undefined);
      qp.dispose();
    });
  });
  qp.show();
  await chats.reload(true);
  fill();
  qp.busy = false;
  return picked;
}
