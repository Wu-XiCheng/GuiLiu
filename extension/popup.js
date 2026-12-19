import { httpUrl, isPlayerDelivery, RESOURCE_KEY, siteMediaResource } from "./resources.js";

const state = document.getElementById("state");
const summary = document.getElementById("summary");
const list = document.getElementById("resources");
const sendPage = document.getElementById("send");
const sendBatch = document.getElementById("send-batch");
const selected = new Set();
const refresh = document.getElementById("refresh");
let tab;
let network = [];
let page = [];
let busy = false;
let visibleResources = new Map();

function message(text, error = false) {
  state.textContent = text;
  state.classList.toggle("bad", error);
}

function formatSize(bytes) {
  if (bytes < 1024) return `${bytes} B`;
  const exponent = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), 3);
  return `${(bytes / 1024 ** exponent).toFixed(1)} ${["B", "KiB", "MiB", "GiB"][exponent]}`;
}

function render() {
  const site = siteMediaResource(tab?.url, tab?.title);
  const merged = new Map(network.filter((item) => !site || !isPlayerDelivery(item.finalUrl ?? item.url)).map((item) => [item.url, item]));
  const redirected = new Map(network.filter((item) => item.finalUrl).map((item) => [item.finalUrl, item.url]));
  for (const item of page) {
    const key = merged.has(item.url) ? item.url : redirected.get(item.url) ?? item.url;
    const existing = merged.get(key);
    if (!existing) merged.set(item.url, item);
    else if (item.fileName && !existing.fileName) {
      merged.set(key, { ...existing, fileName: item.fileName, label: item.label });
    }
  }
  if (site && !merged.has(site.url)) merged.set(site.url, site);
  visibleResources = merged;
  summary.textContent = merged.size ? `${merged.size} 项资源` : "未发现资源。播放网页音视频后可重新扫描。";
  for (const url of selected) if (!merged.has(url)) selected.delete(url);
  updateBatch();
  const rows = [];
  for (const item of merged.values()) {
    const row = document.createElement("li");
    const details = document.createElement("div");
    const title = document.createElement("strong");
    const meta = document.createElement("span");
    const button = document.createElement("button");
    title.textContent = item.label;
    title.title = item.label;
    const host = new URL(item.url).hostname;
    meta.textContent = [item.kind, item.media ? "下载并合并" : "", item.size ? formatSize(item.size) : "", host].filter(Boolean).join(" · ");
    button.type = "button";
    button.textContent = "交给归流";
    button.setAttribute("aria-label", `${button.textContent}：${item.label}`);
    button.disabled = busy;
    button.addEventListener("click", () => void send(item));
    details.append(title, meta);
    {
      const pick = document.createElement("input");
      pick.type = "checkbox";
      pick.checked = selected.has(item.url);
      pick.disabled = busy;
      pick.setAttribute("aria-label", `选择 ${item.label}`);
      pick.addEventListener("change", () => {
        if (pick.checked) selected.add(item.url);
        else selected.delete(item.url);
        updateBatch();
      });
      row.append(pick);
    }
    row.append(details, button);
    rows.push(row);
  }
  list.replaceChildren(...rows);
  sendPage.disabled = busy || !httpUrl(tab?.url);
}

function updateBatch() {
  sendBatch.disabled = busy || selected.size === 0;
  sendBatch.textContent = selected.size ? `发送选中链接 (${selected.size})` : "发送选中链接";
}

async function scan() {
  refresh.disabled = true;
  try {
    page = await chrome.tabs.sendMessage(tab.id, { type: "guiliu:scan-page" }, { frameId: 0 });
  } catch {
    page = [];
    if (!network.length) message("无法读取此页面，可刷新页面后再试。", true);
  } finally {
    refresh.disabled = false;
    render();
  }
}

async function send({ url, finalUrl, fileName, urls, media = false, mediaUrls }) {
  if (busy) return;
  busy = true;
  render();
  message("正在发送…");
  try {
    const result = await chrome.runtime.sendMessage(urls
      ? { type: "guiliu:send-batch", urls, mediaUrls, tabId: tab.id }
      : { type: "guiliu:send", url, finalUrl, fileName, media, tabId: tab.id });
    if (result?.ok) {
      if (urls) selected.clear();
      message("已发送，请在归流确认下载。");
    }
    else message(result?.error ?? "发送失败，请重试。", true);
  } catch {
    message("发送失败，请重新打开扩展后再试。", true);
  } finally {
    busy = false;
    render();
  }
}

async function initialize() {
  document.getElementById("rules").addEventListener("click", () => void chrome.runtime.openOptionsPage());
  const settings = await chrome.storage.local.get({ autoTakeover: true, showPageButtons: true });
  for (const [key, enabled] of Object.entries(settings)) {
    const control = document.getElementById(key);
    control.checked = enabled;
    control.disabled = false;
    control.addEventListener("change", async () => {
      try {
        await chrome.storage.local.set({ [key]: control.checked });
      } catch {
        control.checked = !control.checked;
        message("保存设置失败，请重试。", true);
      }
    });
  }
  [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
  if (tab?.id === undefined || !httpUrl(tab.url)) {
    summary.textContent = "请打开普通 HTTP 或 HTTPS 网页。";
    return;
  }
  const key = RESOURCE_KEY + tab.id;
  chrome.storage.session.onChanged.addListener((changes) => {
    if (!changes[key]) return;
    const previous = changes[key].oldValue;
    const current = changes[key].newValue;
    if (previous?.documentId !== current?.documentId) page = [];
    network = current?.entries ?? [];
    render();
  });
  const stored = await chrome.storage.session.get(key);
  network = stored[key]?.entries ?? [];
  refresh.addEventListener("click", () => { message(""); void scan(); });
  sendPage.addEventListener("click", () => void send(siteMediaResource(tab.url, tab.title) ?? { url: tab.url }));
  sendBatch.addEventListener("click", () => void send({ urls: [...selected], mediaUrls: [...selected].filter((url) => visibleResources.get(url)?.media) }));
  render();
  await scan();
}

void initialize().catch(() => message("无法读取当前标签页，请重新打开扩展后再试。", true));
