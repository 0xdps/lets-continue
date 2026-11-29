import assert from "node:assert/strict";
import test from "node:test";
import { API_VERSION, MIN_HELPER_VERSION, checkHelper, compareVersions } from "../src/compat.ts";

test("a helper with the same api version and a recent enough version is accepted", () => {
  assert.equal(checkHelper({ api: API_VERSION, version: MIN_HELPER_VERSION }, "/x/lc", false), undefined);
  assert.equal(checkHelper({ api: API_VERSION, version: "dev" }, "/x/letscontinue", true), undefined, "a development build chosen on purpose passes");
});

test("a helper with a newer api asks for an extension update", () => {
  assert.equal(checkHelper({ api: API_VERSION + 1, version: "9.0.0" }, "/x/lc", false)?.code, "extension_too_old");
});

test("an installed development build is a leftover, not a release", () => {
  assert.equal(checkHelper({ api: API_VERSION, version: "dev" }, "/Users/me/.lc/bin/letscontinue", false)?.code, "helper_too_old");
});

test("an older or unknown helper asks for a helper update", () => {
  assert.equal(checkHelper({ api: API_VERSION - 1, version: "0.1.0" }, "/x/lc", false)?.code, "helper_too_old");
  assert.equal(checkHelper({ version: "0.1.0" }, "/x/lc", false)?.code, "helper_too_old", "no api version");
  assert.equal(checkHelper({ api: API_VERSION, version: "0.0.9" }, "/x/lc", false)?.code, "helper_too_old", "below the minimum");
  const custom = checkHelper({ api: API_VERSION - 1 }, "/Users/me/lc", true);
  assert.match(custom?.message ?? "", /\/Users\/me\/lc .*letscontinue\.binaryPath/);
});

test("versions compare like releases", () => {
  assert.ok(compareVersions("0.2.0", "0.1.9") > 0);
  assert.ok(compareVersions("0.10.0", "0.9.0") > 0);
  assert.equal(compareVersions("1.2.3", "1.2.3"), 0);
  assert.ok(compareVersions("1.0.0-rc.1", "1.0.0") < 0);
  assert.ok(compareVersions("dev", "0.0.1") < 0);
});
