import "./style.css";
import { invoke, isTauri } from "@tauri-apps/api/core";
import { api, setEngine, subscribeJobs } from "./api";
import type { BrowserLink, EngineInfo } from "./api";
import { JobList, actionsFor, formatBytes, formatSpeed, STATUS_TEXT, DIAGNOSIS } from "./ui";
import { wireContextMenu } from "./context-menu";
import { wireRemoteSettings } from "./remote-settings";
import { isMediaLink } from "./media-links";
import { TorrentPicker } from "./torrent-picker";
import { completedFor, linkIdentity, recoveryFor, wireInbox } from "./inbox";
import { wirePresets } from "./presets";
import { wireDownloadWorkbench } from "./download-tools";
import { wireFileRecovery } from "./file-recovery";
import type { ContextAction, ContextGroup } from "./context-menu";
import { expandLinkTemplates } from "./link-list";
import { clipboardEnabled, clipboardSuffixes, DEFAULT_SUFFIXES, parseSuffixes, saveClipboardPreferences } from "./clipboard-settings";
import type {
  AfterAllDone,
  CategoryKind,
  JobView,
  PowerState,
  Priority,
  Settings,
  SiteLimit,
  TrackerSource,
} from "./types";

const $ = <T extends HTMLElement>(id: string): T => document.getElementById(id) as T;

type Page = "overview" | "downloads" | "inbox" | "tools" | "settings";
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
  inbox: "下载收件箱",
  tools: "下载工具",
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
const statActive = $("stat-active");
const statDone = $("stat-done");
const statTotal = $("stat-total");
const history = $("speed-history");
const historyBars = Array.from({ length: 30 }, () => document.createElement("span"));
const samples = new Map<number, number>();
const statCount = $("stat-count");
const statSpeed = $("stat-speed");
const statVersion = $("stat-version");

const saveState = $("save-state");
const settingsSave = $<HTMLButtonElement>("save-settings");
const suffixField = $<HTMLTextAreaElement>("clipboard-suffixes");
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
const startAtInput = $<HTMLInputElement>("new-start-at");
const startTaskButton = $<HTMLButtonElement>("start-new-task");
const laterTaskButton = $<HTMLButtonElement>("later-new-task");
const soundKey = "guiliu.eventSounds";
const globalTrackers = $<HTMLTextAreaElement>("global-trackers");
const newTrackers = $<HTMLTextAreaElement>("new-trackers");
const jobTrackers = $<HTMLTextAreaElement>("job-trackers");
const publicMagnet = $<HTMLInputElement>("new-public-magnet");
const jobPublicMagnet = $<HTMLInputElement>("job-public-magnet");
const selectMagnetFiles = $<HTMLInputElement>("new-select-files");
const seedPicker = new TorrentPicker($("seed-picker"));
const jobFilePicker = new TorrentPicker($("job-file-picker"));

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
let selectedSettings = "storage";
let liveSpeed = 0;
let jobs: JobView[] = [];
let jobsLoaded = false;
let autostartEnabled: boolean | undefined;
let pendingUrl = "";
let pendingMediaURLs = new Set<string>();
let pendingBrowserSource = "";
let pendingInbox = new Set<string>();
let inbox: ReturnType<typeof wireInbox>;
let presets: ReturnType<typeof wirePresets>;
let downloadWorkbench: ReturnType<typeof wireDownloadWorkbench>;
let fileRecovery: ReturnType<typeof wireFileRecovery>;
let probedDraft = "";
let readingSeed = false;
let seedReadID = 0;
let pendingSource: TaskSource = "manual";
let draftVersion = 0;
const capturedTasks: (BrowserLink & { source: Exclude<TaskSource, "manual"> })[] = [];
/** A chosen .torrent file, kept as base64 until the dialog is confirmed. */
let pendingSeed: { name: string; data: string } | null = null;
/** Host ceilings being edited in the settings page (saved with the form). */
let siteLimits: SiteLimit[] = [];
/** Job shown in the detail dialog, if any. */
let detailId = "";
let detailSelectionId = "";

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
    const active = item.dataset.page === next;
    item.classList.toggle("is-active", active);
    if (active) item.setAttribute("aria-current", "page");
    else item.removeAttribute("aria-current");
  }
  for (const section of document.querySelectorAll<HTMLElement>(".page")) {
    section.hidden = section.id !== `page-${next}`;
  }
  $("stage-body").scrollTop = 0;
  if (next === "settings") {
    saveState.textContent = "";
    saveState.className = "save-state";
    if (!currentSettings) void loadSettings();
  } else if (next === "overview") renderSpeedHistory();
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

function wireSettingsTabs(): void {
  const tabs = [...document.querySelectorAll<HTMLButtonElement>("[data-settings]")];
  const loadRemote = wireRemoteSettings(copyText);
  function select(tab: HTMLButtonElement): void {
    selectedSettings = tab.dataset.settings ?? "storage";
    for (const button of tabs) {
      const active = button === tab;
      button.classList.toggle("is-active", active);
      button.setAttribute("aria-selected", String(active));
      button.tabIndex = active ? 0 : -1;
      $(button.getAttribute("aria-controls") ?? "").hidden = !active;
    }
    $("settings-scroll").scrollTop = 0;
    $("settings-foot").hidden = ["about", "browser", "remote", "media"].includes(selectedSettings);
    settingsSave.textContent = selectedSettings === "clipboard" ? "保存监听规则" : "保存设置";
    saveState.textContent = "";
    saveState.className = "save-state";
    if (selectedSettings === "browser") void loadBrowserSetup();
    if (selectedSettings === "remote") void loadRemote();
    if (selectedSettings === "trackers") void refreshBTNetwork();
    if (selectedSettings === "media") void refreshMediaTools();
  }
  tabs.forEach((tab, index) => {
    tab.addEventListener("click", () => select(tab));
    tab.addEventListener("keydown", (event) => {
      const offset = event.key === "ArrowUp" || event.key === "ArrowLeft" ? -1
        : event.key === "ArrowDown" || event.key === "ArrowRight" ? 1 : 0;
      const next = event.key === "Home" ? tabs[0] : event.key === "End" ? tabs.at(-1)
        : offset ? tabs[(tabs.length + index + offset) % tabs.length] : undefined;
      if (!next) return;
      event.preventDefault();
      select(next);
      next.focus();
    });
  });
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
  const allBytes = jobs.reduce((sum, j) => sum + j.downloaded, 0);

  statAll.textContent = String(jobs.length);
  statActive.textContent = String(downloading.length);
  statDone.textContent = String(completed.length);
  statTotal.textContent = formatBytes(allBytes);
  const transferStatus = $("transfer-status");
  transferStatus.textContent = downloading.length ? `${downloading.length} 项传输中` : "空闲";
  transferStatus.classList.toggle("active", downloading.length > 0);

  statCount.textContent = `${jobs.length} 个任务`;
  statSpeed.textContent = downloading.length > 0 ? `${downloading.length} 个下载中 · ${formatSpeed(speed)}` : "";

  navActive.hidden = downloading.length === 0;
  navActive.textContent = String(downloading.length);

  // The engine lists jobs in queue order; "recent" means newest by creation.
  const newest = [...jobs].sort((a, b) => b.createdAt.localeCompare(a.createdAt));
  recentList.update(newest.slice(0, 4));
  recentEmpty.hidden = jobs.length > 0;

  const search = $<HTMLInputElement>("job-search").value.trim().toLocaleLowerCase();
  const category = $<HTMLSelectElement>("job-category").value;
  const shown = visibleJobs();
  // A row that vanished (removed elsewhere) must not stay in the selection.
  for (const id of [...selected]) {
    if (!jobs.some((j) => j.id === id)) selected.delete(id);
  }
  allList.update(shown);
  emptyTitle.textContent = search || category ? "没有匹配的任务" : FILTER_EMPTY[filter];
  listMeta.textContent = jobs.length > 0 ? `${shown.length} / ${jobs.length} 项` : "";
  syncBulk();
}

