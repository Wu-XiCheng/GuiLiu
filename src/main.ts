import "./style.css";
import { invoke } from "@tauri-apps/api/core";
import { api, setEngine, subscribeJobs } from "./api";
import type { EngineInfo } from "./api";
import { JobList, formatBytes, formatSpeed, STATUS_TEXT } from "./ui";
import type {
  AfterAllDone,
  CategoryKind,
  JobView,
  PowerState,
  Priority,
  Settings,
  SiteLimit,
} from "./types";

const $ = <T extends HTMLElement>(id: string): T => document.getElementById(id) as T;

type Page = "overview" | "downloads" | "settings";
type Filter = "all" | "downloading" | "paused" | "completed" | "error";
/** Where a new task came from; only changes the caption in the dialog. */
type TaskSource = "manual" | "clipboard" | "extension";

const SOURCE_LABEL: Record<Exclude<TaskSource, "manual">, string> = {
  clipboard: "从剪贴板识别到链接",
  extension: "从浏览器收到链接",
};

const CATEGORY_KINDS: CategoryKind[] = [
  "video",
  "audio",
  "image",
  "document",
  "archive",
  "program",
  "other",
];

const PAGE_TITLES: Record<Page, string> = {
  overview: "总览",
  downloads: "下载管理",
  settings: "设置",
};

const FILTER_EMPTY: Record<Filter, string> = {
  all: "还没有任务",
  downloading: "没有正在下载的任务",
  paused: "没有暂停的任务",
  completed: "还没有完成的任务",
  error: "没有出错的任务",
};

// ---------- elements ----------

const engineState = $("engine-state");
const pageTitle = $("page-title");
const recentListEl = $("recent-list");
const recentEmpty = $("recent-empty");
const jobListEl = $("job-list");
const emptyState = $("empty-state");
const emptyTitle = $("empty-title");
const listMeta = $("list-meta");
const navActive = $("nav-active");
const toastEl = $("toast");
const bulkBar = $("bulk-bar");
const bulkCount = $("bulk-count");

const statAll = $("stat-all");
const statAllNote = $("stat-all-note");
const statActive = $("stat-active");
const statActiveNote = $("stat-active-note");
const statDone = $("stat-done");
const statDoneNote = $("stat-done-note");
const statTotal = $("stat-total");
const statCount = $("stat-count");
const statSpeed = $("stat-speed");
const statVersion = $("stat-version");

const saveState = $("save-state");
const newTask = $("new-task");
const newTaskBackdrop = $("new-task-backdrop");
const sourceNote = $("new-task-source");
const urlField = $<HTMLTextAreaElement>("new-url");
const probeInfo = $("probe-info");
const fileNameInput = $<HTMLInputElement>("new-file-name");
const dirInput = $<HTMLInputElement>("new-dir");
const connsInput = $<HTMLInputElement>("new-connections");
const taskHint = $("new-task-hint");
const torrentFile = $<HTMLInputElement>("torrent-file");
const torrentPick = $("torrent-pick");

// ---------- state ----------

/** Ids ticked on the downloads page; kept outside the row components so a
 *  re-render does not lose the selection. */
const selected = new Set<string>();

const recentList = new JobList(recentListEl);
const allList = new JobList(jobListEl, emptyState, {
  selectable: true,
  draggable: true,
  selected,
  onToggle: (id, picked) => {
    if (picked) selected.add(id);
    else selected.delete(id);
    syncBulk();
  },
});
let unsubscribe: () => void = () => {};
let currentSettings: Settings | null = null;
let filter: Filter = "all";
let jobs: JobView[] = [];
let pendingUrl = "";
let pendingSource: TaskSource = "manual";
/** A chosen .torrent file, kept as base64 until the dialog is confirmed. */
let pendingSeed: { name: string; data: string } | null = null;
/** Host ceilings being edited in the settings page (saved with the form). */
let siteLimits: SiteLimit[] = [];
/** Job shown in the detail dialog, if any. */
let detailId = "";

// ---------- small helpers ----------

function toast(message: string): void {
  toastEl.textContent = message;
  toastEl.hidden = false;
  window.clearTimeout(toastTimer);
  toastTimer = window.setTimeout(() => {
    toastEl.hidden = true;
  }, 2600);
}
let toastTimer = 0;

// There is no always-on composer any more; one-off feedback that used to live
// there now rides on the toast. Empty messages are no-ops so callers can clear.
function setHint(message: string, isError = false): void {
  if (!message) return;
  toast(isError ? `${message}` : message);
}

// ---------- window controls ----------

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

// ---------- navigation ----------

