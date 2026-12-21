"use strict";

const assert = require("node:assert/strict");
const { test } = require("node:test");
const { compareTags, platform } = require("./index.js");

test("compareTags orders by semver, not lexically", () => {
  const tags = ["v1.10.0", "v1.2.0", "v1.2.10", "v1.2.9"].sort(compareTags);
  assert.deepEqual(tags, ["v1.2.0", "v1.2.9", "v1.2.10", "v1.10.0"]);
});

test("platform maps node names to Go names", () => {
  const p = platform();
  assert.match(p.goos, /^(linux|darwin|windows)$/);
  assert.match(p.goarch, /^(amd64|arm64)$/);
  assert.equal(p.exe, p.goos === "windows" ? ".exe" : "");
});