function renderSpeedHistory(): void {
  $("transfer-rate").textContent = `${formatBytes(liveSpeed)}/s`;
  const slot = Math.floor(Date.now() / 2000);
  const earliest = slot - historyBars.length + 1;
  for (const saved of samples.keys()) if (saved < earliest) samples.delete(saved);
  if ($("page-overview").hidden) return;
  const peak = Math.max(1, ...samples.values());
  historyBars.forEach((bar, index) => {
    const speed = samples.get(earliest + index) ?? 0;
    bar.style.height = speed ? `${Math.max(5, speed / peak * 100)}%` : "0";
    bar.title = `${formatBytes(speed)}/s`;
  });
}

function visibleJobs(): JobView[] {
  const search = $<HTMLInputElement>("job-search").value.trim().toLocaleLowerCase();
  const category = $<HTMLSelectElement>("job-category").value;
  return applyFilter(jobs).filter((job) => (!category || (job.category ?? "other") === category)
    && (!search || [job.fileName, job.url, job.finalUrl].some((value) => value.toLocaleLowerCase().includes(search))));
}

/** Shows the batch bar only while something is ticked, and keeps its count
 *  honest when rows disappear. */
function syncBulk(): void {
  bulkBar.hidden = selected.size === 0;
  bulkCount.textContent = `已选 ${selected.size} 项`;
}

function applyJobs(next: JobView[]): void {
  if (jobsLoaded && next.some((job) => job.bt?.awaitingFiles && !jobs.find(({ id }) => id === job.id)?.bt?.awaitingFiles)) {
    toast("种子文件清单已就绪，请在下载列表中选择文件。");
  }
  if (jobsLoaded && localStorage.getItem(soundKey) === "1") {
    const oldStatuses = new Map(jobs.map(({ id, status }) => [id, status]));
    const recent = next.filter(({ id, status }) => (status === "completed" || status === "error") && oldStatuses.get(id) !== status);
    if (recent.length > 0) void invoke("play_download_sound", { succeeded: recent.every(({ status }) => status === "completed") }).catch(() => {});
  }
  jobsLoaded = true;
  jobs = next;
  inbox.jobsChanged();
  if (!newTask.hidden) renderCaptureOptions();
  liveSpeed = jobs.reduce((speed, job) => speed + (job.status === "downloading" ? Math.max(0, job.speed) : 0), 0);
  const now = Math.floor(Date.now() / 2000);
  if (liveSpeed > 0) samples.set(now, Math.max(liveSpeed, samples.get(now) ?? 0));
  renderSpeedHistory();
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
    const area = (ev.target as HTMLElement).closest(".job-menu");
    for (const open of document.querySelectorAll<HTMLDetailsElement>(".job-menu[open]")) {
      if (open !== area) open.open = false;
    }
    const target = (ev.target as HTMLElement).closest("button.action") as HTMLButtonElement | null;
    if (!target) return;
    const id = target.dataset.id;
    const action = target.dataset.action;
    if (id && action) {
      if (area instanceof HTMLDetailsElement) area.open = false;
      void runAction(id, action);
    }
  });
  document.addEventListener("keydown", (event) => {
    if (event.key !== "Escape") return;
    for (const menu of document.querySelectorAll<HTMLDetailsElement>(".job-menu[open]")) menu.open = false;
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
      case "refresh-link":
        openDetail(id);
        $("replacement-url").focus();
        break;
      case "find-file":
        openDetail(id);
        document.querySelector<HTMLButtonElement>("#file-recovery button:not([hidden])")?.focus();
        break;
    }
  } catch (err) {
    toast(err instanceof Error ? err.message : String(err));
  }
}

async function copyText(value: string, message: string): Promise<void> {
  try {
    if (isTauri() && navigator.userAgent.includes("Windows")) await invoke("copy_task_text", { value });
    else await navigator.clipboard.writeText(value);
    toast(message);
  } catch {
    toast("无法写入剪贴板，请重试");
  }
}

function jobContextGroups(job: JobView, inDownloads: boolean): ContextGroup[] {
  const transfer: ContextAction[] = [];
  const destructive: ContextAction[] = [];
  for (const { action, label, danger } of actionsFor(job)) {
    if (action === "detail") continue;
    if (action === "cancel") {
      destructive.push({ label: "取消下载…", danger: true, run: async () => {
        try {
          const message = "取消后，归流会清理此任务未完成的下载数据。";
          const confirmed = isTauri()
            ? await (await import("@tauri-apps/plugin-dialog")).confirm(message, { title: "取消下载", kind: "warning" })
            : window.confirm(message);
          if (confirmed) await runAction(job.id, action);
        } catch (error) {
          toast(error instanceof Error ? error.message : String(error));
        }
      } });
    } else {
      const target = danger ? destructive : transfer;
      target.push({ label: action === "open" ? "打开文件" : action === "reveal" ? "在文件夹中显示" : label,
        danger, run: () => runAction(job.id, action) });
    }
  }
  const info: ContextAction[] = [];
  const link = job.magnet || job.url;
  if (link) info.push({ label: "复制下载链接", run: () => copyText(link, "已复制下载链接") });
  if (job.path) info.push({ label: "复制文件路径", run: () => copyText(job.path, "已复制文件路径") });
  if (!job.completedAt && job.kind === "http" && ["paused", "error"].includes(job.status)) {
    info.push({ label: "替换下载链接…", run: () => {
      openDetail(job.id);
      $("replacement-url").focus();
    } });
  }
  if (editableTrackers(job)) info.push({ label: "Tracker 设置…", run: () => {
    openDetail(job.id);
    jobTrackers.focus();
  } });
  if (job.completedAt && job.kind !== "torrent" && job.status === "completed") {
    info.push({ label: "找回或更新文件位置…", run: () => runAction(job.id, "find-file") });
  }
  info.push({ label: job.bt?.awaitingFiles ? "选择文件…" : "任务详情", run: () => openDetail(job.id) });

  const groups: ContextGroup[] = [{ actions: transfer }, { actions: info }];
  if (job.status !== "completed" && job.status !== "canceled") {
    groups.push({ label: "队列优先级", actions: (["high", "normal", "low"] as const).map((priority) => ({
      label: PRIORITY_LABEL[priority],
      checked: (job.priority || "normal") === priority,
      run: async () => {
        try {
          await api.setPriority(job.id, priority);
          toast(`已设为${PRIORITY_LABEL[priority]}`);
        } catch (error) {
          toast(error instanceof Error ? error.message : String(error));
        }
      },
    })) });
  }
  if (inDownloads && selected.size > 1 && selected.has(job.id)) {
    const picked = jobs.filter(({ id }) => selected.has(id));
    const actions: ContextAction[] = [];
    if (picked.some(canPauseJob)) actions.push({ label: "暂停所选任务", run: () => bulkAction("pause") });
    if (picked.some(canResumeJob)) actions.push({ label: "继续或重试所选任务", run: () => bulkAction("resume") });
    actions.push({ label: "导出所选链接…", run: exportLinks });
    actions.push({ label: "导出所选清单…", run: downloadWorkbench.exportCollection });
    groups.push({ label: `已选 ${picked.length} 项`, actions });
  }
  groups.push({ actions: destructive });
  return groups;
}

