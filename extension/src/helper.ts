// Finds, verifies and downloads the LetsContinue helper (lc) from the public repository's GitHub
// releases. No vscode import, so it can be tested with plain Node.
//
// A release has a manifest (lc-release.json) listing each helper's SHA-256, signed with the key in
// releaseKey.ts. Nothing is written or run unless the signature and the checksum both match.

import { createHash, createPublicKey, verify } from "node:crypto";
import { writeFile } from "node:fs/promises";
import { join } from "node:path";

/** Files of the newest helper release. GitHub resolves "latest" to the newest agent release. */
export const RELEASES = "https://github.com/0xdps/lets-continue/releases/latest/download";
// The manifest keeps the name it had when the helper was called lc: published extensions look for it.
export const MANIFEST = "lc-release.json";

export interface HelperAsset {
  name: string;
  sha256: string;
  size: number;
}

export interface HelperRelease {
  version: string;
  /** The "letscontinue api" version this helper speaks. */
  api: number;
  /** By platform: "darwin-arm64", "darwin-x64". */
  assets: Record<string, HelperAsset>;
}

export type HelperErrorCode = "no_key" | "network" | "bad_signature" | "bad_release" | "unsupported" | "checksum";

export class HelperError extends Error {
  readonly code: HelperErrorCode;
  constructor(code: HelperErrorCode, message: string) {
    super(message);
    this.code = code;
  }
}

export interface ReleaseSource {
  /** Where the release files are, without a trailing slash. */
  base: string;
  /** PEM public key the manifest must be signed with. */
  publicKey: string;
  fetch?: typeof fetch;
}

async function get(src: ReleaseSource, name: string): Promise<Buffer> {
  let res: Response;
  try {
    res = await (src.fetch ?? fetch)(`${src.base}/${name}`, { redirect: "follow" });
  } catch (err) {
    throw new HelperError("network", `Couldn't reach GitHub to get the LetsContinue helper: ${err instanceof Error ? err.message : String(err)}`);
  }
  if (!res.ok) throw new HelperError("network", `Couldn't download ${name} from GitHub (HTTP ${res.status}).`);
  return Buffer.from(await res.arrayBuffer());
}

/** Fetches the newest helper release and checks its signature. */
export async function latestRelease(src: ReleaseSource): Promise<HelperRelease> {
  if (!src.publicKey.trim()) {
    throw new HelperError("no_key", "This build of LetsContinue has no release key, so it can't verify a helper download.");
  }
  const [manifest, sig] = await Promise.all([get(src, MANIFEST), get(src, `${MANIFEST}.sig`)]);
  let ok = false;
  try {
    ok = verify(null, manifest, createPublicKey(src.publicKey), Buffer.from(sig.toString("utf8").trim(), "base64"));
  } catch {
    ok = false;
  }
  if (!ok) throw new HelperError("bad_signature", "The helper release isn't signed by LetsContinue, so it wasn't installed.");
  return parseRelease(manifest);
}

function parseRelease(raw: Buffer): HelperRelease {
  let m: unknown;
  try {
    m = JSON.parse(raw.toString("utf8"));
  } catch {
    throw new HelperError("bad_release", "The helper release description is damaged.");
  }
  const r = m as Partial<HelperRelease>;
  const assetsOk =
    r.assets &&
    typeof r.assets === "object" &&
    Object.values(r.assets).every((a) => a && typeof a.name === "string" && /^[\w.-]+$/.test(a.name) && /^[0-9a-f]{64}$/.test(a.sha256) && Number.isInteger(a.size));
  if (typeof r.version !== "string" || !/^\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$/.test(r.version) || !Number.isInteger(r.api) || !assetsOk) {
    throw new HelperError("bad_release", "The helper release description is incomplete.");
  }
  return r as HelperRelease;
}

/** The release asset key for this computer, or undefined where LetsContinue doesn't run. */
export function platformKey(platform: string = process.platform, arch: string = process.arch): string | undefined {
  if (platform !== "darwin") return undefined;
  if (arch === "arm64") return "darwin-arm64";
  if (arch === "x64") return "darwin-x64";
  return undefined;
}

/**
 * Downloads this computer's helper from a verified release into dir/letscontinue and returns its path. The
 * file is written only if its SHA-256 matches the signed manifest.
 */
export async function downloadHelper(src: ReleaseSource, release: HelperRelease, platform: string | undefined, dir: string): Promise<string> {
  const asset = platform ? release.assets[platform] : undefined;
  if (!asset) throw new HelperError("unsupported", "LetsContinue's helper isn't available for this computer. It runs on Macs with Apple silicon or Intel.");
  const data = await get(src, asset.name);
  const sum = createHash("sha256").update(data).digest("hex");
  if (sum !== asset.sha256 || data.length !== asset.size) {
    // Also what happens if a new release lands between reading the manifest and the download.
    throw new HelperError("checksum", "The downloaded helper doesn't match its signed release, so it wasn't installed. Try again.");
  }
  const file = join(dir, "letscontinue");
  await writeFile(file, data, { mode: 0o755 });
  return file;
}
