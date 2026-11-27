// Builds one VSIX per macOS architecture, each carrying its own lc helper.
//
//   node scripts/package.mjs                       both targets, into ../../dist
//   node scripts/package.mjs --target darwin-arm64 one target
//   node scripts/package.mjs --out /some/dir
//
// Needs Go. lc is built with the extension's version, so the extension can tell when the
// background helper is older than the one it ships and update it.
import { execFileSync } from "node:child_process";
import { mkdirSync, readFileSync, rmSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const agent = resolve(root, "../agent");
const { version } = JSON.parse(readFileSync(join(root, "package.json"), "utf8"));

const TARGETS = { "darwin-arm64": "arm64", "darwin-x64": "amd64" };

const args = process.argv.slice(2);
const flag = (name) => {
  const i = args.indexOf(name);
  return i >= 0 ? args[i + 1] : undefined;
};
const targets = flag("--target") ? [flag("--target")] : Object.keys(TARGETS);
const out = resolve(flag("--out") ?? join(root, "../../dist"));
for (const t of targets) {
  if (!TARGETS[t]) throw new Error(`unknown target ${t}; use one of ${Object.keys(TARGETS).join(", ")}`);
}

const run = (cmd, argv, opts = {}) => execFileSync(cmd, argv, { stdio: "inherit", ...opts });
const bin = (name) => join(root, "node_modules", ".bin", name);
const cleanBins = () => Object.keys(TARGETS).forEach((t) => rmSync(join(root, "bin", t), { recursive: true, force: true }));

mkdirSync(out, { recursive: true });
run(bin("tsc"), [], { cwd: root });
try {
  for (const target of targets) {
    // Only this target's helper may be in the package.
    cleanBins();
    console.log(`\nbuilding lc ${version} for ${target}`);
    // The same script the public source uses, so anyone can rebuild this exact binary.
    run(join(agent, "scripts", "build-lc.sh"), [TARGETS[target], version, join(root, "bin", target, "lc")]);
    const file = join(out, `letscontinue-${target}-${version}.vsix`);
    run(bin("vsce"), ["package", "--target", target, "--no-dependencies", "--skip-license", "--out", file], { cwd: root });
  }
} finally {
  cleanBins();
}
