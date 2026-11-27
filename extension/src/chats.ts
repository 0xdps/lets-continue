import * as vscode from "vscode";
import type { Chat } from "./contract";
import type { Lc } from "./lc";
import type { StateStore } from "./state";

/** The chats lc knows about: captured here, and listed from the cloud. Kept for the menu. */
export class ChatStore {
  private chats: Chat[] = [];
  private loading: Promise<Chat[]> | undefined;
  private lastCloud = 0;

  constructor(
    private readonly lc: Lc | undefined,
    private readonly state: StateStore,
  ) {}

  all(): Chat[] {
    return this.chats;
  }

  /**
   * Reloads the list. fromCloud also asks the server for chats from other machines, at most once
   * a minute, since the menu may be opened often.
   */
  reload(fromCloud: boolean): Promise<Chat[]> {
    this.loading ??= this.load(fromCloud).finally(() => (this.loading = undefined));
    return this.loading;
  }

  private async load(fromCloud: boolean): Promise<Chat[]> {
    const s = this.state.current;
    if (!this.lc || !s?.agent.installed) return (this.chats = []);
    const cloud = fromCloud && s.linked && Date.now() - this.lastCloud > 60_000;
    try {
      this.chats = (await this.lc.chats(cloud)).chats;
      if (cloud) this.lastCloud = Date.now();
    } catch {
      // Keep the last list. Lasting problems show on the status bar item.
    }
    return this.chats;
  }

  /** Chats grouped for display: this window's projects first, then everything else by recency. */
  split(): { here: Chat[]; other: Chat[] } {
    const open = new Set((vscode.workspace.workspaceFolders ?? []).map((f) => f.uri.fsPath));
    const hereProjects = new Set(this.chats.filter((c) => open.has(c.workspace)).map((c) => c.projectId || c.workspace));
    const here: Chat[] = [];
    const other: Chat[] = [];
    for (const c of this.chats) (hereProjects.has(c.projectId || c.workspace) ? here : other).push(c);
    return { here, other };
  }
}