function setPage(next: Page): void {
  pageTitle.textContent = PAGE_TITLES[next];
  for (const item of document.querySelectorAll<HTMLElement>(".nav-item")) {
    item.classList.toggle("is-active", item.dataset.page === next);
  }
  for (const section of document.querySelectorAll<HTMLElement>(".page")) {
    section.hidden = section.id !== `page-${next}`;
  }
  if (next === "settings") {
    saveState.textContent = "";
    saveState.className = "save-state";
    void loadSettings();
  }
}

function wireNavigation(): void {
  for (const item of document.querySelectorAll<HTMLElement>(".nav-item")) {
    item.addEventListener("click", () => {
      const target = item.dataset.page as Page | undefined;
      if (target) setPage(target);
    });
  }
  $("goto-downloads").addEventListener("click", () => setPage("downloads"));
}

// ---------- job rendering ----------

function applyFilter(rows: JobView[]): JobView[] {
  switch (filter) {
    case "all":
      return rows;
    case "downloading":
      return rows.filter((j) => j.status === "downloading" || j.status === "queued");
    case "paused":
      return rows.filter((j) => j.status === "paused");
    case "completed":
      return rows.filter((j) => j.status === "completed");
    case "error":
      return rows.filter((j) => j.status === "error");
  }
}

function updateStats(): void {
  const downloading = jobs.filter((j) => j.status === "downloading");
  const completed = jobs.filter((j) => j.status === "completed");
  const speed = downloading.reduce((sum, j) => sum + (j.speed > 0 ? j.speed : 0), 0);
  const doneBytes = completed.reduce((sum, j) => sum + (j.totalSize > 0 ? j.totalSize : j.downloaded), 0);
  const allBytes = jobs.reduce((sum, j) => sum + j.downloaded, 0);

  statAll.textContent = String(jobs.length);
  statAllNote.textContent =
    jobs.length === 0
      ? "尚无任务"
      : downloading.length > 0
        ? `${downloading.length} 个在下`
        : "无进行中的任务";
  statActive.textContent = String(downloading.length);
  statActiveNote.textContent = downloading.length > 0 ? formatSpeed(speed) : "—";
  statDone.textContent = String(completed.length);
  statDoneNote.textContent = completed.length > 0 ? `共 ${formatBytes(doneBytes)}` : "—";
  statTotal.textContent = formatBytes(allBytes);

  statCount.textContent = `${jobs.length} 个任务`;
  statSpeed.textContent = downloading.length > 0 ? `${downloading.length} 个下载中 · ${formatSpeed(speed)}` : "";

  navActive.hidden = downloading.length === 0;
  navActive.textContent = String(downloading.length);

  // The engine lists jobs in queue order; "recent" means newest by creation.
  const newest = [...jobs].sort((a, b) => b.createdAt.localeCompare(a.createdAt));
  recentList.update(newest.slice(0, 4));
  recentEmpty.hidden = jobs.length > 0;

  const shown = applyFilter(jobs);
  // A row that vanished (removed elsewhere) must not stay in the selection.
  for (const id of [...selected]) {
    if (!jobs.some((j) => j.id === id)) selected.delete(id);
  }
  allList.update(shown);
  emptyTitle.textContent = FILTER_EMPTY[filter];
  listMeta.textContent = jobs.length > 0 ? `${shown.length} / ${jobs.length} 项` : "";
  syncBulk();
}

/** Shows the batch bar only while something is ticked, and keeps its count
 *  honest when rows disappear. */
function syncBulk(): void {
  bulkBar.hidden = selected.size === 0;
  bulkCount.textContent = `已选 ${selected.size} 项`;
}

function applyJobs(next: JobView[]): void {
  jobs = next;
  updateStats();
  engineState.textContent = "引擎就绪";
  engineState.classList.remove("failed");
  engineState.classList.add("ready");
  // Keep an open detail dialog live; close it if the job vanished.
  if (detailId) {
    const job = jobs.find((j) => j.id === detailId);
    if (job) renderDetail(job);
    else closeDetail();
  }
}

function wireJobActions(): void {
  // One delegated listener covers both lists (recent + full).
  document.addEventListener("click", (ev) => {
    const target = (ev.target as HTMLElement).closest("button.action") as HTMLButtonElement | null;
    if (!target) return;
    const id = target.dataset.id;
    const action = target.dataset.action;
    if (id && action) void runAction(id, action);
  });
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
      case "detail":
        openDetail(id);
        break;
    }
  } catch (err) {
    toast(err instanceof Error ? err.message : String(err));
  }
}

function wireFilters(): void {
  const chips = document.querySelectorAll<HTMLElement>("#filters .chip");
  for (const chip of chips) {
    chip.addEventListener("click", () => {
      filter = (chip.dataset.filter as Filter) ?? "all";
      for (const other of chips) other.classList.toggle("is-active", other === chip);
      updateStats();
    });
  }
}

