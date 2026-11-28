import { fileName, httpUrl, MAX_RESOURCES, RESOURCE_KEY, resourceFromResponse } from "./resources.js";
import { allowsCapture, DEFAULT_RULES, parseRules } from "./capture-rules.js";

const INGEST = "http://127.0.0.1:17890/ingest";
const HTTP_REQUESTS = { urls: ["http://*/*", "https://*/*"] };
const updates = new Map();
const recentResponses = new Map();
const redirectSources = new Map();
const RESPONSE_WINDOW = 15_000;

// Session storage keeps the resource list when Chromium suspends the worker.
// Serialize updates for each tab so simultaneous requests cannot lose entries.
function updateTab(tabId, update) {
  const key = RESOURCE_KEY + tabId;
  const next = (updates.get(tabId) ?? Promise.resolve()).then(async () => {
    const { [key]: previous } = await chrome.storage.session.get(key);
    const state = update(previous ?? { entries: [] });
    if (!state) return;
    if (state.entries.length === 0 && !state.documentId) await chrome.storage.session.remove(key);
    else await chrome.storage.session.set({ [key]: state });
    const count = new Set(state.entries.map((entry) => entry.url)).size;
    await chrome.action.setBadgeText({ tabId, text: String(count || "") }).catch(() => {});
  }).catch((error) => console.warn("归流无法更新资源列表", error));
  updates.set(tabId, next);
  void next.then(() => {
    if (updates.get(tabId) === next) updates.delete(tabId);
  });
}

// The same request ID follows each redirect, even when the CDN URL is signed
// differently on every click. Keep the original GET URL as the resource identity.
chrome.webRequest.onBeforeRedirect.addListener(({ requestId, method, url, redirectUrl }) => {
  if (method !== "GET" || !httpUrl(redirectUrl)) {
    redirectSources.delete(requestId);
    return;
  }
  const source = httpUrl(url);
  if (!source || redirectSources.has(requestId)) return;
  source.hash = "";
  redirectSources.set(requestId, source.href);
  if (redirectSources.size > 256) redirectSources.delete(redirectSources.keys().next().value);
}, HTTP_REQUESTS);

for (const event of [chrome.webRequest.onCompleted, chrome.webRequest.onErrorOccurred]) {
  event.addListener(({ requestId }) => redirectSources.delete(requestId), HTTP_REQUESTS);
}

chrome.webRequest.onHeadersReceived.addListener((details) => {
  const resource = resourceFromResponse(details);
  // DownloadItem doesn't give us the HTTP method. A download started with
  // POST cannot be retried by the desktop's GET downloader.
  if (resource || ["main_frame", "sub_frame", "other"].includes(details.type) || details.method !== "GET") {
    if ((details.statusCode >= 200 && details.statusCode < 300) || details.statusCode === 304) {
      const url = httpUrl(details.url);
      if (url) {
        url.hash = "";
        const now = Date.now();
        const previous = recentResponses.get(url.href);
        const method = previous && now - previous.time <= RESPONSE_WINDOW && previous.method !== details.method
          ? null : details.method;
        recentResponses.delete(url.href);
        recentResponses.set(url.href, { method, time: now, resource });
        if (recentResponses.size > 256) recentResponses.delete(recentResponses.keys().next().value);
      }
    }
  }
  if (!resource) return;
  const sourceUrl = redirectSources.get(details.requestId);
  const identity = sourceUrl ?? resource.url;
  const mainFrame = details.type === "main_frame";
  updateTab(details.tabId, (state) => {
    if (!mainFrame && details.frameId === 0 && details.documentId && state.documentId && state.documentId !== details.documentId) return;
    const index = state.entries.findIndex(({ url, finalUrl, frameId }) => frameId === details.frameId
      && (url === identity || (!sourceUrl && finalUrl === identity)));
    const previous = state.entries[index];
    const url = previous?.url ?? identity;
    const entry = {
      ...resource,
      url,
      finalUrl: url === resource.url ? undefined : resource.url,
      fileName: resource.fileName || previous?.fileName || "",
      label: resource.fileName ? resource.label : previous?.fileName || resource.label,
      size: resource.size || previous?.size || 0,
      frameId: details.frameId,
      documentId: details.documentId,
      mainFrame: mainFrame || previous?.mainFrame || false,
    };
    const alias = sourceUrl && identity !== resource.url
      ? state.entries.findIndex((other) => other.frameId === details.frameId && !other.finalUrl && other.url === resource.url)
      : -1;
    if (previous && alias < 0 && Object.keys(entry).every((key) => previous[key] === entry[key])) return;
    if (index >= 0) {
      state.entries[index] = entry;
      if (alias >= 0) state.entries.splice(alias, 1);
    } else if (alias >= 0) state.entries[alias] = entry;
    else state.entries = [entry, ...state.entries].slice(0, MAX_RESOURCES);
    if (!mainFrame) {
      const target = details.documentId ? { documentId: details.documentId } : { frameId: details.frameId };
      void chrome.tabs.sendMessage(details.tabId, { type: "guiliu:resource", resource: entry }, target).catch(() => {});
    }
    return state;
  });
}, HTTP_REQUESTS, ["responseHeaders"]);

chrome.webNavigation.onCommitted.addListener(({ tabId, frameId, url, documentId }) => {
  if (frameId !== 0) return;
  const page = httpUrl(url);
  if (page) page.hash = "";
  updateTab(tabId, ({ entries }) => ({
    documentId: page ? documentId : undefined,
    entries: entries.filter((entry) => entry.mainFrame && (entry.finalUrl ?? entry.url) === page?.href),
  }));
});

