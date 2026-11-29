import assert from "node:assert/strict";
import { createHash, generateKeyPairSync, sign } from "node:crypto";
import { mkdtempSync, readFileSync, statSync } from "node:fs";
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { HelperError, downloadHelper, latestRelease, platformKey } from "../src/helper.ts";

// A stand-in for a GitHub release: the files at <base>/<name>, signed like the release workflow.
async function release(files: Record<string, Buffer | string>) {
  const server = createServer((req, res) => {
    const body = files[(req.url ?? "").slice(1)];
    if (body === undefined) {
      res.writeHead(404).end();
      return;
    }
    res.writeHead(200).end(body);
  });
  await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
  test.after(() => server.close());
  return `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
}

const keys = () => {
  const { privateKey, publicKey } = generateKeyPairSync("ed25519");
  return { privateKey, publicKey: publicKey.export({ type: "spki", format: "pem" }).toString() };
};

function signed(binary: Buffer, privateKey: ReturnType<typeof keys>["privateKey"], version = "0.2.0") {
  const sha256 = createHash("sha256").update(binary).digest("hex");
  const manifest = Buffer.from(
    JSON.stringify({ version, api: 1, assets: { "darwin-arm64": { name: "lc-darwin-arm64", sha256, size: binary.length } } }),
  );
  return { "lc-release.json": manifest, "lc-release.json.sig": sign(null, manifest, privateKey).toString("base64") + "\n", "lc-darwin-arm64": binary };
}

test("a signed release downloads, verifies and is executable", async () => {
  const k = keys();
  const binary = Buffer.from("#!/bin/sh\necho lc\n");
  const base = await release(signed(binary, k.privateKey));
  const rel = await latestRelease({ base, publicKey: k.publicKey });
  assert.equal(rel.version, "0.2.0");
  const dir = mkdtempSync(join(tmpdir(), "helper-"));
  const file = await downloadHelper({ base, publicKey: k.publicKey }, rel, "darwin-arm64", dir);
  assert.deepEqual(readFileSync(file), binary);
  assert.equal(statSync(file).mode & 0o777, 0o755);
});

test("a release signed with another key is refused", async () => {
  const base = await release(signed(Buffer.from("x"), keys().privateKey));
  await assert.rejects(latestRelease({ base, publicKey: keys().publicKey }), (e: HelperError) => e.code === "bad_signature");
});

test("an altered manifest is refused", async () => {
  const k = keys();
  const files = signed(Buffer.from("x"), k.privateKey);
  files["lc-release.json"] = Buffer.from(files["lc-release.json"].toString().replace("0.2.0", "9.9.9"));
  const base = await release(files);
  await assert.rejects(latestRelease({ base, publicKey: k.publicKey }), (e: HelperError) => e.code === "bad_signature");
});

test("a helper that doesn't match its signed checksum is not written", async () => {
  const k = keys();
  const files = signed(Buffer.from("the real helper"), k.privateKey);
  files["lc-darwin-arm64"] = Buffer.from("something else!");
  const base = await release(files);
  const rel = await latestRelease({ base, publicKey: k.publicKey });
  const dir = mkdtempSync(join(tmpdir(), "helper-"));
  await assert.rejects(downloadHelper({ base, publicKey: k.publicKey }, rel, "darwin-arm64", dir), (e: HelperError) => e.code === "checksum");
  assert.throws(() => statSync(join(dir, "lc")), "nothing may be written");
});

test("without a release key nothing is fetched", async () => {
  await assert.rejects(latestRelease({ base: "http://127.0.0.1:9", publicKey: "" }), (e: HelperError) => e.code === "no_key");
});

test("a missing release and an unsupported computer say so", async () => {
  const k = keys();
  const empty = await release({});
  await assert.rejects(latestRelease({ base: empty, publicKey: k.publicKey }), (e: HelperError) => e.code === "network");
  const base = await release(signed(Buffer.from("x"), k.privateKey));
  const rel = await latestRelease({ base, publicKey: k.publicKey });
  await assert.rejects(downloadHelper({ base, publicKey: k.publicKey }, rel, "darwin-x64", tmpdir()), (e: HelperError) => e.code === "unsupported");
  assert.equal(platformKey("linux", "x64"), undefined);
  assert.equal(platformKey("darwin", "arm64"), "darwin-arm64");
  assert.equal(platformKey("darwin", "x64"), "darwin-x64");
});