const PRIORITY_LABEL: Record<Priority, string> = {
  high: "高优先级",
  normal: "普通优先级",
  low: "低优先级",
};

/** Applies a batch verb to every ticked row; rows that do not accept the verb
 *  are skipped instead of failing the whole batch. */
async function bulkAction(kind: string): Promise<void> {
  const targets = jobs.filter((j) => selected.has(j.id));
  if (targets.length === 0) return;
  let done = 0;
  let failed = 0;
  for (const job of targets) {
    try {
      if (kind === "pause" && (job.status === "downloading" || job.status === "queued")) {
        await api.pause(job.id);
      } else if (kind === "resume" && (job.status === "paused" || job.status === "error")) {
        await api.resume(job.id);
      } else if (kind === "remove") {
        // A running job is cancelled first: its partial file must go too.
        if (job.status === "downloading" || job.status === "queued") await api.cancel(job.id);
        else await api.remove(job.id);
        selected.delete(job.id);
      }
      done += 1;
    } catch {
      failed += 1;
    }
  }
  toast(failed > 0 ? `${done} 项已处理，${failed} 项失败` : `已处理 ${done} 项`);
  updateStats();
}

async function bulkSetPriority(priority: Priority): Promise<void> {
  const ids = [...selected];
  let failed = 0;
  for (const id of ids) {
    try {
      await api.setPriority(id, priority);
    } catch {
      failed += 1;
    }
  }
  toast(failed > 0 ? `部分任务未能改优先级（${failed} 项）` : `已设为${PRIORITY_LABEL[priority]}`);
  updateStats();
}

function wireBulk(): void {
  $("bulk-clear").addEventListener("click", () => {
    selected.clear();
    updateStats();
  });
  for (const btn of document.querySelectorAll<HTMLButtonElement>("#bulk-bar [data-bulk]")) {
    btn.addEventListener("click", () => void bulkAction(btn.dataset.bulk ?? ""));
  }
  $<HTMLSelectElement>("bulk-priority").addEventListener("change", (ev) => {
    const select = ev.target as HTMLSelectElement;
    const priority = select.value as Priority | "";
    select.value = "";
    if (priority) void bulkSetPriority(priority);
  });
}

// ---------- new task dialog ----------

/**
 * Opens the new-task dialog for `url`, probing the server in the background.
 * `from` only changes the caption: a clipboard hit should say where the link
 * came from, so the dialog does not look like it opened by itself.
 */
async function openNewTask(url: string, from: TaskSource): Promise<void> {
  if (!newTask.hidden) {
    toast("已有一个新建任务窗口在等确认");
    return;
  }
  pendingUrl = url;
  pendingSource = from;
  sourceNote.hidden = from === "manual";
  if (from !== "manual") sourceNote.textContent = SOURCE_LABEL[from];
  urlField.value = url;
  fileNameInput.value = "";
  dirInput.value = currentSettings?.downloadDir ?? "";
  connsInput.value = String(currentSettings?.connections ?? 8);
  probeInfo.hidden = true;
  probeInfo.textContent = "";
  taskHint.textContent = "";
  taskHint.className = "save-state";
  clearSeed();
  newTask.hidden = false;
  newTaskBackdrop.hidden = false;
  syncTaskMode();

  // Opened from the + button: the link box is the point, so put the caret
  // there and skip probing until there is something to probe.
  if (!url.trim()) {
    urlField.focus();
    return;
  }
  if (isMagnet(url.trim())) {
    fileNameInput.focus();
    probeInfo.hidden = false;
    probeInfo.textContent = "磁力链接 · 开始后在后台抓取种子元数据";
    return;
  }
  fileNameInput.focus();
  probeInfo.hidden = false;
  probeInfo.textContent = "正在探测服务器…";

  try {
    const probe = await api.probe(url);
    // The user may have closed the dialog while the probe was in flight.
    if (newTask.hidden || pendingUrl !== url) return;
    const conns = currentSettings?.connections ?? 8;
    const size = probe.size > 0 ? formatBytes(probe.size) : "大小未知";
    const shape = probe.ranges ? `支持分段，可开 ${conns} 路` : "不支持分段，将单流下载";
    probeInfo.textContent = `${size} · ${shape}`;
    if (probe.fileName && !fileNameInput.value) {
      fileNameInput.value = probe.fileName;
      fileNameInput.select();
    }
    if (probe.finalUrl) {
      urlField.value = probe.finalUrl;
      pendingUrl = probe.finalUrl;
    }
  } catch {
    if (newTask.hidden || pendingUrl !== url) return;
    probeInfo.textContent = "服务器没有回应探测请求，仍可直接尝试下载。";
  }
}

