import assert from "node:assert/strict";
import { chmodSync, mkdtempSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { Lc, LcError } from "../src/lc.ts";
import { ago } from "../src/time.ts";

// A stand-in for lc: a Node script that answers like "lc api".
function fakeLc(body: string): string {
  const dir = mkdtempSync(join(tmpdir(), "fake-lc-"));
  const file = join(dir, "lc");
  writeFileSync(
    file,
    `#!/usr/bin/env node
const args = process.argv.slice(3);
const out = (v) => process.stdout.write(JSON.stringify(v) + "\\n");
${body}
`,
  );
  chmodSync(file, 0o755);
  return file;
}

test("call returns the JSON result", async () => {
  const lc = new Lc({ binary: fakeLc(`out({ api: 1, linked: true, args });`) });
  const res = await lc.call<{ linked: boolean; args: string[] }>(["state"]);
  assert.equal(res.linked, true);
  assert.deepEqual(res.args, ["state"]);
});

test("an error object becomes an LcError with its code", async () => {
  const lc = new Lc({ binary: fakeLc(`out({ error: { code: "not_linked", message: "Link first" } }); process.exit(1);`) });
  await assert.rejects(lc.devices(), (err: unknown) => err instanceof LcError && err.code === "not_linked" && err.message === "Link first");
});

test("a missing binary is reported as not_installed", async () => {
  const lc = new Lc({ binary: "/nonexistent/lc" });
  await assert.rejects(lc.state(), (err: unknown) => err instanceof LcError && err.code === "not_installed");
});

test("a missing workspace supplies the folder and target editor", async () => {
  const lc = new Lc({ binary: fakeLc(`out({ error: { code: "folder_unknown", message: "Open the folder", folder: "/work/repo", product: "Cursor" } });`) });
  await assert.rejects(lc.continueChat("abc"), (err: unknown) => err instanceof LcError && err.folder === "/work/repo" && err.product === "Cursor");
});

test("output that is not JSON is a failure with stderr's last line", async () => {
  const lc = new Lc({ binary: fakeLc(`process.stderr.write("panic: boom\\n"); process.exit(2);`) });
  await assert.rejects(lc.state(), (err: unknown) => err instanceof LcError && err.code === "failed" && err.message === "panic: boom");
});

test("environment overrides reach lc", async () => {
  const lc = new Lc({ binary: fakeLc(`out({ home: process.env.LC_HOME });`), env: { LC_HOME: "/tmp/lc-test" } });
  assert.equal((await lc.call<{ home: string }>(["state"])).home, "/tmp/lc-test");
});

test("continue passes its options as flags", async () => {
  const lc = new Lc({ binary: fakeLc(`out({ request: { id: "q_1" }, editorRunning: true, folder: "/x", folderReason: "", args });`) });
  const res = (await lc.continueChat("abc", { app: "Cursor", relaunch: "/Applications/Cursor.app" })) as unknown as { args: string[] };
  assert.deepEqual(res.args, ["continue", "abc", "--app", "Cursor", "--relaunch", "/Applications/Cursor.app"]);
});

test("pull can retry a single chat in a selected local folder", async () => {
  const lc = new Lc({ binary: fakeLc(`out({ args });`) });
  const res = (await lc.pull({ app: "Cursor", destination: { chat: "abc", folder: "/work/my repo" } })) as unknown as { args: string[] };
  assert.deepEqual(res.args, ["pull", "--app", "Cursor", "--chat", "abc", "--into", "/work/my repo"]);
});

test("link streams events and sends the recovery key when asked", async () => {
  const lc = new Lc({
    binary: fakeLc(`
out({ event: "code", url: "https://web/link?code=K7QM-4XPB", userCode: "K7QM-4XPB", expiresAt: null });
out({ event: "approved" });
out({ event: "needs_recovery_key" });
let input = "";
process.stdin.on("data", (d) => {
  input += d;
  if (!input.includes("\\n")) return;
  const key = input.trim();
  if (key !== "lc1-GOOD") { out({ event: "error", error: { code: "failed", message: "wrong key " + key } }); process.exit(1); }
  out({ event: "linked", userId: "U", deviceId: "dev_1", server: "s", alreadyLinked: false });
  process.exit(0);
});
`),
  });
  const seen: string[] = [];
  const session = lc.link({
    onCode: (url, code) => seen.push(`code ${code} ${url}`),
    onApproved: () => seen.push("approved"),
    askRecoveryKey: async (prev) => {
      seen.push(`ask ${prev ?? ""}`.trim());
      return "  lc1-GOOD  ";
    },
  });
  const res = await session.result;
  assert.equal(res.deviceId, "dev_1");
  assert.deepEqual(seen, ["code K7QM-4XPB https://web/link?code=K7QM-4XPB", "approved", "ask"]);
});

test("cancelling a link rejects with cancelled", async () => {
  const lc = new Lc({ binary: fakeLc(`out({ event: "code", url: "u", userCode: "C", expiresAt: null }); setInterval(() => {}, 1000);`) });
  const session = lc.link({ onCode: () => session.cancel(), onApproved: () => {}, askRecoveryKey: async () => undefined });
  await assert.rejects(session.result, (err: unknown) => err instanceof LcError && err.code === "cancelled");
});

test("ago reads like a person would say it", () => {
  const now = Date.parse("2026-11-27T12:00:00Z");
  assert.equal(ago("2026-11-27T11:59:30Z", now), "just now");
  assert.equal(ago("2026-11-27T11:30:00Z", now), "30 min ago");
  assert.equal(ago("2026-11-27T07:00:00Z", now), "5 h ago");
  assert.equal(ago("2026-11-26T08:00:00Z", now), "yesterday");
  assert.equal(ago(null, now), "");
});
