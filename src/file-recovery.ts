import { tr } from "./i18n";
import { api } from "./api";
import type { JobView } from "./types";

export function wireFileRecovery(onUpdated: (job: JobView) => void) {
  const panel = document.getElementById("file-recovery")!;
  const index = document.querySelector<HTMLButtonElement>("#file-index")!;
  const locate = document.querySelector<HTMLButtonElement>("#file-locate")!;
  const relink = document.querySelector<HTMLButtonElement>("#file-relink")!;
  const match = document.getElementById("file-match")!;
  const choices = document.querySelector<HTMLSelectElement>("#file-match-path")!;
  const state = document.getElementById("file-recovery-status")!;
  let current: JobView | undefined;
  let running: AbortController | undefined;

  function notice(text: string, bad = false): void {
    state.textContent = text;
    state.dataset.state = bad ? "bad" : "";
  }

  function render(job: JobView): void {
    current = job;
    panel.hidden = !job.completedAt || job.kind === "torrent" || job.kind === "site" || !job.path;
    index.hidden = !!job.fingerprint;
    locate.hidden = !job.fingerprint;
    index.disabled = !!running || job.diagnosis === "file_missing";
    locate.disabled = relink.disabled = !!running;
    if (!job.fingerprint && !state.textContent) {
      notice(job.diagnosis === "file_missing" ? tr("这条旧记录还没有文件指纹，需要原文件才能登记。")
        : tr("旧记录可在原文件仍存在时登记 SHA-256。"));
    }
  }

  async function task(text: string, work: (job: JobView, signal: AbortSignal) => Promise<void>): Promise<void> {
    if (!current || running) return;
    const job = current;
    const controller = new AbortController();
    running = controller;
    notice(text);
    render(job);
    try {
      await work(job, controller.signal);
    } catch (error) {
      if (!controller.signal.aborted) notice(error instanceof Error ? error.message : String(error), true);
    } finally {
      if (running === controller) {
        running = undefined;
        if (current?.id === job.id) render(current);
      }
    }
  }

  index.addEventListener("click", () => void task(tr("正在读取文件指纹…"), async (job, signal) => {
    const updated = await api.indexFile(job.id, signal);
    if (signal.aborted) return;
    onUpdated(updated);
    notice(tr("已登记文件指纹。"));
  }));
  locate.addEventListener("click", () => void task(tr("请选择要搜索的目录。"), async (job, signal) => {
    const { open } = await import("@tauri-apps/plugin-dialog");
    if (signal.aborted) return;
    const dir = await open({ directory: true, multiple: false, title: tr("选择搜索范围") });
    if (signal.aborted) return;
    if (typeof dir !== "string") return notice("");
    match.hidden = true;
    notice(tr("正在比对文件大小和 SHA-256…"));
    const found = await api.locateFile(job.id, dir, signal);
    if (signal.aborted) return;
    choices.replaceChildren(...found.matches.map((path) => new Option(path, path)));
    match.hidden = found.matches.length === 0;
    notice(tr("{0} · 已搜索 {1} 项{2}", found.matches.length ? tr("找到 {0} 个匹配文件", found.matches.length) : tr("没有找到匹配文件"), found.scanned, found.limited ? tr(" · 搜索达到上限或部分目录不可读") : ""));
  }));
  relink.addEventListener("click", () => void task(tr("正在复核所选文件…"), async (job, signal) => {
    const path = choices.value;
    if (!path) return;
    const updated = await api.relinkFile(job.id, path, signal);
    if (signal.aborted) return;
    match.hidden = true;
    onUpdated(updated);
    notice(tr("已更新任务的文件位置。"));
  }));
  return {
    render,
    reset() {
      running?.abort();
      running = undefined;
      current = undefined;
      choices.replaceChildren();
      match.hidden = true;
      notice("");
    },
  };
}
