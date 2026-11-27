import * as vscode from "vscode";
import type { State } from "./contract";
import type { StateStore } from "./state";
import { ago } from "./time";

/**
 * One small icon on the status bar, like other assistants'. Hover shows a status card; click opens
 * the LetsContinue menu. It stays icon-only while everything works and says more only when
 * something needs the person.
 */
export class StatusItem implements vscode.Disposable {
  private readonly item = vscode.window.createStatusBarItem("letscontinue.status", vscode.StatusBarAlignment.Right, 100);
  private readonly sub: vscode.Disposable;

  constructor(state: StateStore) {
    this.item.name = "LetsContinue";
    this.item.command = "letscontinue.statusClick";
    this.sub = state.onDidChange(() => this.update(state));
    this.item.text = "$(letscontinue-logo)";
    this.item.show();
  }

  private update(state: StateStore): void {
    const s = state.current;
    let text = "$(letscontinue-logo)";
    let warn = false;
    if (state.problem?.code === "not_installed") {
      text = "$(warning) LetsContinue";
      warn = true;
    } else if (s && !s.agent.installed) {
      text = "$(letscontinue-logo) Set Up LetsContinue";
    } else if (s && !s.agent.running) {
      text = "$(warning) LetsContinue";
      warn = true;
    } else if (s?.linked && s.sync.lastError) {
      text = "$(letscontinue-logo) $(cloud-offline)";
      warn = true;
    } else if (s?.linked) {
      // Like source control: what other machines have for this one, and what this one hasn't sent.
      const counts = [s.sync.incoming && `${s.sync.incoming}↓`, s.sync.pendingChats && `${s.sync.pendingChats}↑`].filter(Boolean);
      if (counts.length) text = `$(letscontinue-logo) ${counts.join(" ")}`;
    }
    this.item.text = text;
    this.item.backgroundColor = warn ? new vscode.ThemeColor("statusBarItem.warningBackground") : undefined;
    this.item.tooltip = card(state, s);
  }

  dispose(): void {
    this.sub.dispose();
    this.item.dispose();
  }
}

/** The hover card: where things stand, and the two or three things worth doing from here. */
function card(state: StateStore, s: State | undefined): vscode.MarkdownString {
  const md = new vscode.MarkdownString("", true);
  md.isTrusted = { enabledCommands: commandIds };
  md.supportHtml = false;
  const line = (text: string) => md.appendMarkdown(`${text}\n\n`);
  const links = (...l: [string, string][]) => line(l.map(([label, id]) => `[${label}](command:${id})`).join(" · "));

  line("**LetsContinue**");
  if (state.problem?.code === "not_installed") {
    line("$(warning) The helper is missing from this installation. Reinstall the extension.");
    return md;
  }
  if (!s) {
    line("$(loading~spin) Checking…");
    return md;
  }
  if (!s.agent.installed) {
    line("Save your AI chats and continue them on your other computers.");
    links(["Set Up", "letscontinue.setup"]);
    return md;
  }
  if (!s.agent.running) {
    line("$(warning) The background helper isn't running, so new chats aren't being saved.");
    links(["Start It", "letscontinue.setup"]);
    return md;
  }
  if (!s.linked) {
    line(`$(device-desktop) Saving chats on this computer · ${s.chats.captured} saved`);
    line("Link this computer to continue chats on your others.");
    links(["Link This Machine", "letscontinue.link"], ["Open Menu", "letscontinue.menu"]);
    return md;
  }
  if (s.sync.lastError) {
    line(`$(cloud-offline) Sync failed: ${escape(s.sync.lastError)}`);
  } else if (s.sync.incoming) {
    line(`$(cloud-download) **${s.sync.incoming} ${s.sync.incoming === 1 ? "chat" : "chats"} from your other computers**`);
    md.appendMarkdown(
      s.sync.incomingChats
        .map((c) => `- ${escape(c.title || "Untitled chat")} · ${KIND[c.kind]}${c.from ? ` from ${escape(c.from)}` : ""}${c.at ? `, ${ago(c.at)}` : ""}`)
        .join("\n") + "\n\n",
    );
    if (s.sync.incoming > s.sync.incomingChats.length) line(`and ${s.sync.incoming - s.sync.incomingChats.length} more`);
  } else {
    line(`$(check) Up to date · synced ${s.sync.lastSyncAt ? ago(s.sync.lastSyncAt) : "soon"}${s.sync.pendingChats ? ` · ${s.sync.pendingChats} to send` : ""}`);
  }
  const held = [s.chats.localOnly && `${s.chats.localOnly} kept local`, s.chats.blockedSecret && `${s.chats.blockedSecret} held back for secrets`].filter(Boolean);
  line(`$(comment-discussion) ${s.chats.captured} chats saved${held.length ? ` · ${held.join(" · ")}` : ""}`);
  if (s.sync.incoming) {
    links(["Sync and Restart", "letscontinue.pull"], ["Open Menu", "letscontinue.menu"]);
  } else {
    links(["Continue a Chat", "letscontinue.continueChat"], ["Sync Now", "letscontinue.syncNow"], ["Open Menu", "letscontinue.menu"]);
  }
  return md;
}

const KIND = { new: "new", update: "updated", conflict: "changed on both" } as const;

const commandIds = ["letscontinue.setup", "letscontinue.link", "letscontinue.menu", "letscontinue.continueChat", "letscontinue.syncNow", "letscontinue.machines", "letscontinue.pull"];

function escape(s: string): string {
  return s.replace(/[\\`*_{}[\]()#+\-.!|<>]/g, "\\$&");
}