chrome.tabs.onRemoved.addListener((tabId) => updateTab(tabId, () => ({ entries: [] })));
chrome.tabs.onReplaced.addListener((_added, removed) => updateTab(removed, () => ({ entries: [] })));

chrome.downloads.onCreated.addListener((item) => {
  void takeOverDownload(item).catch(() => {});
});

async function takeOverDownload(item) {
  if (item.byExtensionId || item.incognito || item.state !== "in_progress" || item.danger !== "safe") return;
  const url = httpUrl(item.finalUrl || item.url);
  if (!url || !httpUrl(item.url)) return;
  url.hash = "";
  const response = recentResponses.get(url.href);
  if (response?.method !== "GET" || Date.now() - response.time > RESPONSE_WINDOW || response.resource?.kind === "播放列表") return;
  const { autoTakeover, captureRules } = await chrome.storage.local.get({ autoTakeover: true, captureRules: DEFAULT_RULES });
  if (!autoTakeover) return;
  const suggestedName = response.resource?.fileName || fileName(item.filename);
  if (!allowsCapture(parseRules({ ...DEFAULT_RULES, ...captureRules }), suggestedName, [item.url, url.href], httpUrl(item.referrer)?.href)) return;

  // Keep the browser transfer paused until the desktop accepts the handoff.
  // If it cannot be paused, let the browser finish it normally.
  try {
    await chrome.downloads.pause(item.id);
  } catch {
    return;
  }
  let accepted = false;
  try {
    const [current] = await chrome.downloads.search({ id: item.id });
    if (!current?.paused || current.state !== "in_progress" || current.danger !== "safe") return;
    const name = response.resource?.fileName || fileName(current.filename);
    const sourceUrl = httpUrl(item.url)?.href;
    accepted = (await send(url.href, name, false, sourceUrl)).ok;
    if (accepted) await chrome.downloads.cancel(item.id);
  } finally {
    if (!accepted) await chrome.downloads.resume(item.id).catch(() => {});
  }
}

// Build the menu on every service-worker start, not just on install: a worker
// that died once can otherwise leave the user with no menu at all, and Chrome
// does not re-run onInstalled for an already loaded extension.
function installMenus() {
  chrome.contextMenus.removeAll(() => {
    chrome.contextMenus.create({
      id: "guiliu-link",
      title: "用归流下载此链接",
      contexts: ["link"],
    });
    chrome.contextMenus.create({
      id: "guiliu-media",
      title: "用归流下载此媒体",
      contexts: ["video", "audio", "image"],
    });
    chrome.contextMenus.create({
      id: "guiliu-page",
      title: "用归流下载本页地址",
      contexts: ["page"],
    });
  });
}

chrome.runtime.onInstalled.addListener(installMenus);
chrome.runtime.onStartup.addListener(installMenus);
installMenus();

chrome.contextMenus.onClicked.addListener(async (info, tab) => {
  const url = info.linkUrl || info.srcUrl || info.pageUrl;
  if (!url) return;
  const result = await send(url);
  if (!result.ok && tab?.id !== undefined) {
    await chrome.action.setBadgeText({ tabId: tab.id, text: "!" }).catch(() => {});
    setTimeout(() => updateTab(tab.id, (state) => state), 2200);
  }
});

chrome.runtime.onMessage.addListener((message, sender, respond) => {
  if (message?.type === "guiliu:send" && typeof message.url === "string") {
    void send(message.url, message.fileName, message.media === true).then(respond);
    return true;
  }
  if (message?.type === "guiliu:send-batch" && Array.isArray(message.urls)) {
    const urls = message.urls.map((raw) => httpUrl(raw)?.href);
    if (!urls.length || urls.length > MAX_RESOURCES || urls.some((url) => !url)) {
      respond({ ok: false, error: "请选择最多 50 条 HTTP(S) 下载链接" });
    } else {
      const mediaUrls = Array.isArray(message.mediaUrls)
        ? [...new Set(message.mediaUrls.map((raw) => httpUrl(raw)?.href).filter((url) => url && urls.includes(url)))] : [];
      void postIngest({ urls: [...new Set(urls)], mediaUrls }).then(respond);
      return true;
    }
  }
  if (message?.type === "guiliu:frame-resources" && sender.tab?.id !== undefined) {
    const key = RESOURCE_KEY + sender.tab.id;
    void chrome.storage.session.get(key).then((stored) => {
      respond((stored[key]?.entries ?? []).filter((entry) => entry.frameId === sender.frameId
        && (!entry.documentId || entry.documentId === sender.documentId)));
    }, () => respond([]));
    return true;
  }
  return false;
});

async function send(raw, fileName, media = false, sourceUrl) {
  const url = httpUrl(raw);
  if (!url) return { ok: false, error: "请选择 HTTP 或 HTTPS 链接" };
  return postIngest({ url: url.href, sourceUrl, fileName: typeof fileName === "string" ? fileName : undefined, mediaUrls: media ? [url.href] : undefined });
}

async function postIngest(payload) {
  try {
    const res = await fetch(INGEST, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
      signal: AbortSignal.timeout(3500),
    });
    if (res.status !== 202) {
      const error = res.status === 429 ? "归流正忙，请稍后重试" : `归流接收链接失败（HTTP ${res.status}）`;
      return { ok: false, error };
    }
    return { ok: true };
  } catch {
    return { ok: false, error: "无法连接归流，请确认桌面应用正在运行" };
  }
}
