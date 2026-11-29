// Writes and signs the manifest of a helper (lc) release: lc-release.json and lc-release.json.sig.
//
//   AGENT_SIGNING_KEY="$(cat key.pem)" node scripts/release-manifest.mjs <dir> <version>
//
// <dir> holds the built helpers, lc-darwin-arm64 and lc-darwin-x64. The extension downloads the
// manifest, checks its signature against the public key it carries (extension/src/releaseKey.ts)
// and then each helper against the SHA-256 listed here. This refuses to sign with a key the
// extension would not accept.
import { createHash, createPrivateKey, createPublicKey, sign, verify } from "node:crypto";
import { readFileSync, statSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const [dir, version] = process.argv.slice(2);
if (!dir || !/^\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$/.test(version ?? "")) {
  console.error("usage: node scripts/release-manifest.mjs <dir> <version>");
  process.exit(2);
}
const pem = process.env.AGENT_SIGNING_KEY;
if (!pem) {
  console.error("AGENT_SIGNING_KEY is not set");
  process.exit(1);
}

const apiSource = readFileSync(join(root, "agent/cmd/lc/apicmd.go"), "utf8");
const api = Number(/const apiVersion = (\d+)/.exec(apiSource)?.[1]);
if (!api) throw new Error("apiVersion not found in apicmd.go");

const ASSETS = { "darwin-arm64": "lc-darwin-arm64", "darwin-x64": "lc-darwin-x64" };
const assets = {};
for (const [platform, name] of Object.entries(ASSETS)) {
  const file = join(dir, name);
  assets[platform] = { name, sha256: createHash("sha256").update(readFileSync(file)).digest("hex"), size: statSync(file).size };
}
const manifest = Buffer.from(JSON.stringify({ version, api, assets }, null, 2) + "\n");

const privateKey = createPrivateKey(pem);
const signature = sign(null, manifest, privateKey);
const trusted = /HELPER_RELEASE_KEY = `([^`]*)`/.exec(readFileSync(join(root, "extension/src/releaseKey.ts"), "utf8"))?.[1].trim();
if (!trusted || !verify(null, manifest, createPublicKey(trusted), signature)) {
  console.error("AGENT_SIGNING_KEY does not match the public key in extension/src/releaseKey.ts: the extension would refuse this release.");
  process.exit(1);
}
writeFileSync(join(dir, "lc-release.json"), manifest);
writeFileSync(join(dir, "lc-release.json.sig"), signature.toString("base64") + "\n");
console.log(`signed lc-release.json for ${version} (api ${api})`);