function closeNewTask(): void {
  newTask.hidden = true;
  newTaskBackdrop.hidden = true;
  pendingUrl = "";
  clearSeed();
}

/** A torrent task takes its name and layout from the swarm, so the name and
 * connection fields would only mislead: hide them and say why. */
function syncTaskMode(): void {
  const torrent = pendingSeed !== null || isMagnet(urlField.value);
  newTask.classList.toggle("torrent-mode", torrent);
  if (pendingSeed) {
    probeInfo.hidden = false;
    probeInfo.textContent = "种子文件 · 文件名与大小由种子决定，保存位置是它所在的目录";
  } else if (isMagnet(urlField.value)) {
    probeInfo.hidden = false;
    probeInfo.textContent = "磁力链接 · 开始后在后台抓取种子元数据";
  } else {
    probeInfo.hidden = true;
    probeInfo.textContent = "";
  }
}

/** Forgets a chosen .torrent file and its label. */
function clearSeed(): void {
  pendingSeed = null;
  torrentFile.value = "";
  torrentPick.hidden = true;
  torrentPick.textContent = "";
}

/** Reads a chosen .torrent into base64 so it can travel as JSON. */
function readSeedFile(file: File): Promise<void> {
  return new Promise((resolve) => {
    const reader = new FileReader();
    reader.onload = () => {
      const raw = String(reader.result ?? "");
      const comma = raw.indexOf(",");
      const data = comma >= 0 ? raw.slice(comma + 1) : raw;
      pendingSeed = { name: file.name, data };
      torrentPick.hidden = false;
      torrentPick.textContent = `${file.name} · ${formatBytes(file.size)}`;
      urlField.value = "";
      syncTaskMode();
      resolve();
    };
    reader.onerror = () => {
      setHint("这个种子文件读不出来", true);
      resolve();
    };
    reader.readAsDataURL(file);
  });
}

async function confirmNewTask(): Promise<void> {
  const startBtn = $<HTMLButtonElement>("start-new-task");
  const name = fileNameInput.value.trim();
  const dir = dirInput.value.trim();
  const conns = Number(connsInput.value);
  const priority = $<HTMLSelectElement>("new-priority").value as Priority;
  // A picked .torrent wins over whatever is in the link box: the user chose a
  // file, which is more specific than a leftover paste.
  if (pendingSeed) {
    startBtn.disabled = true;
    taskHint.textContent = "正在创建任务…";
    taskHint.className = "save-state";
    try {
      await api.createJob({
        kind: "torrent",
        seedFile: pendingSeed.data,
        seedName: pendingSeed.name,
        priority,
      });
      closeNewTask();
      setHint(pendingSource === "manual" ? "" : "已从外部添加任务。");
    } catch (err) {
      taskHint.textContent = err instanceof Error ? err.message : String(err);
      taskHint.className = "save-state bad";
    } finally {
      startBtn.disabled = false;
    }
    return;
  }
  // The dialog's own box wins: the user may have typed or edited a link after
  // a clipboard hit filled it in.
  const links = extractUrls(urlField.value);
  if (links.length === 0) {
    taskHint.textContent = "先填一个 http(s) 链接或 magnet 磁力链接";
    taskHint.className = "save-state bad";
    urlField.focus();
    return;
  }
  if (links.length > 1) {
    closeNewTask();
    await addMany(links);
    return;
  }
  startBtn.disabled = true;
  taskHint.textContent = "正在创建任务…";
  taskHint.className = "save-state";
  try {
    const link = links[0] ?? "";
    await api.createJob({
      url: link,
      kind: isMagnet(link) ? "torrent" : undefined,
      fileName: name || undefined,
      dir: dir || undefined,
      connections: Number.isFinite(conns) && conns > 0 ? conns : undefined,
      priority,
    });
    closeNewTask();
    setHint(pendingSource === "manual" ? "" : "已从外部添加任务。");
  } catch (err) {
    taskHint.textContent = err instanceof Error ? err.message : String(err);
    taskHint.className = "save-state bad";
  } finally {
    startBtn.disabled = false;
  }
}

/** Batch add with the saved defaults; used for multi-line pastes. */
async function addMany(links: string[]): Promise<void> {
  let ok = 0;
  let failed = 0;
  for (const url of links) {
    try {
      await api.createJob(isMagnet(url) ? { url, kind: "torrent" } : { url });
      ok += 1;
    } catch {
      failed += 1;
    }
  }
  setHint(failed > 0 ? `已添加 ${ok} 个，${failed} 个失败` : `已添加 ${ok} 个任务`, failed > 0);
}

// ---------- clipboard watch ----------

