import "./style.css";
import { invoke } from "@tauri-apps/api/core";
import { api, setEngine, subscribeJobs } from "./api";
import type { EngineInfo } from "./api";
import { JobList, formatBytes, formatSpeed } from "./ui";
import type { JobView, ProbeResult, Settings } from "./types";

const $ = <T extends HTMLElement>(id: string): T => document.getElementById(id) as T;

const engineState = $("engine-state");
const urlInput = $<HTMLInputElement>("url-input");
const addBtn = $<HTMLButtonElement>("add-btn");
const hint = $("composer-hint");
const jobListEl = $("job-list");
const emptyState = $("empty-state");
const statCount = $("stat-count");
const statSpeed = $("stat-speed");
const statEngine = $("stat-engine");
const listMeta = $("list-meta");

const drawer = $("drawer");
const backdrop = $("drawer-backdrop");
const saveState = $("save-state");
const toastEl = $("toast");

const list = new JobList(jobListEl, emptyState);
let unsubscribe: () => void = () => {};
let currentSettings: Settings | null = null;
let pendingUrl = "";
const newTask = $("new-task");
const newTaskBackdrop = $("new-task-backdrop");

function toast(message: string): void {
  toastEl.textContent = message;
  toastEl.hidden = false;
  window.clearTimeout(toastTimer);
  toastTimer = window.setTimeout(() => {
    toastEl.hidden = true;
  }, 2600);
}
let toastTimer = 0;

// Frameless window (tauri.conf.json decorations:false) means we own the
// minimise/maximise/close buttons. In browser dev mode the import fails and
// the buttons simply do nothing.
type AppWindow = {
  minimize: () => Promise<void>;
  toggleMaximize: () => Promise<void>;
  close: () => Promise<void>;
};
let appWindow: AppWindow | null = null;

async function resolveWindow(): Promise<void> {
  try {
    const { getCurrentWindow } = await import("@tauri-apps/api/window");
    appWindow = getCurrentWindow();
  } catch {
    appWindow = null;
  }
}

function wireWindowControls(): void {
  const bind = (id: string, run: (w: AppWindow) => Promise<void>): void => {
    $(id).addEventListener("click", () => {
      if (appWindow) void run(appWindow);
    });
  };
  bind("win-min", (w) => w.minimize());
  bind("win-max", (w) => w.toggleMaximize());
  bind("win-close", (w) => w.close());
  void resolveWindow();
}

function setHint(message: string, isError = false): void {
  hint.textContent = message;
  hint.classList.toggle("error", isError);
}

let jobs: JobView[] = [];

function updateStats(): void {
  const downloading = jobs.filter((j) => j.status === "downloading");
  statCount.textContent = `${jobs.length} 个任务`;
  const speed = downloading.reduce((sum, j) => sum + (j.speed > 0 ? j.speed : 0), 0);
  statSpeed.textContent = downloading.length > 0 ? `${downloading.length} 个下载中 · ${formatSpeed(speed)}` : "";
  listMeta.textContent = jobs.length > 0 ? `共 ${jobs.length} 项` : "";
}

function applyJobs(next: JobView[]): void {
  jobs = next;
  list.update(next);
  updateStats();
  engineState.textContent = "引擎就绪";
  engineState.classList.remove("failed");
  engineState.classList.add("ready");
}

async function addJob(): Promise<void> {
  const url = urlInput.value.trim();
  if (!url) {
    setHint("先粘贴一个链接。", true);
    return;
  }
  addBtn.disabled = true;
  setHint("正在探测服务器…");
  let probe: ProbeResult | null = null;
  try {
    probe = await api.probe(url);
  } catch {
    // A probe failure is not fatal: the job can still be created and will
    // fall back to a single stream when the size is unknown.
    probe = null;
  } finally {
    addBtn.disabled = false;
    setHint("");
  }
  pendingUrl = probe?.finalUrl?.trim() || url;
  const info = $("probe-info");
  const conns = currentSettings?.connections ?? 8;
  if (!probe) {
    info.textContent = "服务器没有回应探测请求，仍可直接尝试下载。";
  } else {
    const size = probe.size > 0 ? formatBytes(probe.size) : "大小未知";
    const shape = probe.ranges ? `支持分段，可开 ${conns} 路` : "不支持分段，将单流下载";
    info.textContent = `${size} · ${shape}`;
  }
  $<HTMLInputElement>("new-file-name").value = probe?.fileName ?? "";
  $<HTMLInputElement>("new-dir").value = currentSettings?.downloadDir ?? "";
  $<HTMLInputElement>("new-connections").value = String(conns);
  $("new-task-hint").textContent = "";
  newTask.hidden = false;
  newTaskBackdrop.hidden = false;
  const nameInput = $<HTMLInputElement>("new-file-name");
  nameInput.focus();
  nameInput.select();
}

