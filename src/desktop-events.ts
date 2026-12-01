import { invoke, isTauri } from "@tauri-apps/api/core";
import { api } from "./api";
import { tr } from "./i18n";
import { DIAGNOSIS } from "./ui";
import type { AppUpdate, JobView } from "./types";

const $ = <T extends HTMLElement>(id: string): T => document.getElementById(id) as T;
const noticeComplete = "guiliu.notifyComplete";
const noticeError = "guiliu.notifyError";
const startupUpdates = "guiliu.checkUpdatesOnStart";
const releasePage = "https://github.com/Wu-XiCheng/GuiLiu/releases/latest";
const message = (error: unknown) => error instanceof Error ? error.message : String(error);
type Toast = (text: string) => void;

export function notifyTransitions(jobs: JobView[], previous: JobView[]): void {
  if (!isTauri()) return;
  const seen = new Map(previous.map(({ id, status }) => [id, status]));
  for (const job of jobs) {
    if (job.status !== "completed" && job.status !== "error") continue;
    const succeeded = job.status === "completed";
    if (seen.get(job.id) === job.status || localStorage.getItem(succeeded ? noticeComplete : noticeError) !== "1") continue;
    const name = job.fileName || tr("下载任务");
    const reason = !succeeded && job.diagnosis ? DIAGNOSIS[job.diagnosis]?.[0] : undefined;
    const body = reason ? `${name}\n${reason}` : name;
    void invoke("notify_download", {
      jobId: job.id,
      title: succeeded ? tr("归流 · 下载完成") : tr("归流 · 下载失败"),
      body: body.slice(0, 350),
    }).catch((error: unknown) => console.warn(error));
  }
}

export function wireNotifications(toast: Toast, open: (id: string) => Promise<void>): void {
  for (const [id, key] of [["notify-complete", noticeComplete], ["notify-error", noticeError]] as const) {
    const input = $<HTMLInputElement>(id);
    input.checked = localStorage.getItem(key) === "1";
    input.addEventListener("change", () => localStorage.setItem(key, input.checked ? "1" : "0"));
  }
  $("test-notification").addEventListener("click", async () => {
    try {
      if (!isTauri()) throw new Error(tr("请在安装后的桌面应用中测试 Windows 通知。"));
      await invoke("notify_download", { jobId: null, title: tr("归流"), body: tr("Windows 通知测试") });
      toast(tr("已向 Windows 提交通知。"));
    } catch (error) {
      toast(message(error));
    }
  });
  if (isTauri()) {
    void import("@tauri-apps/api/event").then(({ listen }) =>
      listen<string>("notification-job", ({ payload }) => void open(payload).catch((error) => toast(message(error)))))
      .then((stop) => window.addEventListener("beforeunload", stop, { once: true }))
      .catch((error: unknown) => console.warn(error));
  }
}

export function wireUpdates(toast: Toast): () => void {
  const check = $<HTMLButtonElement>("check-updates");
  const installer = $<HTMLButtonElement>("download-update");
  const auto = $<HTMLInputElement>("check-updates-on-start");
  const status = $("update-status");
  let found: AppUpdate | undefined;
  let downloading = false;
  auto.checked = localStorage.getItem(startupUpdates) === "1";
  auto.addEventListener("change", () => localStorage.setItem(startupUpdates, auto.checked ? "1" : "0"));

  async function find(background = false): Promise<void> {
    if (check.disabled) return;
    check.disabled = true;
    installer.hidden = true;
    status.textContent = tr("正在检查发行版…");
    try {
      found = await api.checkUpdate();
      installer.hidden = !found.available || !found.installer;
      status.textContent = found.available
        ? tr("发现新版本 {0}，当前为 {1}。", found.latest, found.current)
        : tr("当前版本 {0}，暂无可用更新（正式发行版 {1}）。", found.current, found.latest);
      if (background && found.available) toast(status.textContent);
    } catch (error) {
      status.textContent = message(error);
    } finally {
      check.disabled = false;
    }
  }

  check.addEventListener("click", () => void find());
  $("open-releases").addEventListener("click", async () => {
    try {
      if (isTauri()) await invoke("open_official_releases");
      else window.open(releasePage, "_blank", "noopener,noreferrer");
    } catch (error) {
      toast(message(error));
    }
  });
  installer.addEventListener("click", async () => {
    if (!found?.installer || downloading) return;
    downloading = installer.disabled = true;
    try {
      await api.downloadUpdate(found.latest);
      status.textContent = tr("安装包已加入下载队列。");
      installer.hidden = true;
    } catch (error) {
      status.textContent = message(error);
    } finally {
      downloading = installer.disabled = false;
    }
  });
  return () => { if (auto.checked) void find(true); };
}