/**
 * The Rust side polls the clipboard and emits the first http(s) link it sees.
 * The switch lives here (localStorage) and is pushed to Rust on boot.
 */
const CLIPBOARD_KEY = "guiliu.clipboardWatch";

function clipboardEnabled(): boolean {
  return window.localStorage.getItem(CLIPBOARD_KEY) !== "0";
}

async function pushClipboardSetting(): Promise<void> {
  try {
    await invoke("set_clipboard_watch", { enabled: clipboardEnabled() });
  } catch {
    // Browser debug mode: no Rust side, nothing to push.
  }
}

/**
 * The extension posts to a fixed port. When another Guiliu instance already
 * holds it, this instance cannot receive links — say so instead of failing
 * quietly.
 */
function showIngestState(port: number, ready: boolean): void {
  const el = $("ingest-state");
  el.textContent = ready
    ? `浏览器接管：端口 ${port} 已就绪，扩展的链接会直接弹到这里`
    : `浏览器接管：端口 ${port} 被另一个归流实例占用，本窗口收不到扩展的链接`;
  el.dataset.state = ready ? "ok" : "bad";
}

function wireClipboardWatch(): void {
  void import("@tauri-apps/api/event")
    .then(({ listen }) =>
      listen<string>("clipboard-link", (event) => {
        const link = typeof event.payload === "string" ? event.payload.trim() : "";
        if (!link || !clipboardEnabled()) return;
        void openNewTask(link, "clipboard");
      }),
    )
    .catch(() => {
      // Not running inside Tauri; the composer still works by hand.
    });
}

// ---------- settings ----------