function closeNewTask(): void {
  newTask.hidden = true;
  newTaskBackdrop.hidden = true;
  pendingUrl = "";
}

async function confirmNewTask(): Promise<void> {
  const startBtn = $<HTMLButtonElement>("start-new-task");
  const name = $<HTMLInputElement>("new-file-name").value.trim();
  const dir = $<HTMLInputElement>("new-dir").value.trim();
  const conns = Number($<HTMLInputElement>("new-connections").value);
  startBtn.disabled = true;
  $("new-task-hint").textContent = "正在创建任务…";
  try {
    await api.createJob({
      url: pendingUrl || urlInput.value.trim(),
      fileName: name || undefined,
      dir: dir || undefined,
      connections: Number.isFinite(conns) && conns > 0 ? conns : undefined,
    });
    closeNewTask();
    urlInput.value = "";
    setHint("");
    urlInput.focus();
  } catch (err) {
    $("new-task-hint").textContent = err instanceof Error ? err.message : String(err);
  } finally {
    startBtn.disabled = false;
  }
}

async function runAction(id: string, action: string): Promise<void> {
  try {
    switch (action) {
      case "pause":
        await api.pause(id);
        break;
      case "resume":
        await api.resume(id);
        break;
      case "cancel":
        await api.cancel(id);
        break;
      case "reveal":
        await api.reveal(id);
        break;
      case "open":
        await api.open(id);
        break;
      case "remove":
        await api.remove(id);
        break;
    }
  } catch (err) {
    toast(err instanceof Error ? err.message : String(err));
  }
}

function wireJobActions(): void {
  jobListEl.addEventListener("click", (ev) => {
    const target = (ev.target as HTMLElement).closest("button.action") as HTMLButtonElement | null;
    if (!target) return;
    const id = target.dataset.id;
    const action = target.dataset.action;
    if (id && action) void runAction(id, action);
  });
}

function openDrawer(): void {
  drawer.hidden = false;
  backdrop.hidden = false;
  saveState.textContent = "";
  saveState.className = "save-state";
  void loadSettings();
}

function closeDrawer(): void {
  drawer.hidden = true;
  backdrop.hidden = true;
}

async function loadSettings(): Promise<void> {
  try {
    const s = await api.getSettings();
    currentSettings = s;
    $<HTMLInputElement>("set-dir").value = s.downloadDir;
    $<HTMLInputElement>("set-connections").value = String(s.connections);
    $<HTMLInputElement>("set-concurrent").value = String(s.maxConcurrent);
    $<HTMLInputElement>("set-proxy").value = s.proxy;
    $<HTMLInputElement>("set-autoreveal").checked = s.autoOpenFolder;
  } catch (err) {
    saveState.textContent = "读取设置失败";
    saveState.className = "save-state bad";
    console.error(err);
  }
}

async function pickDirInto(input: HTMLInputElement): Promise<boolean> {
  try {
    // Loaded lazily: in plain-browser debug mode the native dialog is absent.
    const { open } = await import("@tauri-apps/plugin-dialog");
    const picked = await open({
      directory: true,
      multiple: false,
      title: "选择下载目录",
      defaultPath: input.value.trim() || undefined,
    });
    if (typeof picked === "string" && picked) {
      input.value = picked;
      return true;
    }
    return false;
  } catch {
    setHint("浏览器调试模式下无法打开目录选择器，请手动填写路径", true);
    return false;
  }
}

async function pickDownloadDir(): Promise<void> {
  if (await pickDirInto($<HTMLInputElement>("set-dir"))) {
    saveState.textContent = "目录已选，点保存生效";
    saveState.className = "save-state";
  }
}

async function saveSettings(): Promise<void> {
  const payload: Settings = {
    downloadDir: $<HTMLInputElement>("set-dir").value.trim(),
    connections: Number($<HTMLInputElement>("set-connections").value),
    maxConcurrent: Number($<HTMLInputElement>("set-concurrent").value),
    autoOpenFolder: $<HTMLInputElement>("set-autoreveal").checked,
    proxy: $<HTMLInputElement>("set-proxy").value.trim(),
  };
  try {
    const saved = await api.putSettings(payload);
    currentSettings = saved;
    $<HTMLInputElement>("set-connections").value = String(saved.connections);
    $<HTMLInputElement>("set-concurrent").value = String(saved.maxConcurrent);
    saveState.textContent = "已保存";
    saveState.className = "save-state ok";
  } catch (err) {
    saveState.textContent = err instanceof Error ? err.message : "保存失败";
    saveState.className = "save-state bad";
  }
}

