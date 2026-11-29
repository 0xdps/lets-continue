// Packages the extension into one VSIX for every Mac.
//
//   node scripts/package.mjs              into ../../dist
//   node scripts/package.mjs --out /some/dir
//
// The helper (letscontinue) is not inside: setting up downloads it from the public repository's GitHub
// releases, signed with the key in src/releaseKey.ts. bin/ holds a development copy at most and is
// left out of the package.
import { execFileSync } from "node:child_process";
import { mkdirSync, readFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const { version } = JSON.parse(readFileSync(join(root, "package.json"), "utf8"));

const args = process.argv.slice(2);
const i = args.indexOf("--out");
const out = resolve(i >= 0 ? args[i + 1] : join(root, "../dist"));

const bin = (name) => join(root, "node_modules", ".bin", name);
mkdirSync(out, { recursive: true });
execFileSync(bin("tsc"), [], { cwd: root, stdio: "inherit" });
const file = join(out, `letscontinue-${version}.vsix`);
execFileSync(bin("vsce"), ["package", "--no-dependencies", "--skip-license", "--out", file], { cwd: root, stdio: "inherit" });