function downloadContext(target: Element): { anchor: HTMLElement; groups: ContextGroup[] } | undefined {
  if (!newTask.hidden || detailId || target.closest("input:not([type=checkbox]), textarea, select, [contenteditable]:not([contenteditable=false])")) return;
  const row = target.closest<HTMLElement>(".job");
  if (row) {
    const job = jobs.find(({ id }) => id === row.dataset.id);
    if (job) return { anchor: row, groups: jobContextGroups(job, jobListEl.contains(row)) };
    return;
  }
  const downloadArea = $("download-tasks");
  const inDownloads = !$("page-downloads").hidden && $("stage-body").contains(target);
  const recent = target.closest<HTMLElement>("#recent-tasks");
  if (!recent && !inDownloads) return;

  const add: ContextAction[] = [
    { label: "新建任务…", run: () => openNewTask("", "manual") },
    { label: "粘贴下载链接…", run: async () => {
      await openNewTask("", "manual");
      await pasteFromClipboard();
    } },
    { label: "导入链接…", run: () => $("link-file").click() },
  ];
  const list: ContextAction[] = [];
  if (inDownloads && visibleJobs().length) list.push({ label: "选择当前列表全部任务", run: () => {
    for (const { id } of visibleJobs()) selected.add(id);
    updateStats();
  } });
  if (inDownloads && selected.size) list.push({ label: "取消选择", run: () => {
    selected.clear();
    updateStats();
  } });
  if (inDownloads && (selected.size || visibleJobs().length)) list.push({ label: "导出链接…", run: exportLinks });
  if (recent) list.push({ label: "打开下载管理", run: () => setPage("downloads") });
  const queue: ContextAction[] = [];
  if (currentSettings) queue.push({ label: currentSettings.queuePaused ? "开始队列" : "暂停队列", run: () => changeQueue("toggle") });
  if (jobs.some(canPauseJob)) queue.push({ label: "暂停全部任务", run: () => changeQueue("pause-all") });
  return { anchor: recent ?? downloadArea, groups: [{ actions: add }, { actions: list }, { actions: queue }] };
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

function canPauseJob(job: JobView): boolean {
  return job.status === "downloading" || job.status === "queued";
}

function canResumeJob(job: JobView): boolean {
  return !job.bt?.awaitingFiles && !job.completedAt && (job.status === "paused" || job.status === "error" || (job.status === "queued" && !!job.startAt));
}

/** Applies a batch verb to every ticked row; rows that do not accept the verb
 *  are skipped instead of failing the whole batch. */
async function bulkAction(kind: string): Promise<void> {
  const targets = jobs.filter((j) => selected.has(j.id));
  if (targets.length === 0) return;
  let done = 0;
  let failed = 0;
  for (const job of targets) {
    try {
      if (kind === "pause" && canPauseJob(job)) {
        await api.pause(job.id);
      } else if (kind === "resume" && canResumeJob(job)) {
        await api.resume(job.id);
      } else if (kind === "remove") {
        // A running job is cancelled first: its partial file must go too.
        if (canPauseJob(job)) await api.cancel(job.id);
        else await api.remove(job.id);
        selected.delete(job.id);
      } else {
        continue;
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

function receiveCapture(capture: BrowserLink, source: Exclude<TaskSource, "manual">): void {
  const url = [...new Set(extractUrls(capture.url))].join("\n");
  if (!url) return;
  if (source === "clipboard") {
    inbox.add(url.split("\n"));
    return;
  }
  if (source === "extension") void invoke("show_main_window").catch(() => {});
  const activeUrl = newTask.hidden ? "" : extractUrls(urlField.value).join("\n");
  if (url === activeUrl || url === pendingUrl || capturedTasks.some((item) => item.url === url)) return;
  if (capturedTasks.length >= 16) {
    toast("待确认链接已满，请处理后重试");
    return;
  }
  capturedTasks.push({ ...capture, url, source });
  if (newTask.hidden) {
    openNextCapture();
  } else {
    toast(`已捕获链接，还有 ${capturedTasks.length} 组等待确认`);
  }
}

function openNextCapture(): void {
  if (!newTask.hidden) return;
  const next = capturedTasks.shift();
  if (next) void openNewTask(next.url, next.source, next.fileName, next.mediaUrls, next.sourceUrl);
}

async function openNewTask(url: string, from: TaskSource, fileName = "", mediaUrls: string[] = [], sourceUrl = "", inboxUrls: string[] = []): Promise<void> {
  if (!newTask.hidden) {
    toast("已有一个新建任务窗口在等确认");
    return;
  }
  pendingUrl = url;
  probedDraft = "";
  pendingMediaURLs = new Set(mediaUrls.flatMap((link) => extractUrls(link)));
  pendingBrowserSource = sourceUrl;
  pendingInbox = new Set(inboxUrls.map(linkIdentity));
  pendingSource = from;
  const version = ++draftVersion;
  sourceNote.hidden = from === "manual";
  if (from !== "manual") sourceNote.textContent = SOURCE_LABEL[from];
  urlField.value = url;
  startAtInput.value = "";
  startTaskButton.textContent = "开始下载";
  fileNameInput.value = fileName;
  dirInput.value = currentSettings?.downloadDir ?? "";
  connsInput.value = String(currentSettings?.connections ?? 8);
  probeInfo.hidden = true;
  probeInfo.textContent = "";
  taskHint.textContent = "";
  taskHint.className = "save-state";
  newTrackers.value = "";
  publicMagnet.checked = false;
  selectMagnetFiles.checked = false;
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
  const count = extractUrls(url).length;
  if (count > 1) {
    urlField.focus();
    probeInfo.hidden = false;
    probeInfo.textContent = `已捕获 ${count} 个链接 · 确认后按默认设置批量添加`;
    return;
  }
  if (isMagnet(url.trim())) {
    fileNameInput.focus();
    probeInfo.hidden = false;
    probeInfo.textContent = "磁力链接 · 开始后在后台抓取种子元数据";
    return;
  }
  if (mediaLink(url.trim())) {
    fileNameInput.focus();
    return;
  }
  fileNameInput.focus();
  probeInfo.hidden = false;
  probeInfo.textContent = "正在探测服务器…";
  const sameDraft = () => !newTask.hidden && draftVersion === version && urlField.value === url && !pendingSeed;

  try {
    const probe = await api.probe(url);
    if (!sameDraft()) return;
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
      probedDraft = probe.finalUrl;
    }
    renderCaptureOptions();
  } catch {
    if (!sameDraft()) return;
    probeInfo.textContent = "服务器没有回应探测请求，仍可直接尝试下载。";
  }
}

function closeNewTask(): void {
  newTask.hidden = true;
  newTaskBackdrop.hidden = true;
  pendingUrl = "";
  probedDraft = "";
  pendingBrowserSource = "";
  pendingInbox.clear();
  clearSeed();
  queueMicrotask(openNextCapture);
}

function dismissNewTask(): void {
  if (!startTaskButton.disabled) closeNewTask();
}

/** A torrent task takes its name and layout from the swarm, so the name and
 * connection fields would only mislead: hide them and say why. */
function syncTaskMode(): void {
  const torrent = pendingSeed !== null || isMagnet(urlField.value);
  newTask.classList.toggle("torrent-mode", torrent);
  const magnet = pendingSeed === null && extractUrls(urlField.value).some(isMagnet);
  const media = pendingSeed === null && extractUrls(urlField.value).some(mediaLink);
  newTask.classList.toggle("media-mode", media);
  $("new-trackers-row").hidden = pendingSeed === null && !magnet;
  $("new-public-magnet-row").hidden = !magnet;
  $("new-select-files-row").hidden = !magnet;
  if (pendingSeed) {
    probeInfo.hidden = false;
    probeInfo.textContent = "种子文件 · 文件名与大小由种子决定，保存位置是它所在的目录";
  } else if (isMagnet(urlField.value)) {
    probeInfo.hidden = false;
    probeInfo.textContent = "磁力链接 · 开始后在后台抓取种子元数据";
  } else if (media) {
    probeInfo.hidden = false;
    probeInfo.textContent = "媒体任务 · 解析视频或播放列表，下载后合并音视频";
  } else {
    probeInfo.hidden = true;
    probeInfo.textContent = "";
  }
  renderCaptureOptions();
}

function singleDraft(): BrowserLink | undefined {
  if (pendingSeed) return;
  const links = extractUrls(urlField.value);
  if (links.length === 1 && links[0]) {
    return { url: links[0], sourceUrl: links[0] === pendingUrl ? pendingBrowserSource : undefined };
  }
}

function renderCaptureOptions(): void {
  const draft = singleDraft();
  $("new-zip-preview").hidden = !draft || !/^https?:\/\//i.test(draft.url) ||
    !(/\.zip(?:[?#]|$)/i.test(draft.url) || /\.zip$/i.test(fileNameInput.value));
  const completed = draft && completedFor(draft, jobs);
  const recover = !completed && draft && pendingSource === "extension" ? recoveryFor(draft, jobs) : undefined;
  $("capture-options").hidden = !completed && !recover;
  $("capture-open").hidden = !completed;
  $("capture-recover").hidden = !recover;
  $("capture-match").textContent = completed ? `已有下载记录 · ${completed.fileName}`
    : recover ? `可接续 ${recover.fileName || "失败任务"} · 已下载 ${formatBytes(recover.downloaded)}` : "";
}

function wireCaptureOptions(): void {
  $("new-zip-preview").addEventListener("click", () => {
    const draft = singleDraft();
    if (!draft || startTaskButton.disabled) return;
    const address = draft.url === probedDraft && pendingUrl ? pendingUrl : draft.url;
    const dir = dirInput.value.trim();
    closeNewTask();
    setPage("tools");
    downloadWorkbench.previewZIP(address, dir);
  });
  $("capture-open").addEventListener("click", async () => {
    const draft = singleDraft();
    const job = draft && completedFor(draft, jobs);
    if (!job || startTaskButton.disabled) return;
    startTaskButton.disabled = laterTaskButton.disabled = true;
    try {
      await api.open(job.id);
      closeNewTask();
    } catch (error) {
      setHint(error instanceof Error ? error.message : String(error), true);
    } finally {
      startTaskButton.disabled = laterTaskButton.disabled = false;
    }
  });
  const recover = $<HTMLButtonElement>("capture-recover");
  recover.addEventListener("click", async () => {
    const draft = singleDraft();
    const job = draft && recoveryFor(draft, jobs);
    if (!draft || !job || startTaskButton.disabled) return;
    recover.disabled = startTaskButton.disabled = laterTaskButton.disabled = true;
    taskHint.textContent = "正在验证新链接…";
    taskHint.className = "save-state";
    try {
      await api.replaceUrl(job.id, draft.url, true);
      closeNewTask();
      toast("链接已更新，原任务将从断点继续");
    } catch (error) {
      setHint(error instanceof Error ? error.message : String(error), true);
    } finally {
      recover.disabled = startTaskButton.disabled = laterTaskButton.disabled = false;
    }
  });
}

function mediaLink(url: string): boolean { return pendingMediaURLs.has(url) || isMediaLink(url); }

/** Forgets a chosen .torrent file and its label. */
function clearSeed(): void {
  ++seedReadID;
  readingSeed = false;
  pendingSeed = null;
  seedPicker.setFiles([]);
  $("seed-picker-row").hidden = true;
  torrentFile.value = "";
  torrentPick.hidden = true;
  torrentPick.textContent = "";
}

/** Reads a chosen .torrent into base64 so it can travel as JSON. */
async function readSeedFile(file: File): Promise<void> {
  if (file.size > 2 * 1024 * 1024) return setHint("种子文件最大为 2 MiB。", true);
  const sequence = ++seedReadID;
  readingSeed = true;
  setHint("正在读取种子文件清单…");
  try {
    const data = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => resolve(String(reader.result).split(",", 2)[1] ?? "");
      reader.onerror = () => reject(new Error("这个种子文件读不出来"));
      reader.readAsDataURL(file);
    });
    const files = await api.previewTorrent(data);
    if (sequence !== seedReadID || newTask.hidden) return;
    pendingSeed = { name: file.name, data };
    torrentPick.hidden = false;
    torrentPick.textContent = `${file.name} · ${formatBytes(file.size)}`;
    seedPicker.setFiles(files);
    $("seed-picker-row").hidden = files.length < 2;
    urlField.value = "";
    syncTaskMode();
    setHint("");
  } catch (error) {
    if (sequence === seedReadID) setHint(error instanceof Error ? error.message : String(error), true);
  } finally {
    if (sequence === seedReadID) readingSeed = false;
  }
}

async function confirmNewTask(later = false): Promise<void> {
  if (startTaskButton.disabled) return;
  if (readingSeed) return setHint("请等种子文件清单读取完成。");
  let startAt: string | undefined;
  if (startAtInput.value && !later) {
    const date = new Date(startAtInput.value);
    if (!(date.getTime() > Date.now())) {
      taskHint.textContent = "请选择将来的开始时间。";
      taskHint.className = "save-state bad";
      startAtInput.focus();
      return;
    }
    startAt = date.toISOString();
  }
  const name = fileNameInput.value.trim();
  const dir = dirInput.value.trim();
  const conns = Number(connsInput.value);
  const priority = $<HTMLSelectElement>("new-priority").value as Priority;
  const common = { priority, later: later || undefined, startAt };
  try {
    const seed = pendingSeed;
    const files = seed ? seedPicker.selection() : undefined;
    if (files?.length === 0) throw new Error("请至少选择一个文件。");
    const trackers = trackerLines(newTrackers.value);
    const links = seed ? [] : [...new Set(extractUrls(expandLinkTemplates(urlField.value)))];
    if (!seed && links.length === 0) {
      urlField.focus();
      throw new Error("先填一个 HTTP(S) 链接或磁力链接。");
    }
    startTaskButton.disabled = true;
    laterTaskButton.disabled = true;
    taskHint.textContent = "正在创建任务…";
    taskHint.className = "save-state";
    const options = links.map((url) => ({
      ...common, url,
      sourceUrl: links.length === 1 && url === pendingUrl ? pendingBrowserSource || undefined : undefined,
      fileName: links.length === 1 ? name || undefined : undefined,
      dir: dir || undefined,
      connections: Number.isFinite(conns) && conns > 0 ? conns : undefined,
      trackers: isMagnet(url) ? trackers : undefined,
      publicMagnet: isMagnet(url) && publicMagnet.checked,
      selectFiles: isMagnet(url) && selectMagnetFiles.checked,
      kind: mediaLink(url) ? "media" as const : undefined,
    }));
    const payloads: Parameters<typeof api.createJob>[0][] = seed
      ? [{ ...common, kind: "torrent", seedFile: seed.data, seedName: seed.name, trackers, files }]
      : options;
    const addedToQueue: string[] = [];
    const create = async (payload: (typeof payloads)[number]) => {
      await api.createJob(payload);
      if (payload.url && pendingInbox.has(linkIdentity(payload.url))) addedToQueue.push(payload.url);
    };
    if (payloads.length === 1) await create(payloads[0]!);
    else {
      let failures = 0;
      for (const payload of payloads) {
        try { await create(payload); } catch { failures += 1; }
      }
      if (failures === payloads.length) throw new Error("批量添加失败，请检查链接和下载设置。");
      if (addedToQueue.length) inbox.remove(addedToQueue);
      closeNewTask();
      toast(`已添加 ${payloads.length - failures} 个任务${failures ? `，${failures} 个失败` : ""}`);
      return;
    }
    if (addedToQueue.length) inbox.remove(addedToQueue);
    closeNewTask();
    if (later || startAt) setHint(later ? "已添加到暂停任务，点击继续即可下载。" : "已设置定时下载。");
    else if (pendingSource !== "manual") setHint("已从外部添加任务。");
  } catch (err) {
    taskHint.textContent = err instanceof Error ? err.message : String(err);
    taskHint.className = "save-state bad";
  } finally {
    startTaskButton.disabled = false;
    laterTaskButton.disabled = false;
  }
}

// ---------- clipboard watch ----------

function renderQueue(settings: Settings): void {
  const button = $<HTMLButtonElement>("queue-toggle");
  button.textContent = settings.queuePaused ? "开始队列" : "暂停队列";
  button.disabled = false;
  const window = settings.queueWindow;
  $("queue-state").textContent = settings.queuePaused ? "新任务停止派发"
    : window?.start ? `每天 ${window.start}–${window.end} 派发` : "";
}

type QueueAction = "toggle" | "start-queue" | "pause-queue" | "pause-all";
let queueCommands = Promise.resolve();

function changeQueue(action: QueueAction): Promise<void> {
  queueCommands = queueCommands.then(async () => {
    const button = $<HTMLButtonElement>(action === "pause-all" ? "pause-all" : "queue-toggle");
    button.disabled = true;
    try {
      if (action === "pause-all") {
        await api.pauseAll();
        toast("已暂停进行中和等待中的任务");
      } else {
        const paused = action === "toggle" ? !currentSettings?.queuePaused : action === "pause-queue";
        currentSettings = await api.setQueuePaused(paused);
        renderQueue(currentSettings);
        toast(paused ? "队列已暂停派发" : "队列已恢复派发");
      }
    } catch (error) {
      toast(error instanceof Error ? error.message : String(error));
    } finally {
      button.disabled = action !== "pause-all" && !currentSettings;
    }
  });
  return queueCommands;
}

async function wireWindowActions(): Promise<void> {
  if (!isTauri()) return;
  const { listen } = await import("@tauri-apps/api/event");
  let processing = Promise.resolve();
  const read = () => {
    processing = processing.then(async () => {
      const actions = await invoke<string[]>("take_window_actions");
      for (const action of actions) {
        switch (action) {
          case "new-task":
            if (detailId) closeDetail();
            await openNewTask("", "manual");
            break;
          case "downloads":
            setPage("downloads");
            break;
          case "inbox":
            setPage("inbox");
            break;
          case "clipboard-settings":
            setPage("settings");
            $("settings-tab-clipboard").click();
            break;
          case "browser-setup": {
            setPage("settings");
            const tab = $("settings-tab-browser");
            tab.click();
            if (newTask.hidden && !detailId) tab.focus();
            break;
          }
          case "start-queue":
          case "pause-queue":
          case "pause-all":
            await changeQueue(action);
            break;
        }
      }
    }).catch((error: unknown) => toast(error instanceof Error ? error.message : String(error)));
  };
  const unlisten = await listen("window-actions", read);
  window.addEventListener("beforeunload", unlisten, { once: true });
  read();
}

function wireDownloadTools(): void {
  $("job-search").addEventListener("input", updateStats);
  $("job-category").addEventListener("change", updateStats);
  $("queue-toggle").addEventListener("click", () => void changeQueue("toggle"));
  $("pause-all").addEventListener("click", () => void changeQueue("pause-all"));

  const input = $<HTMLInputElement>("link-file");
  $("import-links").addEventListener("click", () => input.click());
  input.addEventListener("change", async () => {
    const file = input.files?.[0];
    input.value = "";
    if (!file) return;
    if (!newTask.hidden) return toast("请先处理当前下载确认窗");
    try {
      if (file.size > 256 * 1024) throw new Error("请导入小于 256 KB 的纯文本链接列表。");
      const text = await file.text();
      if (extractUrls(expandLinkTemplates(text)).length === 0) throw new Error("文件里没有可用的下载链接。");
      if (!newTask.hidden) return toast("请先处理当前下载确认窗");
      await openNewTask("", "manual");
      urlField.value = text.trim();
      syncTaskMode();
    } catch (error) {
      toast(error instanceof Error ? error.message : String(error));
    }
  });
  $("export-links").addEventListener("click", exportLinks);
}

function exportLinks(): void {
  const rows = selected.size ? jobs.filter((job) => selected.has(job.id)) : visibleJobs();
  const links = [...new Set(rows.flatMap((job) => extractUrls(job.magnet || job.url)))];
  if (!links.length) return toast("当前没有可导出的链接");
  const url = URL.createObjectURL(new Blob([links.join("\r\n") + "\r\n"], { type: "text/plain;charset=utf-8" }));
  const anchor = document.createElement("a");
  anchor.href = url;
  anchor.download = "归流链接.txt";
  anchor.click();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}

async function pushClipboardSetting(): Promise<void> {
  if (isTauri()) await invoke("set_clipboard_watch", { enabled: clipboardEnabled(), suffixes: clipboardSuffixes() });
}

function wireClipboardSettings(): void {
  $<HTMLInputElement>("set-clipboard").checked = clipboardEnabled();
  suffixField.value = clipboardSuffixes().join("  ");
  const count = $("clipboard-count");
  function refreshCount(): void {
    try { count.textContent = `${parseSuffixes(suffixField.value).length} 个后缀`; }
    catch { count.textContent = ""; }
  }
  suffixField.addEventListener("input", () => {
    suffixField.removeAttribute("aria-invalid");
    refreshCount();
  });
  $("clipboard-defaults").addEventListener("click", () => {
    suffixField.value = DEFAULT_SUFFIXES.join("  ");
    suffixField.removeAttribute("aria-invalid");
    refreshCount();
  });
  refreshCount();
}

async function saveClipboardRules(): Promise<void> {
  let suffixes: string[];
  try {
    suffixes = parseSuffixes(suffixField.value);
  } catch (error) {
    suffixField.setAttribute("aria-invalid", "true");
    suffixField.focus();
    saveState.textContent = error instanceof Error ? error.message : String(error);
    saveState.className = "save-state bad";
    return;
  }
  const enabled = $<HTMLInputElement>("set-clipboard").checked;
  settingsSave.disabled = true;
  try {
    if (isTauri()) await invoke("set_clipboard_watch", { enabled, suffixes });
    saveClipboardPreferences(enabled, suffixes);
    suffixField.value = suffixes.join("  ");
    suffixField.removeAttribute("aria-invalid");
    $("clipboard-count").textContent = `${suffixes.length} 个后缀`;
    saveState.textContent = "监听规则已保存";
    saveState.className = "save-state ok";
  } catch (error) {
    saveState.textContent = error instanceof Error ? error.message : String(error);
    saveState.className = "save-state bad";
  } finally {
    settingsSave.disabled = false;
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

const browsers = { chrome: "Chrome", edge: "Edge" } as const;
type Browser = keyof typeof browsers;
type BrowserSetupInfo = Record<Browser, { available: boolean; store: boolean }> & { folder: string | null };

async function loadBrowserSetup(): Promise<void> {
  const note = $("extension-setup-note");
  try {
    const info = await invoke<BrowserSetupInfo>("browser_extension_setup");
    for (const browser of Object.keys(browsers) as Browser[]) {
      const button = $<HTMLButtonElement>(`extension-${browser}`);
      const { available, store } = info[browser];
      button.disabled = !available || (!store && !info.folder);
      button.textContent = !available ? `未检测到 ${browsers[browser]}`
        : store ? `在 ${browsers[browser]} 商店添加` : `打开 ${browsers[browser]} 扩展页`;
    }
    $<HTMLInputElement>("extension-folder").value = info.folder ?? "";
    $("bundled-extension").hidden = !info.folder;
    note.textContent = info.chrome.store || info.edge.store ? "打开商店后，在浏览器中确认添加。"
      : info.folder ? "本地扩展首次加载需要在浏览器中确认。" : "找不到随附的扩展文件，请重新安装归流。";
  } catch {
    note.textContent = "请在 Windows 版归流中打开扩展安装指引。";
  }
}

function wireBrowserSetup(): void {
  for (const browser of Object.keys(browsers) as Browser[]) {
    $(`extension-${browser}`).addEventListener("click", () => {
      void invoke("open_browser_extension_setup", { browser })
        .catch((error: unknown) => toast(error instanceof Error ? error.message : String(error)));
    });
  }
  $("copy-extension-folder").addEventListener("click", () => {
    const path = $<HTMLInputElement>("extension-folder").value;
    if (path) void copyText(path, "已复制扩展目录");
  });
}

function wireClipboardWatch(): void {
  void import("@tauri-apps/api/event")
    .then(({ listen }) =>
      listen<string>("clipboard-link", (event) => {
        const link = typeof event.payload === "string" ? event.payload.trim() : "";
        if (!link || !clipboardEnabled()) return;
        receiveCapture({ url: link }, "clipboard");
      }),
    )
    .then(pushClipboardSetting)
    .catch(() => {
      // Not running inside Tauri; the composer still works by hand.
    });
}

// ---------- settings ----------

function trackerLines(value: string): string[] {
  return [...new Set(value.split(/\r?\n/).map((line) => line.trim()).filter(Boolean))];
}

function editableTrackers(job: JobView): boolean {
  return job.kind === "torrent" && job.status !== "canceled" && job.status !== "completed";
}

function mergeTrackerSource(field: HTMLTextAreaElement, imported: string[]): number {
  const existing = trackerLines(field.value);
  const merged = [...new Set([...existing, ...imported])];
  if (merged.length > 128) throw new Error("合并后超过 128 个地址，请先精简现有列表。");
  field.value = merged.join("\n");
  return merged.length - existing.length;
}

async function refreshBTNetwork(): Promise<void> {
  const state = $("bt-network-state");
  try {
    const info = await api.getBTNetwork();
    state.dataset.state = info.port ? "ok" : "";
    state.textContent = info.port
      ? `监听 ${info.port}${info.fallbackPort ? "（临时端口）" : ""} · IPv6 ${info.ipv6 ? "已监听" : "未监听"} · DHT ${info.dhtNodes} 个已知节点`
      : "启动 BT 任务后可查看实际监听端口和 DHT 节点数。";
  } catch (error) {
    state.dataset.state = "bad";
    state.textContent = error instanceof Error ? error.message : String(error);
  }
}

async function refreshMediaTools(): Promise<void> {
  try {
    const tools = await api.mediaTools();
    $("media-ytdlp").textContent = tools.ytDlp || "未检测到";
    $("media-ffmpeg").textContent = tools.ffmpeg || "未检测到";
    $("media-js").textContent = tools.jsRuntime || "未检测到";
  } catch {
    for (const id of ["media-ytdlp", "media-ffmpeg", "media-js"]) $(id).textContent = "检测失败";
  }
}

function renderBTPreferences(settings: Settings): void {
  $<HTMLInputElement>("bt-port").value = String(settings.btNetwork?.port ?? 51413);
  $<HTMLInputElement>("bt-ipv6").checked = !settings.btNetwork?.disableIPv6;
  $<HTMLInputElement>("bt-mapping").checked = !!settings.btNetwork?.portMapping;
  $<HTMLInputElement>("bt-bootstrap").checked = !!settings.btNetwork?.bootstrapTrackers;
}

function wireTrackerImport(): void {
  const buttons = [...document.querySelectorAll<HTMLButtonElement>("[data-tracker-source]")];
  const status = $("tracker-import-status");
  for (const button of buttons) button.addEventListener("click", async () => {
    const source = button.dataset.trackerSource as TrackerSource;
    for (const item of buttons) item.disabled = true;
    status.textContent = "正在获取公开 Tracker 列表…";
    try {
      const count = mergeTrackerSource(globalTrackers, await api.getTrackers(source));
      status.textContent = `已合并 ${count} 个新地址，点击保存设置后生效。`;
    } catch (error) {
      status.textContent = error instanceof Error ? error.message : String(error);
    } finally {
      for (const item of buttons) item.disabled = false;
    }
  });
}

async function loadSettings(): Promise<void> {
  try {
    const s = await api.getSettings();
    currentSettings = s;
    presets.load(s.downloadPresets ?? []);
    globalTrackers.value = s.torrentTrackers?.join("\n") ?? "";
    renderBTPreferences(s);
    renderQueue(s);
    $<HTMLInputElement>("set-dir").value = s.downloadDir;
    $<HTMLInputElement>("set-connections").value = String(s.connections);
    $<HTMLInputElement>("set-concurrent").value = String(s.maxConcurrent);
    $<HTMLInputElement>("set-speed-limit").value = String(s.speedLimitKBps);
    $<HTMLInputElement>("set-proxy").value = s.proxy;
    $<HTMLInputElement>("set-autoreveal").checked = s.autoOpenFolder;
    $<HTMLInputElement>("set-event-sounds").checked = localStorage.getItem(soundKey) === "1";
    $<HTMLInputElement>("queue-start").value = s.queueWindow?.start ?? "";
    $<HTMLInputElement>("queue-end").value = s.queueWindow?.end ?? "";
    try {
      autostartEnabled = await invoke<boolean>("get_autostart");
      const autostart = $<HTMLInputElement>("set-autostart");
      autostart.checked = autostartEnabled;
      autostart.disabled = false;
    } catch {
      // The browser debug build and non-Windows platforms leave the option disabled.
    }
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
  if (selectedSettings === "clipboard") return saveClipboardRules();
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
    queueWindow: { start: $<HTMLInputElement>("queue-start").value, end: $<HTMLInputElement>("queue-end").value },
    torrentTrackers: trackerLines(globalTrackers.value),
    downloadPresets: presets.values(),
    btNetwork: {
      port: Number($<HTMLInputElement>("bt-port").value),
      disableIPv6: !$<HTMLInputElement>("bt-ipv6").checked,
      portMapping: $<HTMLInputElement>("bt-mapping").checked,
      bootstrapTrackers: $<HTMLInputElement>("bt-bootstrap").checked,
    },
  };
  try {
    const saved = await api.putSettings(payload);
    currentSettings = saved;
    presets.load(saved.downloadPresets ?? []);
    globalTrackers.value = saved.torrentTrackers?.join("\n") ?? "";
    renderBTPreferences(saved);
    localStorage.setItem(soundKey, $<HTMLInputElement>("set-event-sounds").checked ? "1" : "0");
    renderQueue(saved);
    $<HTMLInputElement>("set-connections").value = String(saved.connections);
    $<HTMLInputElement>("set-concurrent").value = String(saved.maxConcurrent);
    $<HTMLInputElement>("set-speed-limit").value = String(saved.speedLimitKBps);
    const desiredAutostart = $<HTMLInputElement>("set-autostart").checked;
    if (autostartEnabled !== undefined && desiredAutostart !== autostartEnabled) {
      try {
        await invoke("set_autostart", { enabled: desiredAutostart });
        autostartEnabled = desiredAutostart;
      } catch {
        throw new Error("其他设置已保存，无法修改 Windows 开机自启。");
      }
    }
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
    kbps.textContent = [limit.kbps > 0 ? `${limit.kbps} KB/s` : "", limit.connections ? `${limit.connections} 路` : ""].filter(Boolean).join(" · ") || "不限";
    const del = document.createElement("button");
    del.type = "button";
    del.className = "site-remove";
    del.title = "删除这条站点规则";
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
    const connectionsInput = $<HTMLInputElement>("site-connections");
    const host = hostInput.value.trim().toLowerCase().replace(/^https?:\/\//, "").replace(/\/.*$/, "");
    const kbps = Number(kbpsInput.value);
    const connections = Number(connectionsInput.value);
    if (!host) {
      setHint("先填要点名的域名，比如 example.com", true);
      return;
    }
    if (!Number.isSafeInteger(kbps) || kbps < 0 || !Number.isSafeInteger(connections) || connections < 0 || connections > 32 || (!kbps && !connections)) {
      setHint("请填写限速或 1–32 的连接数上限。", true);
      return;
    }
    renderSites([...siteLimits.filter((l) => l.host !== host), { host, kbps, connections }]);
    hostInput.value = "";
    kbpsInput.value = "";
    connectionsInput.value = "";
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
  fileRecovery.reset();
  detailSelectionId = "";
  jobTrackers.value = job.trackers?.join("\n") ?? "";
  jobPublicMagnet.checked = !!job.publicMagnet;
  $("job-trackers-status").textContent = "";
  $<HTMLInputElement>("replacement-url").value = "";
  $("replacement-status").textContent = "";
  renderDetail(job);
  $("detail").hidden = false;
  $("detail-backdrop").hidden = false;
}

function closeDetail(): void {
  detailId = "";
  fileRecovery.reset();
  detailSelectionId = "";
  $("detail").hidden = true;
  $("detail-backdrop").hidden = true;
}

function renderDetail(job: JobView): void {
  $("detail-name").textContent = job.fileName || job.url;
  const status = $("detail-status");
  status.dataset.status = job.status;
  const statusTextEl = status.querySelector(".job-status-text");
  const diagnosis = job.diagnosis ? DIAGNOSIS[job.diagnosis] : undefined;
  if (statusTextEl) statusTextEl.textContent = diagnosis?.[0] ?? STATUS_TEXT[job.status];
  fileRecovery.render(job);

  const rows: Array<[string, string]> = [
    ["来源地址", job.url],
    ["最终地址", job.finalUrl || job.url],
    ["保存位置", job.path || job.dir],
    ["大小", job.totalSize > 0 ? formatBytes(job.totalSize) : "未知"],
    ["已下载", formatBytes(job.downloaded)],
  ];
  if (job.kind === "http") {
    rows.push(["连接数", job.connections > 0 ? `${job.connections}${job.supportsRange ? "" : "（单流）"}` : "—"]);
  }
  rows.push(
    ["优先级", job.priority === "high" ? "高" : job.priority === "low" ? "低" : "普通"],
    ["内容类型", job.contentType || "—"],
    ["创建时间", stamp(job.createdAt)],
    ["完成时间", stamp(job.completedAt)],
  );
  if (job.error) rows.push(["错误", job.error]);
  if (diagnosis) rows.push(["当前判断", diagnosis[1]]);
  if (job.archiveEntry) rows.push(["ZIP 条目", job.archiveEntry]);
  if (job.fingerprint) rows.push(["文件指纹", job.fingerprint]);
  if (job.checksum) rows.push(["SHA-256", {
    checking: "正在校验", verified: "校验通过", missing: "未找到可用的校验文件", mismatch: "校验不匹配", error: "无法完成校验",
  }[job.checksum]]);
  if (job.startAt) rows.push(["计划开始", stamp(job.startAt)]);
  $("refresh-job-url").hidden = !!job.completedAt || job.kind !== "http" || (job.status !== "paused" && job.status !== "error");
  $("edit-job-trackers").hidden = !editableTrackers(job);
  $("torrent-selection").hidden = !job.bt?.awaitingFiles;
  if (job.bt?.awaitingFiles && detailSelectionId !== job.id) void loadTorrentSelection(job.id);
  $("job-public-magnet-row").hidden = !job.magnet || !!job.bt?.metadataReady;
  if (job.kind === "torrent") {
    rows.splice(5, 0, ["对等连接", job.peers > 0 ? `${job.peers} 个` : "尚未连上"]);
    if (job.bt?.awaitingFiles) rows.push(["BT 阶段", "等待选择文件"]);
    if (job.bt && job.status === "downloading") {
      rows.push(["BT 阶段", job.bt.metadataReady ? "传输文件" : "获取种子元数据"],
        ["已知节点 / 做种者", `${job.bt.knownPeers} / ${job.bt.seeders}`],
        ["当前 Tracker", `${job.bt.trackerCount} 个${job.bt.bootstrapActive ? " · 正在辅助获取元数据" : ""}`]);
    }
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
  const torrent = job.kind !== "http";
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

async function loadTorrentSelection(id: string): Promise<void> {
  detailSelectionId = id;
  const button = $<HTMLButtonElement>("confirm-torrent-selection");
  const status = $("torrent-selection-state");
  button.disabled = true;
  jobFilePicker.setFiles([]);
  status.textContent = "正在加载种子文件清单…";
  try {
    const files = await api.torrentFiles(id);
    if (detailId !== id || detailSelectionId !== id) return;
    jobFilePicker.setFiles(files);
    status.textContent = "";
    button.disabled = false;
    $("torrent-selection").scrollIntoView({ block: "nearest" });
  } catch (error) {
    if (detailId === id && detailSelectionId === id) status.textContent = error instanceof Error ? error.message : String(error);
  }
}

function wireDetail(): void {
  $("torrent-selection").addEventListener("submit", async (event) => {
    event.preventDefault();
    const id = detailId;
    const indices = jobFilePicker.selectedIndices();
    const status = $("torrent-selection-state");
    const button = $<HTMLButtonElement>("confirm-torrent-selection");
    if (!id || button.disabled) return;
    if (!indices.length) { status.textContent = "请至少选择一个文件。"; return; }
    button.disabled = true;
    try {
      const job = await api.selectTorrentFiles(id, indices);
      if (detailId === id) renderDetail(job);
    } catch (error) {
      if (detailId === id) {
        status.textContent = error instanceof Error ? error.message : String(error);
        button.disabled = false;
      }
    }
  });
  const importTrackers = $<HTMLButtonElement>("import-job-trackers");
  importTrackers.addEventListener("click", async () => {
    const id = detailId;
    const status = $("job-trackers-status");
    importTrackers.disabled = true;
    status.textContent = "正在获取精选列表…";
    try {
      const addresses = await api.getTrackers("ngosang");
      if (detailId === id) {
        const count = mergeTrackerSource(jobTrackers, addresses);
        status.textContent = `已合并 ${count} 个新地址，点击保存 Tracker 后生效。`;
      }
    } catch (error) {
      if (detailId === id) status.textContent = error instanceof Error ? error.message : String(error);
    } finally {
      importTrackers.disabled = false;
    }
  });
  $("edit-job-trackers").addEventListener("submit", async (event) => {
    event.preventDefault();
    const id = detailId;
    const button = $<HTMLButtonElement>("save-job-trackers");
    const status = $("job-trackers-status");
    if (!id || button.disabled) return;
    button.disabled = true;
    try {
      const job = await api.setTrackers(id, trackerLines(jobTrackers.value), jobPublicMagnet.checked);
      if (detailId === id) {
        jobTrackers.value = job.trackers?.join("\n") ?? "";
        status.textContent = job.bt?.bootstrapActive ? "已启用补充 Tracker，正在查找种子元数据。" : "已保存补充 Tracker。";
      }
    } catch (error) {
      if (detailId === id) status.textContent = error instanceof Error ? error.message : String(error);
    } finally {
      button.disabled = false;
    }
  });
  $("refresh-job-url").addEventListener("submit", async (event) => {
    event.preventDefault();
    const id = detailId;
    const input = $<HTMLInputElement>("replacement-url");
    const button = $<HTMLButtonElement>("replace-url");
    const status = $("replacement-status");
    if (!id || button.disabled) return;
    button.disabled = true;
    status.textContent = "正在验证文件…";
    try {
      await api.replaceUrl(id, input.value.trim());
      if (detailId === id) {
        input.value = "";
        status.textContent = "地址已更新。点击任务的「继续」恢复下载。";
      }
    } catch (error) {
      if (detailId === id) status.textContent = error instanceof Error ? error.message : String(error);
    } finally {
      button.disabled = false;
    }
  });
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
  presets = wirePresets();
  downloadWorkbench = wireDownloadWorkbench(
    () => selected.size ? jobs.filter((job) => selected.has(job.id)) : visibleJobs(),
    () => currentSettings?.downloadDir ?? "",
    pickDirInto,
    toast,
  );
  fileRecovery = wireFileRecovery((job) => applyJobs(jobs.map((old) => old.id === job.id ? job : old)));
  inbox = wireInbox(() => jobs, (urls) => {
    if (urls.length) void openNewTask(urls.join("\n"), "clipboard", "", [], "", urls);
  }, async (id) => {
    try { await api.open(id); } catch (error) { toast(error instanceof Error ? error.message : String(error)); }
  });
  wireCaptureOptions();
  wireNavigation();
  wireSettingsTabs();
  wireBrowserSetup();
  wireTrackerImport();
  $("bt-network-refresh").addEventListener("click", () => void refreshBTNetwork());
  $("refresh-media-tools").addEventListener("click", () => void refreshMediaTools());
  wireClipboardSettings();
  wireFilters();
  wireDownloadTools();
  wireBulk();
  wireJobActions();
  wireContextMenu($("context-menu"), downloadContext);
  wireDropTarget();
  wireWindowControls();
  wireClipboardWatch();
  wireSites();
  wireDetail();
  wireReorder();
  wirePower();
  $("add-task").addEventListener("click", () => openNewTask("", "manual"));
  $("paste-new-url").addEventListener("click", () => void pasteFromClipboard());
  $("pick-torrent").addEventListener("click", () => torrentFile.click());
  torrentFile.addEventListener("change", () => {
    const file = torrentFile.files?.[0];
    if (file) void readSeedFile(file);
  });
  urlField.addEventListener("input", () => { probedDraft = ""; syncTaskMode(); });
  fileNameInput.addEventListener("input", renderCaptureOptions);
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

  startTaskButton.addEventListener("click", () => void confirmNewTask());
  laterTaskButton.addEventListener("click", () => void confirmNewTask(true));
  startAtInput.addEventListener("input", () => {
    startTaskButton.textContent = startAtInput.value ? "设为定时下载" : "开始下载";
  });
  $("close-new-task").addEventListener("click", dismissNewTask);
  $("cancel-new-task").addEventListener("click", dismissNewTask);
  newTaskBackdrop.addEventListener("click", dismissNewTask);
  document.addEventListener("keydown", (ev) => {
    if (ev.key === "Escape" && !newTask.hidden) dismissNewTask();
  });
  for (const el of [fileNameInput, dirInput, connsInput]) {
    el.addEventListener("keydown", (ev) => {
      if (ev.key === "Enter") {
        ev.preventDefault();
        void confirmNewTask();
      }
    });
  }
  history.append(...historyBars);
  const historyTimer = window.setInterval(renderSpeedHistory, 2000);
  window.addEventListener("beforeunload", () => {
    window.clearInterval(historyTimer);
    unsubscribe();
  });

  try {
    setEngine(await resolveEngine());
    const health = await api.health();
    const version = `v${health.version}`;
    $("about-version").textContent = version;
    $("stat-engine").textContent = version;
    statVersion.textContent = `归流 ${version}`;
    showIngestState(health.ingestPort, health.ingestReady);
    // Settings need the engine URL, so they load only after setEngine above.
    await loadSettings();
    downloadWorkbench.start();
  } catch (err) {
    engineState.textContent = "引擎未连接";
    engineState.classList.add("failed");
    setHint(`无法连接下载引擎：${err instanceof Error ? err.message : String(err)}`, true);
    $("ingest-state").textContent = "下载引擎未连接。";
    return;
  } finally {
    void wireWindowActions().catch((error: unknown) => toast(error instanceof Error ? error.message : String(error)));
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
      liveSpeed = 0;
      renderSpeedHistory();
    },
    (link) => receiveCapture(link, "extension"),
    updatePower,
  );
}

void boot();
