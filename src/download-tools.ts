import { language, tr } from "./i18n";
import { api } from "./api";
import type { CollectionItem, JobView, ReleasePlatform, ReleaseSubscription, ZIPPreview } from "./types";
import { formatBytes } from "./ui";

const $ = <T extends HTMLElement>(id: string) => document.getElementById(id) as T;
const message = (node: HTMLElement, text: string, bad = false) => {
  node.textContent = text;
  node.dataset.state = bad ? "bad" : "";
};
const errorText = (error: unknown) => error instanceof Error ? error.message : String(error);
type OpenFolder = (input: HTMLInputElement) => Promise<boolean>;

function wireZIP(defaultDir: () => string, pickFolder: OpenFolder) {
  const form = $<HTMLFormElement>("zip-preview");
  const input = $<HTMLInputElement>("zip-url");
  const search = $<HTMLInputElement>("zip-search");
  const dir = $<HTMLInputElement>("zip-dir");
  const read = $<HTMLButtonElement>("zip-load");
  const submit = $<HTMLButtonElement>("zip-download");
  const list = $<HTMLUListElement>("zip-entries");
  const more = $<HTMLButtonElement>("zip-more");
  const results = $("zip-result");
  const status = $("zip-status");
  const picked = new Set<number>();
  let archive: ZIPPreview | undefined;
  let loadedURL = "";
  let limit = 160;
  let creating = false;
  let generation = 0;

  function reset(): void {
    generation++;
    archive = undefined;
    results.hidden = true;
    search.value = "";
    picked.clear();
    limit = 160;
    message(status, "");
  }

  function renderSelection(): void {
    const bytes = (archive?.entries ?? []).reduce((sum, entry) => sum + (picked.has(entry.index) ? entry.size : 0), 0);
    submit.disabled = creating || picked.size === 0;
    submit.textContent = picked.size ? tr("下载 {0} 个文件 · {1}", picked.size, formatBytes(bytes)) : tr("下载所选文件");
  }

  function renderEntries(): void {
    const query = search.value.trim().toLowerCase();
    const entries = (archive?.entries ?? []).filter((entry) => entry.name.toLowerCase().includes(query));
    const fragment = document.createDocumentFragment();
    for (const entry of entries.slice(0, limit)) {
      const row = document.createElement("li");
      const label = document.createElement("label");
      label.className = "tool-entry";
      const check = document.createElement("input");
      check.type = "checkbox";
      check.checked = picked.has(entry.index);
      check.addEventListener("change", () => {
        if (check.checked && picked.size >= 50) {
          check.checked = false;
          message(status, tr("一次最多提取 50 个文件。"), true);
        } else {
          if (check.checked) picked.add(entry.index);
          else picked.delete(entry.index);
          renderSelection();
        }
      });
      const content = document.createElement("span");
      const name = document.createElement("strong");
      name.textContent = entry.name;
      const size = document.createElement("small");
      size.textContent = tr("{0} · 压缩后 {1}", formatBytes(entry.size), formatBytes(entry.compressed));
      content.append(name, size);
      label.append(check, content);
      row.append(label);
      fragment.append(row);
    }
    if (entries.length === 0) {
      const empty = document.createElement("li");
      empty.textContent = query ? tr("搜索不到匹配的文件。") : tr("这个 ZIP 中没有可提取的单文件。");
      fragment.append(empty);
    }
    list.replaceChildren(fragment);
    more.hidden = entries.length <= limit;
    renderSelection();
  }

  async function preview(): Promise<void> {
    if (creating || !form.reportValidity()) return;
    reset();
    const epoch = generation;
    const address = input.value.trim();
    read.disabled = true;
    message(status, tr("正在分段读取 ZIP 目录…"));
    try {
      const response = await api.previewZIP(address);
      if (epoch !== generation) return;
      archive = response;
      loadedURL = address;
      dir.value ||= defaultDir();
      results.hidden = false;
      renderEntries();
      message(status, tr("{0} 个可选文件 · ZIP 大小 {1}{2}", response.entries.length, formatBytes(response.size), response.skipped ? tr(" · 跳过 {0} 个不支持的条目", response.skipped) : ""));
    } catch (error) {
      if (epoch === generation) message(status, errorText(error), true);
    } finally {
      if (epoch === generation) read.disabled = false;
    }
  }

  form.addEventListener("submit", (event) => { event.preventDefault(); void preview(); });
  input.addEventListener("input", () => { reset(); read.disabled = creating; });
  search.addEventListener("input", () => { limit = 160; renderEntries(); });
  more.addEventListener("click", () => { limit += 160; renderEntries(); });
  $("zip-pick-dir").addEventListener("click", () => void pickFolder(dir));
  submit.addEventListener("click", async () => {
    if (!archive || !picked.size || creating) return;
    creating = true;
    input.disabled = read.disabled = true;
    renderSelection();
    message(status, tr("正在确认 ZIP 条目并加入下载队列…"));
    try {
      const jobs = await api.extractZIP(loadedURL, dir.value.trim(), archive.stamp, [...picked]);
      picked.clear();
      renderEntries();
      message(status, tr("已添加 {0} 个 ZIP 文件到下载管理。", jobs.length));
    } catch (error) {
      message(status, errorText(error), true);
    } finally {
      creating = false;
      input.disabled = read.disabled = false;
      renderSelection();
    }
  });
  return (address: string, destination: string) => {
    if (creating) return;
    input.value = address;
    dir.value = destination || defaultDir();
    void preview();
  };
}

