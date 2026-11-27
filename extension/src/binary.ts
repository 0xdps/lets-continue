import { accessSync, chmodSync, constants, existsSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";

/**
 * Where to find lc, in order: an explicit setting, the copy shipped inside the extension, then the
 * copy "lc install" put in ~/.lc/bin. PATH is not searched: other tools are called lc too.
 */
export function findBinary(opts: { configured?: string; extensionPath: string; lcHome?: string }): string | undefined {
  const candidates = [
    opts.configured,
    join(opts.extensionPath, "bin", `${process.platform}-${process.arch}`, "lc"),
    join(opts.extensionPath, "bin", "lc"),
    join(opts.lcHome || join(homedir(), ".lc"), "bin", "lc"),
  ];
  const found = candidates.find((p): p is string => Boolean(p) && existsSync(p as string));
  if (found) ensureExecutable(found);
  return found;
}

/** Some tools unpack extensions without the executable bit. Restore it rather than fail later. */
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
