import { language, tr } from "./i18n";
import type { JobView } from "./types";

const storageKey = "guiliu.downloadInbox";
const capacity = 100;

interface Entry {
  url: string;
  addedAt: number;
}

export function linkIdentity(value: string): string {
  try {
    const url = new URL(value);
    if (url.protocol === "magnet:") {
      const hash = url.searchParams.getAll("xt").find((item) => /^urn:btih:/i.test(item));
      if (hash) return hash.toLowerCase();
    }
    url.hash = "";
    return url.href;
  } catch {
    return value;
  }
}

export function completedFor(capture: { url: string; sourceUrl?: string }, jobs: JobView[]): JobView | undefined {
  const links = new Set([capture.url, capture.sourceUrl].filter((url): url is string => !!url).map(linkIdentity));
  return jobs.find((job) => job.status === "completed" && !!job.path &&
    [job.url, job.finalUrl, job.sourceUrl, job.magnet].some((url) => !!url && links.has(linkIdentity(url))));
}

function httpPath(value: string): string {
  try {
    const url = new URL(value);
    if (url.protocol === "http:" || url.protocol === "https:") return url.origin + url.pathname;
  } catch {
    // A missing browser source is normal for manually entered tasks.
  }
  return "";
}

export function recoveryFor(capture: { url: string; sourceUrl?: string }, jobs: JobView[]): JobView | undefined {
  const candidate = httpPath(capture.url);
  if (!candidate || capture.url.includes("\n")) return;
  const original = capture.sourceUrl && linkIdentity(capture.sourceUrl);
  const possible = jobs.filter((job) => job.kind === "http" && job.status === "error" &&
    job.supportsRange && job.downloaded > 0 && job.downloaded < job.totalSize &&
    (candidate === httpPath(job.finalUrl || job.url) ||
      (!!original && [job.sourceUrl, job.url].some((url) => !!url && linkIdentity(url) === original))));
  return possible.length === 1 ? possible[0] : undefined;
}

function loadEntries(): Entry[] {
  try {
    const values: unknown = JSON.parse(localStorage.getItem(storageKey) ?? "[]");
    if (Array.isArray(values)) {
      return values.filter((entry): entry is Entry => !!entry && typeof entry.url === "string" &&
        /^(https?:\/\/|magnet:\?)/i.test(entry.url) && entry.url.length <= 16384 &&
        typeof entry.addedAt === "number").slice(0, capacity);
    }
  } catch {
    // A corrupt inbox can be rebuilt from the next clipboard capture.
  }
  return [];
}

export function wireInbox(
  jobs: () => JobView[],
  compose: (urls: string[]) => void,
  openFile: (id: string) => Promise<void>,
) {
  let entries = loadEntries();
  const selected = new Set<string>();
  const list = document.querySelector<HTMLUListElement>("#inbox-list")!;
  const badge = document.getElementById("inbox-badge")!;
  const summary = document.getElementById("inbox-summary")!;
  const empty = document.getElementById("inbox-empty")!;
  const batch = document.querySelector<HTMLButtonElement>("#inbox-batch")!;
  const selectAll = document.querySelector<HTMLButtonElement>("#inbox-select-all")!;
  let lastJobs = "";

  function syncActions(): void {
    batch.textContent = selected.size ? tr("添加所选（{0}）", selected.size) : tr("添加所选");
    batch.disabled = selected.size === 0;
    selectAll.disabled = entries.length === 0;
    selectAll.textContent = selected.size === entries.length && entries.length ? tr("取消全选") : tr("全选");
  }

  function render(): void {
    const snapshots = jobs();
    badge.textContent = String(entries.length);
    badge.hidden = entries.length === 0;
    summary.textContent = entries.length ? tr("{0} 条链接", entries.length) : "";
    empty.hidden = entries.length > 0;
    const focused = document.activeElement instanceof HTMLElement ? document.activeElement.dataset.inboxAction : undefined;
    const fragment = document.createDocumentFragment();
    for (const entry of entries) {
      const key = linkIdentity(entry.url);
      const completed = completedFor(entry, snapshots);
      const row = document.createElement("li");
      row.className = "inbox-item";
      const check = document.createElement("input");
      check.type = "checkbox";
      check.checked = selected.has(key);
      check.setAttribute("aria-label", tr("选择 {0}", completed?.fileName || entry.url));
      check.addEventListener("change", () => {
        if (check.checked) selected.add(key);
        else selected.delete(key);
        syncActions();
      });
      const info = document.createElement("div");
      const title = document.createElement("strong");
      title.textContent = completed ? completed.fileName || tr("已下载的文件") : entry.url;
      title.title = entry.url;
      const details = document.createElement("span");
      details.textContent = completed ? tr("已有下载记录") : new Date(entry.addedAt).toLocaleString(language);
      info.append(title, details);
      const controls = document.createElement("div");
      controls.className = "inbox-actions";
      function action(label: string, id: string, run: () => void): void {
        const button = document.createElement("button");
        button.type = "button";
        button.className = "ghost-btn";
        button.textContent = label;
        button.dataset.inboxAction = id + key;
        button.addEventListener("click", run);
        controls.append(button);
      }
      if (completed) action(tr("打开文件"), "open", () => void openFile(completed.id));
      action(completed ? tr("重新下载") : tr("新建任务"), "compose", () => compose([entry.url]));
      action(tr("移除"), "remove", () => remove([entry.url]));
      row.append(check, info, controls);
      fragment.append(row);
    }
    list.replaceChildren(fragment);
    if (focused) [...list.querySelectorAll<HTMLButtonElement>("[data-inbox-action]")]
      .find((button) => button.dataset.inboxAction === focused)?.focus({ preventScroll: true });
    syncActions();
  }

  function commit(): void {
    try {
      localStorage.setItem(storageKey, JSON.stringify(entries));
    } catch {
      // Entries remain available until the application is restarted.
    }
    render();
  }

  function remove(urls: string[]): void {
    const keys = new Set(urls.map(linkIdentity));
    entries = entries.filter(({ url }) => !keys.has(linkIdentity(url)));
    keys.forEach((key) => selected.delete(key));
    commit();
  }

  selectAll.addEventListener("click", () => {
    const select = selected.size !== entries.length;
    selected.clear();
    if (select) entries.forEach(({ url }) => selected.add(linkIdentity(url)));
    for (const box of list.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')) box.checked = select;
    syncActions();
  });
  batch.addEventListener("click", () => compose(entries.filter(({ url }) => selected.has(linkIdentity(url))).map(({ url }) => url)));
  render();
  return {
    add(urls: string[]) {
      const known = new Set(entries.map(({ url }) => linkIdentity(url)));
      const newEntries: Entry[] = [];
      for (const url of urls) {
        const key = linkIdentity(url);
        if (url.length > 16384 || known.has(key)) continue;
        known.add(key);
        newEntries.push({ url, addedAt: Date.now() });
      }
      if (!newEntries.length) return;
      entries = [...newEntries, ...entries];
      for (const entry of entries.splice(capacity)) selected.delete(linkIdentity(entry.url));
      commit();
    },
    jobsChanged() {
      const next = jobs().filter((job) => job.status === "completed").map((job) => job.id).join(",");
      if (next !== lastJobs) {
        lastJobs = next;
        render();
      }
    },
    remove,
  };
}
