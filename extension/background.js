import { fileName, httpUrl, MAX_RESOURCES, RESOURCE_KEY, resourceFromResponse } from "./resources.js";
import { allowsCapture, DEFAULT_RULES, parseRules } from "./capture-rules.js";
import { captureHeaders } from "./request-context.js";

const INGEST = "http://127.0.0.1:17890/ingest";
const HTTP_REQUESTS = { urls: ["http://*/*", "https://*/*"] };
const updates = new Map();
const recentResponses = new Map();
const redirectSources = new Map();
const sending = new Map();
const tabRequests = new Map();
const RESPONSE_WINDOW = 15_000;
const REQUEST_WINDOW = 5 * 60_000;

function remember(map, key, value) {
  map.delete(key);
  map.set(key, value);
  if (map.size > 512) map.delete(map.keys().next().value);
}

chrome.webRequest.onSendHeaders.addListener((details) => {
  if (details.method !== "GET" || details.initiator?.startsWith("chrome-extension://")) return;
  const url = httpUrl(details.url);
  if (!url) return;
  url.hash = "";
  const request = { url: url.href, tabId: details.tabId, headers: captureHeaders(details.requestHeaders), time: Date.now() };
  remember(sending, details.requestId, request);
  if (details.tabId >= 0) remember(tabRequests, `${details.tabId}:${url.href}`, request);
}, HTTP_REQUESTS, ["requestHeaders", "extraHeaders"]);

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
  event.addListener(({ requestId }) => { redirectSources.delete(requestId); sending.delete(requestId); }, HTTP_REQUESTS);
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
        const method = previous && now - previous.time <= RESPONSE_WINDOW && (previous.method !== details.method || previous.requestId !== details.requestId)
          ? null : details.method;
        const request = sending.get(details.requestId);
        const contentType = details.responseHeaders?.find(({ name }) => name.toLowerCase() === "content-type")?.value;
        recentResponses.delete(url.href);
        recentResponses.set(url.href, { method, time: now, resource, requestId: details.requestId,
          headers: request?.url === url.href ? request.headers : undefined, contentType });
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

function forgetTab(tabId) {
  for (const [key, request] of tabRequests) if (request.tabId === tabId) tabRequests.delete(key);
  updateTab(tabId, () => ({ entries: [] }));
}
chrome.tabs.onRemoved.addListener(forgetTab);
chrome.tabs.onReplaced.addListener((_added, removed) => forgetTab(removed));

chrome.downloads.onCreated.addListener((item) => {
  void takeOverDownload(item).catch(() => {});
});

async function takeOverDownload(item) {
  if (item.byExtensionId || item.incognito || item.state !== "in_progress" || item.danger !== "safe") return;
  const url = httpUrl(item.finalUrl || item.url);
  if (!url || !httpUrl(item.url)) return;
  url.hash = "";
  const response = recentResponses.get(url.href);
  if (response?.method !== "GET" || !response.headers || Date.now() - response.time > RESPONSE_WINDOW || response.resource?.kind === "播放列表") return;
  const { autoTakeover, captureRules } = await chrome.storage.local.get({ autoTakeover: true, captureRules: DEFAULT_RULES });
  if (!autoTakeover) return;
  const suggestedName = response.resource?.fileName || fileName(item.filename);
  if (!allowsCapture(parseRules({ ...DEFAULT_RULES, ...captureRules }), suggestedName, [item.url, url.href], httpUrl(item.referrer)?.href)) return;

  // Confirm the desktop can reproduce the response while the original browser
  // transfer is still running. Browser-only links are allowed to finish there.
  const replay = await checkReplay(url.href, response.headers, item.totalBytes > 0 ? item.totalBytes : response.resource?.size, response.contentType);
  if (!replay) return;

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
    accepted = (await send(url.href, name, false, sourceUrl, response.headers)).ok;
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
  const result = await send(url, undefined, false, undefined, await headersFor(url, tab, info.frameUrl || info.pageUrl));
  if (!result.ok && tab?.id !== undefined) {
    await chrome.action.setBadgeText({ tabId: tab.id, text: "!" }).catch(() => {});
    setTimeout(() => updateTab(tab.id, (state) => state), 2200);
  }
});

