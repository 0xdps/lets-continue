import { accessSync, chmodSync, constants, existsSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";

/** The helper's file name. Helpers before 0.2.0 were installed as "lc"; that one is ignored. */
export const HELPER_NAME = "letscontinue";

/**
 * Which helper to run, in order: the letscontinue.binaryPath setting, a development copy in the
 * extension's bin/ (never part of a published package), then the helper LetsContinue installs in
 * ~/.lc/bin. The last is returned even when it isn't there yet: setting up installs it. PATH is
 * not searched.
 *
 * custom is true when lc is not the installed helper, so the extension doesn't offer to update it.
 */
export function findBinary(opts: { configured?: string; extensionPath: string; lcHome?: string }): { path: string; custom: boolean } {
  const installed = join(opts.lcHome || join(homedir(), ".lc"), "bin", HELPER_NAME);
  const dev = join(opts.extensionPath, "bin", HELPER_NAME);
  const pick = opts.configured ? opts.configured : existsSync(dev) ? dev : installed;
  if (existsSync(pick)) ensureExecutable(pick);
  return { path: pick, custom: pick !== installed };
}

/** Some tools unpack files without the executable bit. Restore it rather than fail later. */
function ensureExecutable(path: string): void {
  try {
    accessSync(path, constants.X_OK);
  } catch {
    try {
      chmodSync(path, 0o755);
    } catch {
      // Reported when lc is first run.
    }
  }
}