function wireReleases(toast: (text: string) => void) {
  const form = $<HTMLFormElement>("release-form");
  const repo = $<HTMLInputElement>("release-repo");
  const platform = $<HTMLSelectElement>("release-platform");
  const list = $<HTMLUListElement>("release-list");
  const refresh = $<HTMLButtonElement>("release-refresh");
  const add = $<HTMLButtonElement>("release-add");
  const status = $("release-status");
  const badge = $("release-badge");
  const tags = new Map<string, string>();
  const openNotes = new Set<string>();
  let loaded = false;
  let busy = false;
  let signature = "";

  function action(title: string, run: () => void, primary = false): HTMLButtonElement {
    const button = document.createElement("button");
    button.className = primary ? "primary-btn" : "ghost-btn";
    button.type = "button";
    button.textContent = title;
    button.addEventListener("click", run);
    return button;
  }

  function render(items: ReleaseSubscription[]): void {
    const next = JSON.stringify(items);
    if (signature === next) return;
    signature = next;
    const unread = items.filter((item) => item.latest && item.latest.tag_name !== item.seen);
    badge.hidden = unread.length === 0;
    badge.textContent = String(unread.length);
    for (const item of unread) {
      const tag = item.latest!.tag_name;
      if (loaded && tags.has(item.repo) && tags.get(item.repo) !== tag) toast(tr("{0} 发布了 {1}", item.repo, tag));
    }
    tags.clear();
    for (const { repo: name, latest } of items) tags.set(name, latest?.tag_name ?? "");
    loaded = true;
    list.replaceChildren(...items.map((item) => {
      const row = document.createElement("li");
      const header = document.createElement("header");
      header.className = "release-item-header";
      const title = document.createElement("strong");
      title.textContent = item.repo;
      const controls = document.createElement("div");
      controls.className = "inbox-actions";
      controls.append(
        action(tr("修改平台"), () => { repo.value = item.repo; platform.value = item.platform; platform.focus(); }),
        action(tr("取消订阅"), () => void change(() => api.removeRelease(item.repo), tr("已取消订阅"))),
      );
      header.append(title, controls);
      row.append(header);

      const summary = document.createElement("p");
      const latest = item.latest;
      if (latest) {
        summary.textContent = latest.name && latest.name !== latest.tag_name ? `${latest.tag_name} · ${latest.name}` : latest.tag_name;
        const date = new Date(latest.published_at);
        if (!Number.isNaN(date.valueOf())) summary.textContent += ` · ${date.toLocaleDateString(language)}`;
        if (item.seen && item.seen !== latest.tag_name) {
          summary.className = "release-new";
          summary.textContent += tr(" · 从 {0} 更新", item.seen);
          controls.prepend(action(tr("标为已读"), () => void change(async () => {
            await api.markReleaseSeen(item.repo, latest.tag_name);
            return api.releases();
          })));
        }
      } else summary.textContent = tr("等待第一次检查");
      row.append(summary);
      if (item.error) {
        const error = document.createElement("p");
        error.className = "tool-note";
        message(error, item.error, true);
        row.append(error);
      }
      if (!latest) return row;
      if (latest.body) {
        const notes = document.createElement("details");
        const label = document.createElement("summary");
        const body = document.createElement("pre");
        notes.className = "release-notes";
        notes.open = openNotes.has(item.repo);
        notes.addEventListener("toggle", () => {
          if (notes.open) openNotes.add(item.repo);
          else openNotes.delete(item.repo);
        });
        label.textContent = tr("查看发行说明");
        body.textContent = latest.body;
        notes.append(label, body);
        row.append(notes);
      }
      if (latest.assets.length === 0) {
        const empty = document.createElement("p");
        empty.className = "tool-note";
        empty.textContent = tr("没有与所选平台匹配的附件。");
        row.append(empty);
      }
      for (const asset of latest.assets) {
        const line = document.createElement("div");
        line.className = "release-file";
        const name = document.createElement("span");
        name.textContent = `${asset.name} · ${formatBytes(asset.size)}`;
        const download = action(tr("下载"), () => {
          if (busy) return;
          download.disabled = true;
          void api.downloadRelease(item.repo, latest.tag_name, asset.id)
            .then(() => message(status, tr("已添加 {0} 到下载队列。", asset.name)))
            .catch((error: unknown) => message(status, errorText(error), true))
            .finally(() => { download.disabled = false; });
        }, true);
        line.append(name, download);
        row.append(line);
      }
      return row;
    }));
    if (!items.length) {
      const empty = document.createElement("li");
      empty.textContent = tr("还没有订阅。");
      list.append(empty);
    }
  }

  async function change(work: () => Promise<ReleaseSubscription[]>, text = ""): Promise<void> {
    if (busy) return;
    busy = true;
    refresh.disabled = add.disabled = true;
    message(status, tr("正在读取订阅…"));
    try {
      render(await work());
      message(status, text);
    } catch (error) {
      message(status, errorText(error), true);
    } finally {
      busy = false;
      refresh.disabled = add.disabled = false;
    }
  }

  async function poll(): Promise<void> {
    if (busy) return;
    try {
      const items = await api.releases();
      if (!busy) render(items);
    } catch (error) {
      if (!$("page-tools").hidden && !$("tool-releases").hidden) message(status, errorText(error), true);
    }
  }
  form.addEventListener("submit", (event) => {
    event.preventDefault();
    void change(() => api.putRelease(repo.value.trim(), platform.value as ReleasePlatform), tr("已保存订阅。"));
  });
  refresh.addEventListener("click", () => void change(api.refreshReleases, tr("已刷新订阅。")));
  return { poll, start: () => { void poll(); window.setInterval(() => void poll(), 45_000); } };
}

