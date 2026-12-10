// Runs "letscontinue api" and turns its output into typed results. No vscode import, so it can be tested
// with plain Node.

import { spawn } from "node:child_process";
import type { ChildProcess } from "node:child_process";
import type { ContinueResult, Chat, Device, Incoming, LinkEvent, Policy, PullResult, RestoreRequest, State, SyncResult } from "./contract";

const NOT_INSTALLED = "The LetsContinue helper isn't installed on this computer yet. Choose Set Up LetsContinue.";

export class LcError extends Error {
  readonly code: string;
  readonly folder?: string;
  readonly product?: string;

  constructor(code: string, message: string, destination?: { folder?: string; product?: string }) {
    super(message);
    this.code = code;
    this.folder = destination?.folder;
    this.product = destination?.product;
  }
}

export interface LcOptions {
  binary: string;
  /** Extra environment, for example LC_HOME or LC_SERVER in development. */
  env?: Record<string, string>;
  /** Milliseconds before a call is abandoned. Link is not limited. */
  timeoutMs?: number;
}

export interface LinkHandlers {
  onCode(url: string, userCode: string): void;
  onApproved(): void;
  /** Return the recovery key, or undefined to stop linking. */
  askRecoveryKey(previousError: string | undefined): PromiseLike<string | undefined>;
}

export interface LinkSession {
  result: Promise<Extract<LinkEvent, { event: "linked" }>>;
  cancel(): void;
}

// Plain fields rather than constructor parameter properties, so Node can run this file directly.
export class Lc {
  private readonly opts: LcOptions;
  constructor(opts: LcOptions) {
    this.opts = opts;
  }

  /** The lc this runs. */
  get binary(): string {
    return this.opts.binary;
  }

  private spawn(args: string[]): ChildProcess {
    return spawn(this.opts.binary, ["api", ...args], {
      env: { ...process.env, ...this.opts.env },
      stdio: ["pipe", "pipe", "pipe"],
    });
  }

  /** Runs one operation and returns its JSON result, or throws LcError. */
  call<T>(args: string[], timeoutMs = this.opts.timeoutMs ?? 120_000): Promise<T> {
    return new Promise((resolve, reject) => {
      let child: ChildProcess;
      try {
        child = this.spawn(args);
      } catch (err) {
        reject(new LcError("not_installed", `LetsContinue could not start: ${String(err)}`));
        return;
      }
      child.stdin?.end();
      let out = "";
      let err = "";
      child.stdout?.on("data", (d: Buffer) => (out += d.toString()));
      child.stderr?.on("data", (d: Buffer) => (err += d.toString()));
      const timer = setTimeout(() => {
        child.kill();
        reject(new LcError("timeout", "LetsContinue did not answer in time"));
      }, timeoutMs);
      child.on("error", (e: NodeJS.ErrnoException) => {
        clearTimeout(timer);
        reject(e.code === "ENOENT" ? new LcError("not_installed", NOT_INSTALLED) : new LcError("failed", `LetsContinue could not start: ${e.message}`));
      });
      child.on("close", (code) => {
        clearTimeout(timer);
        const line = lastJSONLine(out);
        if (!line) {
          reject(new LcError("failed", (err.trim() || `the LetsContinue helper exited with code ${code}`).split("\n").pop() ?? "the LetsContinue helper failed"));
          return;
        }
        if (line.error) {
          const e = line.error as { code?: string; message?: string; folder?: string; product?: string };
          reject(new LcError(e.code ?? "failed", e.message ?? "the LetsContinue helper failed", e));
          return;
        }
        resolve(line as T);
      });
    });
  }

