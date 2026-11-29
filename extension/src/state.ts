import * as vscode from "vscode";
import { checkHelper } from "./compat";
import type { State } from "./contract";
import { Lc, LcError } from "./lc";

const POLL_MS = 30_000;

/**
 * Keeps the latest "letscontinue api state" and publishes it as context keys, so menus and welcome views can
 * follow it. Polls quietly; refreshes at once after an action or when the window regains focus.
 */
export class StateStore implements vscode.Disposable {
  private readonly emitter = new vscode.EventEmitter<State | undefined>();
  readonly onDidChange = this.emitter.event;
  current: State | undefined;
  /**
   * Why state could not be read: "not_installed" when the helper isn't installed yet,
   * "helper_too_old" or "extension_too_old" when the two can't work together, or another error code.
   */
  problem: LcError | undefined;
  private timer: NodeJS.Timeout | undefined;
  private inflight: Promise<void> | undefined;
  private readonly subs: vscode.Disposable[] = [];

  /** custom: lc comes from the letscontinue.binaryPath setting (or a development copy). */
  constructor(
    private readonly lc: Lc | undefined,
    private readonly custom = false,
  ) {
    this.subs.push(
      vscode.window.onDidChangeWindowState((s) => {
        if (s.focused) void this.refresh();
      }),
    );
  }

  start(): void {
    void this.refresh();
    this.timer = setInterval(() => void this.refresh(), POLL_MS);
  }

  refresh(): Promise<void> {
    this.inflight ??= this.load().finally(() => (this.inflight = undefined));
    return this.inflight;
  }

  private async load(): Promise<void> {
    if (!this.lc) {
      this.problem = new LcError("not_installed", "The LetsContinue helper is missing");
      this.current = undefined;
    } else {
      try {
        const s = await this.lc.state();
        const mismatch = checkHelper(s, this.lc.binary, this.custom);
        this.problem = mismatch ? new LcError(mismatch.code, mismatch.message) : undefined;
        this.current = mismatch ? undefined : s;
      } catch (err) {
        this.problem = err instanceof LcError ? err : new LcError("failed", String(err));
        this.current = undefined;
      }
    }
    const s = this.current;
    await Promise.all([
      vscode.commands.executeCommand("setContext", "letscontinue.missing", this.problem?.code === "not_installed"),
      vscode.commands.executeCommand("setContext", "letscontinue.installed", Boolean(s?.agent.installed)),
      vscode.commands.executeCommand("setContext", "letscontinue.linked", Boolean(s?.linked)),
    ]);
    this.emitter.fire(s);
  }

  /** Tells listeners to redraw, for changes kept outside this store (such as an available update). */
  notify(): void {
    this.emitter.fire(this.current);
  }

  dispose(): void {
    if (this.timer) clearInterval(this.timer);
    this.emitter.dispose();
    this.subs.forEach((d) => d.dispose());
  }
}