function collectionFromJobs(rows: JobView[], base: string): CollectionItem[] {
  const normalize = (value: string) => value.replaceAll("\\", "/").replace(/\/+$/, "");
  const root = normalize(base);
  const destinations = new Set<string>();
  return rows.flatMap((job) => {
    if (job.kind !== "http") return [];
    try {
      const address = new URL(job.sourceUrl || job.url);
      if (!["https:", "http:"].includes(address.protocol) || address.username || address.password) return [];
      const fileName = job.fileName || decodeURIComponent(address.pathname.split("/").at(-1) || "download");
      const dir = normalize(job.dir);
      const folder = root && dir.toLowerCase().startsWith(root.toLowerCase() + "/") ? dir.slice(root.length + 1)
        : dir.toLowerCase() === root.toLowerCase() ? "" : dir.split("/").at(-1)?.replace(/:$/, "") || "";
      const key = `${folder}/${fileName}`.toLowerCase();
      if (destinations.has(key)) return [];
      destinations.add(key);
      return [{ url: address.href, fileName, folder, sha256: job.fingerprint }];
    } catch {
      return [];
    }
  });
}

function readCollection(text: string): CollectionItem[] {
  const value = JSON.parse(text.replace(/^\uFEFF/, "")) as { format?: unknown; version?: unknown; items?: unknown };
  if (value?.format !== "guiliu-download-list" || value.version !== 1 || !Array.isArray(value.items) ||
    !value.items.length || value.items.length > 100) throw new Error(tr("请选择包含 1–100 个文件的归流下载清单。"));
  return value.items.map((item: unknown) => {
    const entry = item as Partial<CollectionItem> | null;
    if (!entry || typeof entry.url !== "string" || typeof entry.fileName !== "string" || typeof entry.folder !== "string" ||
      (entry.sha256 !== undefined && (typeof entry.sha256 !== "string" || !/^[a-f\d]{64}$/i.test(entry.sha256)))) {
      throw new Error(tr("下载清单的链接、文件名、目录或 SHA-256 字段无效。"));
    }
    return { url: entry.url, fileName: entry.fileName, folder: entry.folder, sha256: entry.sha256 };
  });
}