async function resolveEngine(): Promise<EngineInfo> {
  // A plain browser tab can be pointed at a running engine for debugging:
  //   http://127.0.0.1:1420/?port=34567&token=...
  const params = new URLSearchParams(location.search);
  const port = params.get("port");
  const token = params.get("token");
  if (port && token) return { port: Number(port), token };
  return invoke<EngineInfo>("engine_info");
}

/** Returns a usable download URL, or null when the text is not one. */
function extractUrl(text: string): string | null {
  const first = text.split(/\r?\n/).find((line) => line.trim().length > 0) ?? "";
  const trimmed = first.trim();
  if (!trimmed) return null;
  try {
    const url = new URL(trimmed);
    if (url.protocol !== "http:" && url.protocol !== "https:") return null;
    return url.href;
  } catch {
    return null;
  }
}

async function pasteFromClipboard(): Promise<void> {
  try {
    const text = await navigator.clipboard.readText();
    const url = extractUrl(text);
    if (!url) {
      setHint("剪贴板里没有可用的直链。", true);
      return;
    }
    urlInput.value = url;
    setHint("");
    urlInput.focus();
  } catch {
    setHint("读取剪贴板被拒绝了，手动粘贴吧。", true);
  }
}

/** Accepts a URL dragged in from a browser window or another app. */
function wireDropTarget(): void {
  const composer = document.querySelector(".composer") as HTMLElement | null;
  document.addEventListener("dragover", (ev) => {
    ev.preventDefault();
    composer?.classList.add("drop-active");
  });
  document.addEventListener("dragleave", (ev) => {
    if (!ev.relatedTarget) composer?.classList.remove("drop-active");
  });
  document.addEventListener("drop", (ev) => {
    ev.preventDefault();
    composer?.classList.remove("drop-active");
    const dt = ev.dataTransfer;
    if (!dt) return;
    const raw = dt.getData("text/uri-list") || dt.getData("text/plain");
    const url = extractUrl(raw);
    if (!url) {
      setHint("拖进来的不是下载直链。", true);
      return;
    }
    urlInput.value = url;
    void addJob();
  });
}

async function boot(): Promise<void> {
  wireJobActions();
  wireDropTarget();
  wireWindowControls();

  addBtn.addEventListener("click", () => void addJob());
  $("paste-btn").addEventListener("click", () => void pasteFromClipboard());
  urlInput.addEventListener("keydown", (ev) => {
    if (ev.key === "Enter") void addJob();
  });
  $("open-settings").addEventListener("click", openDrawer);
  $("close-settings").addEventListener("click", closeDrawer);
  backdrop.addEventListener("click", closeDrawer);
  $("save-settings").addEventListener("click", () => void saveSettings());
  $("pick-dir").addEventListener("click", () => void pickDownloadDir());

  $("start-new-task").addEventListener("click", () => void confirmNewTask());
  $("close-new-task").addEventListener("click", closeNewTask);
  newTaskBackdrop.addEventListener("click", closeNewTask);
  $("pick-new-dir").addEventListener("click", () => void pickDirInto($<HTMLInputElement>("new-dir")));
  document.addEventListener("keydown", (ev) => {
    if (ev.key === "Escape" && !newTask.hidden) closeNewTask();
  });
  for (const id of ["new-file-name", "new-dir", "new-connections"]) {
    $(id).addEventListener("keydown", (ev) => {
      if ((ev as KeyboardEvent).key === "Enter") {
        ev.preventDefault();
        void confirmNewTask();
      }
    });
  }
  window.addEventListener("beforeunload", () => unsubscribe());

  try {
    setEngine(await resolveEngine());
    const health = await api.health();
    statEngine.textContent = `引擎 v${health.version}`;
    // Settings need the engine URL, so they load only after setEngine above.
    void loadSettings();
  } catch (err) {
    engineState.textContent = "引擎未连接";
    engineState.classList.add("failed");
    setHint(`无法连接下载引擎：${err instanceof Error ? err.message : String(err)}`, true);
    return;
  }

  try {
    applyJobs(await api.listJobs());
  } catch (err) {
    console.error(err);
  }
  unsubscribe = subscribeJobs(applyJobs, () => {
    engineState.textContent = "事件流断开，重连中…";
    engineState.classList.remove("ready");
  });
}

void boot();
