import assert from "node:assert/strict";
import test from "node:test";
import { allowsCapture, DEFAULT_RULES, parseRules } from "../extension/capture-rules.js";

test("takeover uses the download filename and accepts multiple-part extensions", () => {
  const rules = parseRules({ ...DEFAULT_RULES, extensions: ".zip tar.gz" });
  assert.equal(allowsCapture(rules, "report.ZIP", ["https://example.com/api/download?id=2"]), true);
  assert.equal(allowsCapture(rules, "", ["https://example.com/archive.tar.gz?hash=abc"]), true);
  assert.equal(allowsCapture(rules, "report.pdf", ["https://example.com/archive.zip"]), false);
  assert.equal(allowsCapture(parseRules({ ...DEFAULT_RULES, extensions: "" }), "report.zip", ["https://example.com/download"]), false);
});

test("exclusions cover the referrer and both sides of a redirect", () => {
  const rules = parseRules({ extensions: "*", excludedSites: "*.private.example", excludedAddresses: "https://cdn.example/blocked/*" });
  assert.equal(allowsCapture(rules, "a.zip", ["https://repo.example/a.zip"], "https://sub.private.example/"), false);
  assert.equal(allowsCapture(rules, "a.zip", ["https://repo.example/a.zip", "https://cdn.example/blocked/a.zip?token=1"]), false);
  assert.equal(allowsCapture(rules, "a.zip", ["https://repo.example/a.zip", "https://cdn.example/else/a.zip"]), true);
});