chrome.runtime.onMessage.addListener((message, sender, respond) => {
  if (message?.type === "guiliu:send" && typeof message.url === "string") {
    void (async () => {
      const tab = sender.tab ?? (Number.isInteger(message.tabId) ? await chrome.tabs.get(message.tabId).catch(() => null) : null);
      const target = message.media ? message.url : httpUrl(message.finalUrl)?.href || message.url;
      return send(target, message.fileName, message.media === true, target !== message.url ? message.url : undefined,
        await headersFor(target, tab, sender.tab ? sender.url : tab?.url));
    })().then(respond, () => respond({ ok: false, error: "无法读取浏览器请求信息" }));
    return true;
  }
  if (message?.type === "guiliu:send-batch" && Array.isArray(message.urls)) {
    const urls = message.urls.map((raw) => httpUrl(raw)?.href);
    if (!urls.length || urls.length > MAX_RESOURCES || urls.some((url) => !url)) {
      respond({ ok: false, error: "请选择最多 50 条 HTTP(S) 下载链接" });
    } else {
      const mediaUrls = Array.isArray(message.mediaUrls)
        ? [...new Set(message.mediaUrls.map((raw) => httpUrl(raw)?.href).filter((url) => url && urls.includes(url)))] : [];
      void (async () => {
        const tab = sender.tab ?? (Number.isInteger(message.tabId) ? await chrome.tabs.get(message.tabId).catch(() => null) : null);
        const requestHeaders = Object.fromEntries(await Promise.all([...new Set(urls)].map(async (url) =>
          [url, await headersFor(url, tab, sender.tab ? sender.url : tab?.url)])));
        return postIngest({ urls: [...new Set(urls)], mediaUrls, requestHeaders });
      })().then(respond, () => respond({ ok: false, error: "无法读取浏览器请求信息" }));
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

async function headersFor(raw, tab, pageURL) {
  const url = httpUrl(raw);
  if (!url || !tab || tab.incognito) return undefined;
  url.hash = "";
  const observed = tabRequests.get(`${tab.id}:${url.href}`);
  if (observed && Date.now() - observed.time <= REQUEST_WINDOW) return observed.headers;
  const headers = { "user-agent": navigator.userAgent };
  const page = httpUrl(pageURL);
  if (!page) return headers;
  page.hash = "";
  if (!(page.protocol === "https:" && url.protocol === "http:")) {
    headers.referer = page.origin === url.origin ? page.href : page.origin + "/";
  }
  // Explicit same-origin link actions may happen before the browser has made
  // a GET. Read only the matching cookie store and URL for that action.
  if (page.origin === url.origin && httpUrl(tab.url)?.origin === url.origin) {
    try {
      const store = (await chrome.cookies.getAllCookieStores()).find((entry) => entry.tabIds.includes(tab.id));
      if (store) {
        const cookies = await chrome.cookies.getAll({ url: url.href, storeId: store.id });
        const value = cookies.filter((cookie) => !cookie.partitionKey).map((cookie) => `${cookie.name}=${cookie.value}`).join("; ");
        if (value) headers.cookie = value;
      }
    } catch { /* The observed request or referrer is still useful. */ }
  }
  return headers;
}

async function send(raw, fileName, media = false, sourceUrl, headers) {
  const url = httpUrl(raw);
  if (!url) return { ok: false, error: "请选择 HTTP 或 HTTPS 链接" };
  return postIngest({ url: url.href, sourceUrl, fileName: typeof fileName === "string" ? fileName : undefined, mediaUrls: media ? [url.href] : undefined,
    requestHeaders: headers ? { [url.href]: headers } : undefined });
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

async function checkReplay(url, headers, expectedSize, expectedType) {
  try {
    const result = await fetch(`${INGEST}/check`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ url, requestHeaders: { [url]: headers }, expectedSize, expectedType }),
      signal: AbortSignal.timeout(3000),
    });
    return result.status === 204;
  } catch {
    return false;
  }
}