  state = () => this.call<State>(["state"]);
  install = () => this.call<{ ok: true; agentRunning: boolean; agentError?: string }>(["install"]);
  uninstall = () => this.call<{ ok: true }>(["uninstall"]);
  unlink = (forgetKey = false) =>
    this.call<{ ok: true; wasLinked: boolean; warning: string }>(forgetKey ? ["unlink", "--forget-key"] : ["unlink"]);
  recoveryKey = async () => (await this.call<{ recoveryKey: string }>(["key"])).recoveryKey;
  devices = async () => (await this.call<{ devices: Device[] }>(["devices"])).devices;
  revoke = (id: string) => this.call<{ ok: true; self: boolean }>(["revoke", id]);
  sync = () => this.call<SyncResult>(["sync"]);
  chats = (refresh = false) => this.call<{ chats: Chat[]; warning: string }>(refresh ? ["chats", "--refresh"] : ["chats"]);
  cancel = (id: string) => this.call<{ request: RestoreRequest }>(["cancel", id]);
  dismiss = (id: string) => this.call<{ ok: true }>(["dismiss", id]);
  undo = (restoreId: string) => this.call<{ ok: true }>(["undo", restoreId]);
  deleteChat = (id: string, localOnly = false) =>
    this.call<{ ok: true; title: string; cloud: boolean }>(localOnly ? ["delete", id, "--local-only"] : ["delete", id]);
  exportTo = (dir: string) => this.call<{ dir: string; sessions: number; events: number; chats: number }>(["export", dir]);
  policy = () => this.call<Policy>(["policy"]);
  setRule = (verb: "exclude" | "local-only" | "remove", rule: string) => this.call<Policy>(["policy-set", verb, rule]);

  incoming = async (refresh = false) =>
    (await this.call<{ incoming: Incoming[]; warning: string }>(refresh ? ["incoming", "--refresh"] : ["incoming"])).incoming;

  /** Downloads every incoming chat and queues writing it. Downloads can be large, so it may take minutes. */
  pull(opts: { app?: string; relaunch?: string; destination?: { chat: string; folder: string } } = {}): Promise<PullResult> {
    const args = ["pull"];
    if (opts.app) args.push("--app", opts.app);
    if (opts.relaunch) args.push("--relaunch", opts.relaunch);
    if (opts.destination) args.push("--chat", opts.destination.chat, "--into", opts.destination.folder);
    return this.call<PullResult>(args, 15 * 60_000);
  }

  continueChat(id: string, opts: { app?: string; into?: string; relaunch?: string } = {}): Promise<ContinueResult> {
    const args = ["continue", id];
    if (opts.app) args.push("--app", opts.app);
    if (opts.into) args.push("--into", opts.into);
    if (opts.relaunch) args.push("--relaunch", opts.relaunch);
    return this.call<ContinueResult>(args);
  }

  /** Starts linking. Events arrive as the person approves in the browser. */
  link(handlers: LinkHandlers, args: string[] = []): LinkSession {
    const child = this.spawn(["link", ...args]);
    let cancelled = false;
    const result = new Promise<Extract<LinkEvent, { event: "linked" }>>((resolve, reject) => {
      let buffer = "";
      let settled = false;
      const done = (fn: () => void) => {
        if (!settled) {
          settled = true;
          fn();
        }
      };
      const handle = async (ev: LinkEvent) => {
        switch (ev.event) {
          case "code":
            handlers.onCode(ev.url, ev.userCode);
            break;
          case "approved":
            handlers.onApproved();
            break;
          case "needs_recovery_key": {
            const key = await handlers.askRecoveryKey(ev.error);
            child.stdin?.write(`${key?.trim() ?? ""}\n`);
            break;
          }
          case "linked":
            done(() => resolve(ev));
            break;
          case "error":
            done(() => reject(new LcError(ev.error.code, ev.error.message)));
            break;
        }
      };
      child.stdout?.on("data", (d: Buffer) => {
        buffer += d.toString();
        let nl: number;
        while ((nl = buffer.indexOf("\n")) >= 0) {
          const line = buffer.slice(0, nl).trim();
          buffer = buffer.slice(nl + 1);
          if (!line) continue;
          try {
            void handle(JSON.parse(line) as LinkEvent);
          } catch {
            // not JSON: ignore
          }
        }
      });
      child.on("error", (e: NodeJS.ErrnoException) =>
        done(() => reject(e.code === "ENOENT" ? new LcError("not_installed", NOT_INSTALLED) : new LcError("failed", e.message))),
      );
      child.on("close", () =>
        done(() =>
          reject(cancelled ? new LcError("cancelled", "Linking was cancelled") : new LcError("failed", "Linking stopped unexpectedly")),
        ),
      );
    });
    return {
      result,
      cancel: () => {
        cancelled = true;
        child.kill();
      },
    };
  }
}

function lastJSONLine(out: string): Record<string, unknown> | undefined {
  const lines = out.trim().split("\n").reverse();
  for (const line of lines) {
    try {
      const v = JSON.parse(line) as unknown;
      if (v && typeof v === "object") return v as Record<string, unknown>;
    } catch {
      // keep looking
    }
  }
  return undefined;
}
