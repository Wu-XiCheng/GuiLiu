import assert from "node:assert/strict";
import test from "node:test";
import { captureHeaders } from "../extension/request-context.js";

test("replays session and browser identity without overriding transport headers", () => {
  assert.deepEqual(captureHeaders([
    { name: "Cookie", value: "one=1" }, { name: "cookie", value: "two=2" },
    { name: "Referer", value: "https://example.com/" },
    { name: "Authorization", value: "Bearer fixture" },
    { name: "User-Agent", value: "Browser/1" },
    { name: "Range", value: "bytes=99-" }, { name: "Accept-Encoding", value: "gzip" },
    { name: "Host", value: "other.example" }, { name: "Proxy-Authorization", value: "secret" },
  ]), { cookie: "one=1; two=2", referer: "https://example.com/", authorization: "Bearer fixture", "user-agent": "Browser/1" });
});

test("automatic takeover forwards the final GET session after redirect", async () => {
  function event() {
    return { addListener(callback) { this.fire = callback; } };
  }
  let delivered;
  let paused = 0;
  let replayAllowed = true;
  let finish;
  const canceled = new Promise((resolve) => { finish = resolve; });
  const original = "https://example.com/download";
  const final = "https://cdn.example.com/file.zip?signature=test";
  const oldFetch = globalThis.fetch;
  globalThis.chrome = {
    webRequest: { onSendHeaders: event(), onBeforeRedirect: event(), onCompleted: event(), onErrorOccurred: event(), onHeadersReceived: event() },
    webNavigation: { onCommitted: event() },
    tabs: { onRemoved: event(), onReplaced: event() },
    runtime: { onInstalled: event(), onStartup: event(), onMessage: event() },
    contextMenus: { onClicked: event(), removeAll(callback) { callback(); }, create() {} },
    storage: { local: { async get(defaults) { return defaults; } } },
    downloads: {
      onCreated: event(), async pause() { paused++; }, async resume() {},
      async search() { return [{ paused: true, state: "in_progress", danger: "safe", filename: "file.zip" }]; },
      async cancel() { finish(); },
    },
  };
  globalThis.fetch = async (url, request) => {
    if (url.endsWith("/check")) return { status: replayAllowed ? 204 : 502 };
    delivered = JSON.parse(request.body);
    return { status: 202 };
  };
  try {
    await import("../extension/background.js");
    const request = { requestId: "download-request", method: "GET", type: "other", tabId: -1 };
    chrome.webRequest.onSendHeaders.fire({ ...request, url: original, requestHeaders: [{ name: "Cookie", value: "origin=one" }] });
    chrome.webRequest.onBeforeRedirect.fire({ ...request, url: original, redirectUrl: final });
    chrome.webRequest.onSendHeaders.fire({ ...request, url: final, requestHeaders: [
      { name: "Cookie", value: "cdn=two" }, { name: "Referer", value: original },
    ] });
    chrome.webRequest.onHeadersReceived.fire({ ...request, url: final, statusCode: 200 });
    chrome.downloads.onCreated.fire({ id: 1, url: original, finalUrl: final, state: "in_progress", danger: "safe", filename: "file.zip" });
    await Promise.race([canceled, new Promise((_, reject) => setTimeout(() => reject(new Error("handoff did not finish")), 1000).unref())]);
    assert.equal(paused, 1);
    assert.equal(delivered.url, final);
    assert.equal(delivered.sourceUrl, original);
    assert.deepEqual(delivered.requestHeaders, { [final]: { cookie: "cdn=two", referer: original } });

    const missing = "https://example.com/unknown.zip";
    chrome.webRequest.onHeadersReceived.fire({ ...request, requestId: "missing-request", url: missing, statusCode: 200 });
    chrome.downloads.onCreated.fire({ id: 2, url: missing, state: "in_progress", danger: "safe", filename: "unknown.zip" });
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(paused, 1, "unobserved requests must stay in the browser");

    replayAllowed = false;
    const browserOnly = "https://example.com/browser-only.zip";
    chrome.webRequest.onSendHeaders.fire({ ...request, requestId: "browser-only", url: browserOnly, requestHeaders: [] });
    chrome.webRequest.onHeadersReceived.fire({ ...request, requestId: "browser-only", url: browserOnly, statusCode: 200 });
    chrome.downloads.onCreated.fire({ id: 3, url: browserOnly, state: "in_progress", danger: "safe", filename: "browser-only.zip" });
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(paused, 1, "browser-only downloads must not be paused");
  } finally {
    globalThis.fetch = oldFetch;
    delete globalThis.chrome;
  }
});