function wireCollections(rows: () => JobView[], defaultDir: () => string, pickFolder: OpenFolder, toast: (text: string) => void) {
  const file = $<HTMLInputElement>("collection-file");
  const list = $<HTMLUListElement>("collection-items");
  const status = $("collection-status");
  const dir = $<HTMLInputElement>("collection-dir");
  const submit = $<HTMLButtonElement>("collection-download");
  const browse = $<HTMLButtonElement>("collection-import");
  let items: CollectionItem[] = [];

  function exportCollection(): void {
    const selected = collectionFromJobs(rows(), defaultDir());
    if (!selected.length) return toast(tr("请先选择可导出的 HTTP 下载任务。"));
    if (selected.length > 100) return toast(tr("每份清单最多包含 100 个文件。请缩小所选范围。"));
    const body = JSON.stringify({ format: "guiliu-download-list", version: 1, items: selected }, null, 2);
    const url = URL.createObjectURL(new Blob([body + "\n"], { type: "application/json" }));
    const link = document.createElement("a");
    link.href = url;
    link.download = tr("归流下载清单.json");
    link.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  }

  browse.addEventListener("click", () => file.click());
  $("collection-export").addEventListener("click", exportCollection);
  $("export-collection").addEventListener("click", exportCollection);
  $("collection-pick-dir").addEventListener("click", () => void pickFolder(dir));
  file.addEventListener("change", async () => {
    const chosen = file.files?.[0];
    file.value = "";
    if (!chosen) return;
    $("collection-result").hidden = true;
    items = [];
    try {
      if (chosen.size > 1024 * 1024) throw new Error(tr("下载清单需小于 1 MB。"));
      items = readCollection(await chosen.text());
      list.replaceChildren(...items.map((item) => {
        const row = document.createElement("li");
        const name = document.createElement("strong");
        name.textContent = [item.folder, item.fileName].filter(Boolean).join("/");
        const address = document.createElement("small");
        address.className = "tool-note";
        address.textContent = item.url;
        row.append(name, address);
        return row;
      }));
      dir.value ||= defaultDir();
      message(status, tr("已读入 {0} 个文件。确认保存目录后可下载。", items.length));
      $("collection-result").hidden = false;
      submit.disabled = false;
    } catch (error) {
      message(status, errorText(error), true);
    }
  });
  submit.addEventListener("click", async () => {
    if (!items.length || submit.disabled) return;
    if (!dir.value.trim()) return message(status, tr("请先选择保存根目录。"), true);
    submit.disabled = browse.disabled = true;
    try {
      const added = await api.createCollection(dir.value.trim(), items);
      items = [];
      $("collection-result").hidden = true;
      message(status, tr("已将 {0} 个清单文件加入下载队列。", added.length));
    } catch (error) {
      message(status, errorText(error), true);
    } finally {
      submit.disabled = browse.disabled = false;
    }
  });
  return exportCollection;
}

export function wireDownloadWorkbench(rows: () => JobView[], defaultDir: () => string, pickFolder: OpenFolder, toast: (text: string) => void) {
  const openZIP = wireZIP(defaultDir, pickFolder);
  const releases = wireReleases(toast);
  const exportCollection = wireCollections(rows, defaultDir, pickFolder, toast);
  const tabs = [...document.querySelectorAll<HTMLButtonElement>("[data-tool]")];
  function select(name: string): void {
    for (const tab of tabs) {
      const active = tab.dataset.tool === name;
      tab.classList.toggle("is-active", active);
      tab.setAttribute("aria-pressed", String(active));
      $(`tool-${tab.dataset.tool}`).hidden = !active;
    }
    if (name === "releases") void releases.poll();
  }
  for (const tab of tabs) tab.addEventListener("click", () => select(tab.dataset.tool ?? "zip"));
  return {
    previewZIP(address: string, dir: string) { select("zip"); openZIP(address, dir); },
    start: releases.start,
    exportCollection,
  };
}
