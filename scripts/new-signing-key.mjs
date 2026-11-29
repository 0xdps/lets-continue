// Creates the key pair that signs helper releases. Run it once.
//
//   node scripts/new-signing-key.mjs ~/letscontinue-agent-signing-key.pem
//
// The private key is written to the file you name (readable only by you) and never printed. The
// public key goes into extension/src/releaseKey.ts, so extensions built from then on accept
// releases signed with it. Then:
//
//   gh secret set AGENT_SIGNING_KEY < ~/letscontinue-agent-signing-key.pem
//
// and keep a backup of the file somewhere safe (a password manager). Losing it means a new key and
// an extension release before the next helper release; leaking it means the same, at once.
import { generateKeyPairSync } from "node:crypto";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const out = process.argv[2];
if (!out) {
  console.error("usage: node scripts/new-signing-key.mjs <private-key-file>");
  process.exit(2);
}
if (existsSync(out)) {
  console.error(`${out} already exists; not overwriting a key`);
  process.exit(1);
}
const { privateKey, publicKey } = generateKeyPairSync("ed25519");
writeFileSync(out, privateKey.export({ type: "pkcs8", format: "pem" }), { mode: 0o600 });

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const file = join(root, "extension/src/releaseKey.ts");
const pub = publicKey.export({ type: "spki", format: "pem" }).trim();
writeFileSync(file, readFileSync(file, "utf8").replace(/HELPER_RELEASE_KEY = `[^`]*`/, `HELPER_RELEASE_KEY = \`${pub}\``));
console.log(`private key: ${out} (keep it secret, back it up)`);
console.log(`public key written to ${file}`);
console.log(`next: gh secret set AGENT_SIGNING_KEY < ${out}`);
