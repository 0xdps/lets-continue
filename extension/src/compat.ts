// Whether the extension and the helper (lc) it runs can work together. No vscode import, so it can
// be tested with plain Node.
//
// They are installed and updated separately: the extension from the marketplace, the helper from
// GitHub releases (see helper.ts). Two things must match: the "letscontinue api" version, and a minimum
// helper version for what this extension relies on.

/**
 * The "letscontinue api" version this extension understands. It matches apiVersion in
 * agent/cmd/lc/apicmd.go, which changes only when a shape changes in a way older readers
 * would get wrong. Adding a field does not change it.
 */
export const API_VERSION = 2;

/** The oldest helper this extension works with. Raise it when the extension starts to rely on newer helper behaviour. */
export const MIN_HELPER_VERSION = "0.2.0";

export type Mismatch = { code: "helper_too_old" | "extension_too_old"; message: string };

/**
 * Checks a running helper against this extension. custom: the helper comes from the
 * letscontinue.binaryPath setting rather than the one LetsContinue installs.
 */
export function checkHelper(helper: { api?: unknown; version?: unknown }, binary: string, custom: boolean): Mismatch | undefined {
  const api = helper.api;
  const version = typeof helper.version === "string" ? helper.version : "";
  if (typeof api === "number" && api > API_VERSION) {
    return { code: "extension_too_old", message: "The LetsContinue helper on this computer is newer than this extension. Update the extension." };
  }
  // A development build reports "dev". It is taken as it is only when it was chosen on purpose (a
  // setting or a development copy); an installed one is a leftover and is replaced by a release.
  const dev = version === "dev";
  const tooOld = api !== API_VERSION || (dev ? !custom : compareVersions(version, MIN_HELPER_VERSION) < 0);
  if (!tooOld) return undefined;
  if (custom) {
    return {
      code: "helper_too_old",
      message: `The helper at ${binary} (from the letscontinue.binaryPath setting) is too old for this extension. Update it, or clear the setting to use the helper LetsContinue installs.`,
    };
  }
  return { code: "helper_too_old", message: "The LetsContinue helper on this computer is too old for this extension. Update the helper." };
}

function parseVersion(v: string): { core: number[]; pre: string } | undefined {
  const m = /^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.]+))?$/.exec(v.trim());
  if (!m) return undefined;
  return { core: [Number(m[1]), Number(m[2]), Number(m[3])], pre: m[4] ?? "" };
}

/**
 * Compares two versions: negative if a is older, 0 if equal, positive if newer. A version that
 * doesn't parse (such as "dev") sorts below every release.
 */
export function compareVersions(a: string, b: string): number {
  const pa = parseVersion(a);
  const pb = parseVersion(b);
  if (!pa || !pb) return (pa ? 1 : 0) - (pb ? 1 : 0);
  for (let i = 0; i < 3; i++) {
    if (pa.core[i] !== pb.core[i]) return pa.core[i] - pb.core[i];
  }
  if (pa.pre === pb.pre) return 0;
  if (!pa.pre) return 1; // a release is newer than its pre-releases
  if (!pb.pre) return -1;
  return pa.pre < pb.pre ? -1 : 1;
}