async function loadSettings(): Promise<void> {
  try {
    const s = await api.getSettings();
    currentSettings = s;
    $<HTMLInputElement>("set-dir").value = s.downloadDir;
    $<HTMLInputElement>("set-connections").value = String(s.connections);
    $<HTMLInputElement>("set-concurrent").value = String(s.maxConcurrent);
    $<HTMLInputElement>("set-speed-limit").value = String(s.speedLimitKBps);
    $<HTMLInputElement>("set-proxy").value = s.proxy;
    $<HTMLInputElement>("set-autoreveal").checked = s.autoOpenFolder;
    $<HTMLInputElement>("set-clipboard").checked = clipboardEnabled();
    $<HTMLInputElement>("set-categories").checked = s.categoriesEnabled;
    for (const kind of CATEGORY_KINDS) {
      $<HTMLInputElement>(`cat-${kind}`).value = s.categoryDirs?.[kind] ?? "";
    }
    $<HTMLSelectElement>("set-after-done").value = s.afterAllDone;
    renderSites(s.siteLimits ?? []);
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

async function saveSettings(): Promise<void> {
  const categoryDirs = {} as Record<CategoryKind, string>;
  for (const kind of CATEGORY_KINDS) {
    categoryDirs[kind] = $<HTMLInputElement>(`cat-${kind}`).value.trim();
  }
  const payload: Settings = {
    downloadDir: $<HTMLInputElement>("set-dir").value.trim(),
    connections: Number($<HTMLInputElement>("set-connections").value),
    maxConcurrent: Number($<HTMLInputElement>("set-concurrent").value),
    speedLimitKBps: Number($<HTMLInputElement>("set-speed-limit").value),
    autoOpenFolder: $<HTMLInputElement>("set-autoreveal").checked,
    proxy: $<HTMLInputElement>("set-proxy").value.trim(),
    categoriesEnabled: $<HTMLInputElement>("set-categories").checked,
    categoryDirs,
    siteLimits,
    afterAllDone: $<HTMLSelectElement>("set-after-done").value as AfterAllDone,
  };
  const watch = $<HTMLInputElement>("set-clipboard").checked;
  window.localStorage.setItem(CLIPBOARD_KEY, watch ? "1" : "0");
  try {
    const saved = await api.putSettings(payload);
    currentSettings = saved;
    $<HTMLInputElement>("set-connections").value = String(saved.connections);
    $<HTMLInputElement>("set-concurrent").value = String(saved.maxConcurrent);
    $<HTMLInputElement>("set-speed-limit").value = String(saved.speedLimitKBps);
    // Browser debug mode has no Rust side; push errors must not mask a save.
    void pushClipboardSetting();
    saveState.textContent = "已保存";
    saveState.className = "save-state ok";
  } catch (err) {
    saveState.textContent = err instanceof Error ? err.message : "保存失败";
    saveState.className = "save-state bad";
  }
}

// ---------- site ceilings ----------

function renderSites(limits: SiteLimit[]): void {
  siteLimits = limits.filter((l) => (l.host ?? "").trim() !== "");
  const list = $("site-list");
  list.innerHTML = "";
  for (const limit of siteLimits) {
    const row = document.createElement("div");
    row.className = "site-item";
    const host = document.createElement("span");
    host.className = "site-host";
    host.textContent = limit.host;
    const kbps = document.createElement("span");
    kbps.className = "site-kbps";
    kbps.textContent = limit.kbps > 0 ? `${limit.kbps} KB/s` : "不限";
    const del = document.createElement("button");
    del.type = "button";
    del.className = "site-remove";
    del.title = "删除这条限速";
    del.dataset.host = limit.host;
    del.textContent = "×";
    row.append(host, kbps, del);
    list.appendChild(row);
  }
}

function wireSites(): void {
  $("site-list").addEventListener("click", (ev) => {
    const btn = (ev.target as HTMLElement).closest<HTMLElement>(".site-remove");
    if (!btn?.dataset.host) return;
    renderSites(siteLimits.filter((l) => l.host !== btn.dataset.host));
  });
  $("site-add").addEventListener("click", () => {
    const hostInput = $<HTMLInputElement>("site-host");
    const kbpsInput = $<HTMLInputElement>("site-kbps");
    const host = hostInput.value.trim().toLowerCase().replace(/^https?:\/\//, "").replace(/\/.*$/, "");
    const kbps = Number(kbpsInput.value);
    if (!host) {
      setHint("先填要点名的域名，比如 example.com", true);
      return;
    }
    if (!Number.isFinite(kbps) || kbps <= 0) {
      setHint("限速要填一个大于 0 的 KB/s 数值", true);
      return;
    }
    renderSites([...siteLimits.filter((l) => l.host !== host), { host, kbps }]);
    hostInput.value = "";
    kbpsInput.value = "";
  });
}

// ---------- task detail ----------

function stamp(v?: string): string {
  if (!v) return "—";
  const d = new Date(v);
  return Number.isNaN(d.getTime()) ? v : d.toLocaleString();
}

function openDetail(id: string): void {
  const job = jobs.find((j) => j.id === id);
  if (!job) return;
  detailId = id;
  renderDetail(job);
  $("detail").hidden = false;
  $("detail-backdrop").hidden = false;
}

function closeDetail(): void {
  detailId = "";
  $("detail").hidden = true;
  $("detail-backdrop").hidden = true;
}

function renderDetail(job: JobView): void {
  $("detail-name").textContent = job.fileName || job.url;
  const status = $("detail-status");
  status.dataset.status = job.status;
  const statusTextEl = status.querySelector(".job-status-text");
  if (statusTextEl) statusTextEl.textContent = STATUS_TEXT[job.status];

  const rows: Array<[string, string]> = [
    ["来源地址", job.url],
    ["最终地址", job.finalUrl || job.url],
    ["保存位置", job.path || job.dir],
    ["大小", job.totalSize > 0 ? formatBytes(job.totalSize) : "未知"],
    ["已下载", formatBytes(job.downloaded)],
  ];
  if (job.kind !== "torrent") {
    rows.push(["连接数", job.connections > 0 ? `${job.connections}${job.supportsRange ? "" : "（单流）"}` : "—"]);
  }
  rows.push(
    ["优先级", job.priority === "high" ? "高" : job.priority === "low" ? "低" : "普通"],
    ["内容类型", job.contentType || "—"],
    ["创建时间", stamp(job.createdAt)],
    ["完成时间", stamp(job.completedAt)],
  );
  if (job.error) rows.push(["错误", job.error]);
  if (job.kind === "torrent") {
    rows.splice(5, 0, ["对等连接", job.peers > 0 ? `${job.peers} 个` : "尚未连上"]);
    if (job.infoHash) rows.push(["种子哈希", job.infoHash]);
    if (job.magnet) rows.push(["磁力链接", job.magnet]);
  }

  const grid = $("detail-grid");
  grid.innerHTML = "";
  for (const [label, value] of rows) {
    const dt = document.createElement("dt");
    dt.textContent = label;
    const dd = document.createElement("dd");
    dd.textContent = value;
    grid.append(dt, dd);
  }

  const segs = job.segments ?? [];
  const torrent = job.kind === "torrent";
  // Torrents are split into pieces by the protocol, not into our segments;
  // showing a segment table would be an empty shell for them.
  $("detail-seg-head").hidden = torrent;
  $("detail-seg-summary").hidden = torrent;
  $("detail-seg-summary").textContent =
    segs.length > 0 ? `${segs.length} 段` : "尚未探测";
  const list = $("detail-segments");
  list.hidden = torrent;
  list.innerHTML = "";
  segs.forEach((seg, i) => {
    const size = seg.end - seg.start + 1;
    const done = Math.min(Math.max(seg.done, 0), size);
    const row = document.createElement("div");
    row.className = "detail-seg";
    if (size > 0 && done >= size) row.classList.add("is-done");
    const idx = document.createElement("span");
    idx.textContent = String(i + 1);
    const bar = document.createElement("div");
    bar.className = "detail-seg-bar";
    const fill = document.createElement("div");
    fill.className = "detail-seg-fill";
    fill.style.width = size > 0 ? `${(done / size) * 100}%` : "0%";
    bar.appendChild(fill);
    const bytes = document.createElement("span");
    bytes.className = "seg-bytes";
    bytes.textContent = `${formatBytes(done)} / ${formatBytes(size)}`;
    row.append(idx, bar, bytes);
    list.appendChild(row);
  });
}

function wireDetail(): void {
  $("close-detail").addEventListener("click", closeDetail);
  $("detail-done").addEventListener("click", closeDetail);
  $("detail-backdrop").addEventListener("click", closeDetail);
  document.addEventListener("keydown", (ev) => {
    if (ev.key === "Escape" && !$("detail").hidden) closeDetail();
  });
}

// ---------- input plumbing ----------

/** Returns a usable download URL, or null when the text is not one. */
function extractUrl(text: string): string | null {
  return extractUrls(text)[0] ?? null;
}

/** Every line that parses as an http(s) URL, in the order given. */
function extractUrls(text: string): string[] {
  const out: string[] = [];
  for (const line of text.split(/\r?\n/)) {
    const trimmed = line.trim();
    if (!trimmed) continue;
    // Magnet links do not survive URL normalisation cleanly (long query, no
    // host), so recognise the scheme and keep the text as typed.
    if (trimmed.startsWith("magnet:?")) {
      out.push(trimmed);
      continue;
    }
    try {
      const url = new URL(trimmed);
      if (url.protocol === "http:" || url.protocol === "https:") out.push(url.href);
    } catch {
      // A pasted line that is not a URL is skipped rather than failing the
      // whole batch.
    }
  }
  return out;
}

function isMagnet(link: string): boolean {
  return link.startsWith("magnet:?");
}

/** Fills the dialog's link box from the clipboard, keeping multi-line pastes. */
async function pasteFromClipboard(): Promise<void> {
  try {
    const text = await navigator.clipboard.readText();
    const links = extractUrls(text);
    if (links.length === 0) {
      setHint("剪贴板里没有可用的直链。", true);
      return;
    }
    urlField.value = links.length > 1 ? text.trim() : links[0] ?? "";
    urlField.focus();
    syncTaskMode();
  } catch {
    setHint("读取剪贴板被拒绝了，手动粘贴吧。", true);
  }
}

/**
 * Accepts a link dragged in from a browser window or another app and opens the
 * new-task dialog with it, rather than starting it silently.
 */
function wireDropTarget(): void {
  document.addEventListener("dragover", (ev) => {
    // A row drag inside the list is a reorder, not a file drop.
    if ((ev.target as HTMLElement | null)?.closest(".job")) return;
    ev.preventDefault();
  });
  document.addEventListener("drop", (ev) => {
    if ((ev.target as HTMLElement | null)?.closest(".job")) return;
    ev.preventDefault();
    const dt = ev.dataTransfer;
    if (!dt) return;
    const raw = dt.getData("text/uri-list") || dt.getData("text/plain");
    const url = extractUrl(raw);
    if (!url) {
      setHint("拖进来的不是下载直链。", true);
      return;
    }
    void openNewTask(url, "manual");
  });
}

// ---------- boot ----------

// ---------- power bar ----------

const POWER_VERB: Record<Exclude<PowerState["action"], "">, string> = {
  shutdown: "关机",
  sleep: "睡眠",
};

function updatePower(state: PowerState): void {
  const bar = $("power-bar");
  if (!state.action) {
    bar.hidden = true;
    return;
  }
  bar.hidden = false;
  $("power-text").textContent = `全部任务已完成，${state.seconds} 秒后${POWER_VERB[state.action]}`;
}

function wirePower(): void {
  $("power-cancel").addEventListener("click", async () => {
    try {
      await api.cancelPower();
      toast("已取消");
    } catch (err) {
      toast(err instanceof Error ? err.message : String(err));
    }
  });
}

// ---------- drag to reorder ----------

function wireReorder(): void {
  let dragged: HTMLElement | null = null;

  const clearMarks = (): void => {
    for (const el of jobListEl.querySelectorAll(".job")) {
      el.classList.remove("drop-before", "drop-after");
    }
  };

  jobListEl.addEventListener("dragstart", (ev) => {
    const row = (ev.target as HTMLElement).closest<HTMLElement>(".job");
    if (!row) return;
    dragged = row;
    row.classList.add("is-dragging");
    if (ev.dataTransfer) {
      ev.dataTransfer.setData("text/plain", row.dataset.id ?? "");
      ev.dataTransfer.effectAllowed = "move";
    }
  });

  jobListEl.addEventListener("dragend", () => {
    dragged?.classList.remove("is-dragging");
    dragged = null;
    clearMarks();
  });

  jobListEl.addEventListener("dragover", (ev) => {
    if (!dragged) return;
    const row = (ev.target as HTMLElement).closest<HTMLElement>(".job");
    if (!row || row === dragged) return;
    ev.preventDefault();
    if (ev.dataTransfer) ev.dataTransfer.dropEffect = "move";
    clearMarks();
    const rect = row.getBoundingClientRect();
    row.classList.add(ev.clientY > rect.top + rect.height / 2 ? "drop-after" : "drop-before");
  });

  jobListEl.addEventListener("drop", async (ev) => {
    if (!dragged) return;
    const row = (ev.target as HTMLElement).closest<HTMLElement>(".job");
    if (!row || row === dragged) return;
    ev.preventDefault();
    const rect = row.getBoundingClientRect();
    const after = ev.clientY > rect.top + rect.height / 2;
    row.insertAdjacentElement(after ? "afterend" : "beforebegin", dragged);
    clearMarks();
    dragged = null;
    const order = Array.from(jobListEl.querySelectorAll<HTMLElement>(".job"))
      .map((el) => el.dataset.id ?? "")
      .filter(Boolean);
    try {
      applyJobs(await api.setOrder(order));
      toast("顺序已保存");
    } catch (err) {
      toast(err instanceof Error ? err.message : String(err));
    }
  });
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

async function boot(): Promise<void> {
  wireNavigation();
  wireFilters();
  wireBulk();
  wireJobActions();
  wireDropTarget();
  wireWindowControls();
  wireClipboardWatch();
  wireSites();
  wireDetail();
  wireReorder();
  wirePower();
  void pushClipboardSetting();

  $("add-task").addEventListener("click", () => openNewTask("", "manual"));
  $("paste-new-url").addEventListener("click", () => void pasteFromClipboard());
  $("pick-torrent").addEventListener("click", () => torrentFile.click());
  torrentFile.addEventListener("change", () => {
    const file = torrentFile.files?.[0];
    if (file) void readSeedFile(file);
  });
  urlField.addEventListener("input", () => syncTaskMode());
  urlField.addEventListener("keydown", (ev) => {
    // Shift+Enter is kept for a new line so a batch paste can be edited.
    if (ev.key === "Enter" && !ev.shiftKey) {
      ev.preventDefault();
      void confirmNewTask();
    }
  });
  $("save-settings").addEventListener("click", () => void saveSettings());
  $("pick-dir").addEventListener("click", () => void pickDirInto($<HTMLInputElement>("set-dir")));
  $("pick-new-dir").addEventListener("click", () => void pickDirInto(dirInput));
  $("set-clipboard").addEventListener("change", () => {
    const on = $<HTMLInputElement>("set-clipboard").checked;
    window.localStorage.setItem(CLIPBOARD_KEY, on ? "1" : "0");
    void pushClipboardSetting();
    saveState.textContent = on ? "剪贴板监视已开启" : "剪贴板监视已关闭";
    saveState.className = "save-state";
  });

  $("start-new-task").addEventListener("click", () => void confirmNewTask());
  $("close-new-task").addEventListener("click", closeNewTask);
  $("cancel-new-task").addEventListener("click", closeNewTask);
  newTaskBackdrop.addEventListener("click", closeNewTask);
  document.addEventListener("keydown", (ev) => {
    if (ev.key === "Escape" && !newTask.hidden) closeNewTask();
  });
  for (const el of [fileNameInput, dirInput, connsInput]) {
    el.addEventListener("keydown", (ev) => {
      if (ev.key === "Enter") {
        ev.preventDefault();
        void confirmNewTask();
      }
    });
  }
  window.addEventListener("beforeunload", () => unsubscribe());

  try {
    setEngine(await resolveEngine());
    const health = await api.health();
    const version = `v${health.version}`;
    $("about-version").textContent = version;
    $("stat-engine").textContent = version;
    statVersion.textContent = `归流 ${version}`;
    showIngestState(health.ingestPort, health.ingestReady);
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
  unsubscribe = subscribeJobs(
    applyJobs,
    () => {
      engineState.textContent = "事件流断开，重连中…";
      engineState.classList.remove("ready");
    },
    (url) => void openNewTask(url, "extension"),
    updatePower,
  );
}

void boot();
