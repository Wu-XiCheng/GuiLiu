// Hands download links to the running Guiliu app over its local ingest port.
const INGEST = "http://127.0.0.1:17890/ingest";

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

chrome.contextMenus.onClicked.addListener((info) => {
  const url = info.linkUrl || info.srcUrl || info.pageUrl;
  if (url) void send(url);
});

chrome.runtime.onMessage.addListener((message, _sender, respond) => {
  if (message?.type === "guiliu:send" && typeof message.url === "string") {
    send(message.url).then(respond, respond);
    return true;
  }
  return false;
});

async function send(url) {
  try {
    const res = await fetch(INGEST, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ url }),
    });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    badge("✓", "#00c758");
    return { ok: true };
  } catch (err) {
    // The app is closed, or the ingest port is taken by something else.
    badge("!", "#fb2c36");
    return { ok: false, error: err instanceof Error ? err.message : String(err) };
  }
}

function badge(text, color) {
  chrome.action.setBadgeText({ text });
  chrome.action.setBadgeBackgroundColor({ color });
  setTimeout(() => chrome.action.setBadgeText({ text: "" }), 2200);
}
