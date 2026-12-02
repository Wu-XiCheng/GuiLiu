import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { createHash } from "node:crypto";
import { createServer } from "node:http";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { createInterface } from "node:readline";
import { setTimeout as delay } from "node:timers/promises";

const [oldEngine, newEngine] = process.argv.slice(2);
if (!oldEngine || !newEngine) {
  throw new Error("Usage: node scripts/test-upgrade.mjs <0.7.1-engine.exe> <new-engine.exe>");
}

const payload = Buffer.allocUnsafe(8 * 1024 * 1024);
for (let i = 0; i < payload.length; i++) payload[i] = i % 251;
const sha = (data) => createHash("sha256").update(data).digest("hex");
const small = Buffer.from("completed in GuiLiu 0.7.1\n");
const rangesAfterUpgrade = [];
let upgrading = false;

const server = createServer((request, response) => {
  const file = request.url === "/complete.bin" ? small : payload;
  response.setHeader("Accept-Ranges", "bytes");
  response.setHeader("ETag", file === small ? '"old-completed"' : '"stable-large"');
  if (request.method === "HEAD") {
    response.setHeader("Content-Length", file.length);
    response.end();
    return;
  }
  const range = /^bytes=(\d+)-(\d*)$/.exec(request.headers.range ?? "");
  const start = range ? Number(range[1]) : 0;
  const end = range?.[2] ? Number(range[2]) : file.length - 1;
  if (range) {
    response.statusCode = 206;
    response.setHeader("Content-Range", "bytes " + start + "-" + end + "/" + file.length);
  }
  response.setHeader("Content-Length", end - start + 1);
  if (file === payload && !upgrading) {
    response.write(file.subarray(start, Math.min(end + 1, start + 64 * 1024)));
    return;
  }
  if (file === payload && request.headers.range !== "bytes=0-0") {
    rangesAfterUpgrade.push({ start, end, ranged: !!range });
  }
  response.end(file.subarray(start, end + 1));
});

function onceProcessExits(child) {
  return new Promise((resolveExit) => child.once("exit", resolveExit));
}

async function boot(executable, data) {
  const child = spawn(resolve(executable), ["--data-dir", data], { windowsHide: true });
  child.stdout.setEncoding("utf8");
  child.stderr.resume();
  const ended = onceProcessExits(child);
  const lines = createInterface({ input: child.stdout });
  try {
    const first = await Promise.race([
      new Promise((line) => lines.once("line", line)),
      new Promise((_, reject) => child.once("error", reject)),
      ended.then(() => { throw new Error("Engine exited before its handshake"); }),
      delay(10_000, null, { ref: false }).then(() => { throw new Error("Engine handshake timed out"); }),
    ]);
    const ready = /^GLD_READY (\d+) (\S+)$/.exec(first);
    if (!ready) throw new Error("Invalid engine handshake");
    const base = "http://127.0.0.1:" + ready[1];
    async function api(path, method = "GET", data) {
      const response = await fetch(base + path, {
        method,
        headers: { "X-Guiliu-Token": ready[2], "Content-Type": "application/json" },
        body: data === undefined ? undefined : JSON.stringify(data),
        signal: AbortSignal.timeout(8000),
      });
      if (!response.ok) throw new Error(method + " " + path + " returned " + response.status);
      const text = await response.text();
      return text ? JSON.parse(text) : undefined;
    }
    async function stop(graceful = false) {
      if (child.exitCode !== null || child.signalCode !== null) return;
      if (graceful) {
        await api("/api/shutdown", "POST");
        const exited = await Promise.race([ended.then(() => true), delay(8000, false, { ref: false })]);
        if (exited) return;
      }
      child.kill();
      await ended;
      if (graceful) throw new Error("Engine did not shut down gracefully");
    }
    return { api, stop };
  } catch (error) {
    child.kill();
    throw error;
  } finally {
    lines.close();
  }
}

async function waitFor(fn, description) {
  for (let i = 0; i < 160; i++) {
    const result = await fn();
    if (result) return result;
    await delay(100);
  }
  throw new Error("Timed out waiting for " + description);
}

const data = await mkdtemp(join(tmpdir(), "guiliu-upgrade-"));
let old;
let current;
try {
  await new Promise((resolveListen, reject) => server.once("error", reject).listen(0, "127.0.0.1", resolveListen));
  const base = "http://127.0.0.1:" + server.address().port;
  old = await boot(oldEngine, data);
  const from = (await old.api("/api/health")).version;
  assert.equal(from, "0.7.1");
  const settings = await old.api("/api/settings");
  const downloadDir = join(data, "downloads");
  await old.api("/api/settings", "PUT", {
    ...settings, downloadDir, connections: 4, maxConcurrent: 1,
    speedLimitKBps: 0, categoriesEnabled: true, autoOpenFolder: false,
  });

  const add = (name, options) => old.api("/api/jobs", "POST", { url: base + "/" + name, ...options });
  const complete = await add("complete.bin");
  const completed = await waitFor(async () => {
    const item = await old.api("/api/jobs/" + complete.id);
    return item.status === "completed" ? item : null;
  }, "completed legacy download");
  const partial = await add("resume.bin", { priority: "high" });
  const later = await add("later.bin", { later: true });
  await waitFor(async () => {
    const item = await old.api("/api/jobs/" + partial.id);
    return item.segments?.length > 1 && item.segments.every((segment) => segment.done > 0);
  }, "partial progress on all connections");
  await old.stop(true);
  old = null;

  upgrading = true;
  current = await boot(newEngine, data);
  const to = (await current.api("/api/health")).version;
  assert.notEqual(to, from);
  const saved = await current.api("/api/settings");
  for (const [key, value] of Object.entries({ downloadDir, connections: 4, maxConcurrent: 1, categoriesEnabled: true })) {
    assert.equal(saved[key], value, "setting " + key);
  }
  assert.equal(saved.downloadQueues[0].id, "default");
  const jobs = await current.api("/api/jobs");
  const loaded = (job) => jobs.find((item) => item.id === job.id);
  const restored = loaded(partial);
  assert.equal(loaded(complete).status, "completed");
  assert.equal(loaded(complete).path, completed.path);
  assert.equal(loaded(later).status, "paused");
  for (const item of [complete, later, partial]) assert.equal(loaded(item).queueId, "default");
  assert.equal(restored.priority, "high");
  assert.equal(restored.status, "paused");
  assert.ok(restored.downloaded > 0 && restored.downloaded < payload.length);
  assert.equal(sha(await readFile(completed.path)), sha(small));
  const expectedRanges = restored.segments.map(({ start, end, done }) => ({ start: start + done, end, ranged: true }));
  await current.api("/api/jobs/" + partial.id + "/resume", "POST");
  const finished = await waitFor(async () => {
    const item = await current.api("/api/jobs/" + partial.id);
    if (item.status === "error") throw new Error(item.error);
    return item.status === "completed" ? item : null;
  }, "resumed download");
  assert.equal(sha(await readFile(finished.path)), sha(payload));
  assert.deepEqual(rangesAfterUpgrade.sort((a, b) => a.start - b.start), expectedRanges);
  console.log(from + " → " + to + ": settings, three jobs, default queue, and " + restored.downloaded + " bytes of resume state preserved. Final SHA-256 verified.");
} finally {
  await old?.stop();
  await current?.stop();
  server.closeAllConnections();
  server.close();
  await rm(data, { recursive: true, force: true, maxRetries: 3 });
}
