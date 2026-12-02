import * as vscode from "vscode";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { API_VERSION, compareVersions } from "../compat";
import { HelperError, RELEASES, downloadHelper, latestRelease, platformKey } from "../helper";
import type { HelperRelease, ReleaseSource } from "../helper";
import { Lc } from "../lc";
import { HELPER_RELEASE_KEY } from "../releaseKey";
import type { StateStore } from "../state";

// The helper (lc) is installed and updated from the public repository's GitHub releases, verified
// against the release key this extension carries. See helper.ts.

const source: ReleaseSource = { base: RELEASES, publicKey: HELPER_RELEASE_KEY };
const CHECK_EVERY_MS = 12 * 60 * 60 * 1000;
const FIRST_CHECK_MS = 30 * 1000;
const PROMPTED = "letscontinue.helperUpdatePrompted";

let env: Record<string, string> = {};
let custom = false;

/** Set once at activation: the environment lc runs with, and whether lc comes from a setting. */
export function configureHelper(opts: { env: Record<string, string>; custom: boolean }): void {
  env = opts.env;
  custom = opts.custom;
}

export type InstallResult = { ok: true; agentRunning: boolean; agentError?: string };

/**
 * Fetches the newest release and checks that this extension can use it. Shows what to do and
 * returns undefined when it can't.
 */
async function compatibleRelease(): Promise<HelperRelease | undefined> {
  const release = await latestRelease(source);
  if (release.api > API_VERSION) {
    const pick = await vscode.window.showWarningMessage(
      `The newest LetsContinue helper (${release.version}) needs a newer version of this extension. Update the extension first.`,
      "Update Extension",
    );
    if (pick) await vscode.commands.executeCommand("letscontinue.updateExtension");
    return undefined;
  }
  if (release.api < API_VERSION) {
    void vscode.window.showErrorMessage(
      `No LetsContinue helper for this extension has been published yet (the newest is ${release.version}). Please try again later.`,
    );
    return undefined;
  }
  return release;
}

/** Downloads, verifies and installs a release's helper. It replaces ~/.lc/bin/lc and restarts the background helper. */
async function installRelease(release: HelperRelease): Promise<InstallResult> {
  const dir = await mkdtemp(join(tmpdir(), "letscontinue-"));
  try {
    const file = await downloadHelper(source, release, platformKey(), dir);
    // The downloaded lc installs itself: it copies itself into ~/.lc/bin and sets up the hooks and
    // the background helper, exactly like setting up from a terminal.
    return await new Lc({ binary: file, env }).install();
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
}

/**
 * Installs the helper for the first time, as part of setting up. Returns undefined when it
 * couldn't, after telling the person why.
 */
export async function downloadAndInstall(progress: vscode.Progress<{ message?: string }>): Promise<InstallResult | undefined> {
  if (custom) {
    void vscode.window.showErrorMessage("The helper set in letscontinue.binaryPath doesn't exist. Fix or clear that setting.");
    return undefined;
  }
  progress.report({ message: "Downloading the helper from GitHub…" });
  const release = await compatibleRelease();
  if (!release) return undefined;
  progress.report({ message: `Installing helper ${release.version}…` });
  return installRelease(release);
}

/** The "Update Helper" command: installs the newest helper if it is newer than this one. */
export async function updateHelper(state: StateStore, updates: HelperUpdates): Promise<void> {
  if (custom) {
    void vscode.window.showInformationMessage("This editor uses the helper set in letscontinue.binaryPath. Update that one, or clear the setting.");
    return;
  }
  const installed = state.current?.version;
  try {
    const done = await vscode.window.withProgress(
      { location: vscode.ProgressLocation.Notification, title: "Updating the LetsContinue helper…" },
      async (progress) => {
        const release = await compatibleRelease();
        if (!release) return undefined;
        if (installed && installed !== "dev" && compareVersions(release.version, installed) <= 0 && !state.problem) {
          void vscode.window.showInformationMessage(`The LetsContinue helper is up to date (${installed}).`);
          return undefined;
        }
        progress.report({ message: `Installing ${release.version}…` });
        const res = await installRelease(release);
        return { release, res };
      },
    );
    if (!done) return;
    updates.clear();
    await state.refresh();
    if (!done.res.agentRunning) {
      void vscode.window.showErrorMessage(
        `The helper was updated to ${done.release.version}, but the background helper didn't start${done.res.agentError ? `: ${done.res.agentError}` : "."}`,
      );
      return;
    }
    void vscode.window.showInformationMessage(`LetsContinue helper updated to ${done.release.version}.`);
  } catch (err) {
    void vscode.window.showErrorMessage(`The LetsContinue helper couldn't be updated: ${helperMessage(err)}`);
  }
}

export function helperMessage(err: unknown): string {
  if (err instanceof HelperError) return err.message.replace(/\.$/, "");
  return (err instanceof Error ? err.message : String(err)).replace(/\.$/, "");
}

/**
 * Looks for a newer helper now and then. When there is one, it asks once per version and keeps
 * offering it in the hover card and the menu. It never updates without the person choosing to.
 */
export class HelperUpdates implements vscode.Disposable {
  /** A newer compatible helper, when there is one. */
  available: HelperRelease | undefined;
  private timers: NodeJS.Timeout[] = [];

  constructor(
    private readonly context: vscode.ExtensionContext,
    private readonly state: StateStore,
  ) {}

  start(): void {
    this.timers.push(setTimeout(() => void this.check(), FIRST_CHECK_MS));
    this.timers.push(setInterval(() => void this.check(), CHECK_EVERY_MS));
  }

  clear(): void {
    this.available = undefined;
    this.state.notify();
  }

  async check(): Promise<void> {
    const installed = this.state.current?.version;
    if (custom || !installed || installed === "dev") return;
    let release: HelperRelease;
    try {
      release = await latestRelease(source);
    } catch {
      return; // Offline or GitHub unreachable: try again later, quietly.
    }
    if (release.api !== API_VERSION || compareVersions(release.version, installed) <= 0) {
      if (this.available) this.clear();
      return;
    }
    this.available = release;
    this.state.notify();
    if (this.context.globalState.get<string>(PROMPTED) === release.version) return;
    await this.context.globalState.update(PROMPTED, release.version);
    const pick = await vscode.window.showInformationMessage(
      `A new LetsContinue helper is available: ${release.version} (you have ${installed}).`,
      "Update",
      "What's New",
      "Later",
    );
    if (pick === "Update") await vscode.commands.executeCommand("letscontinue.updateHelper");
    if (pick === "What's New") {
      void vscode.env.openExternal(vscode.Uri.parse(`https://github.com/0xdps/lets-continue/releases/tag/va-${release.version}`));
    }
  }

  dispose(): void {
    this.timers.forEach((t) => clearTimeout(t));
  }
}
