(() => {
  const { httpUrl, describeResource } = globalThis.guiliuResourceTypes;
  const { siteMediaResource } = globalThis.guiliuSiteMedia;
  const detected = new Map();
  const mediaButtons = new Map();
  let mediaElements = [];
  let mediaChanged = true;
  let enabled = false;
  let frame = 0;
  let activeLink = null;
  let leaveTimer = 0;
  let linkButton;
  let shadow;

  function resourceAt(raw) {
    const url = httpUrl(raw);
    if (!url) return null;
    url.hash = "";
    return detected.get(url.href) ?? [...detected.values()].find((resource) => resource.finalUrl === url.href);
  }

  function linkResource(link) {
    if (!(link instanceof HTMLAnchorElement)) return null;
    const known = resourceAt(link.href);
    const name = link.getAttribute("download");
    return known ?? siteMediaResource(link.href, link.textContent) ?? describeResource(link.href, { name: name ?? "", attachment: name !== null });
  }

  function mediaResource(element, allowNetworkMatch) {
    const media = element.localName;
    const current = element.currentSrc || element.src;
    const sources = current ? [current] : [...element.querySelectorAll("source[src]")].map((source) => source.src);
    for (const src of sources) {
      const resource = resourceAt(src) ?? describeResource(src, { media });
      if (resource) return resource;
    }
    // Blob-based players can expose their backing URL only through network
    // requests. Offer it when this frame has one player and one matching stream.
    if (!allowNetworkMatch || !current.startsWith("blob:")) return null;
    const kind = media === "audio" ? "音频" : "视频";
    const candidates = [...detected.values()].filter((resource) => resource.kind === kind || resource.kind === "播放列表");
    return candidates.length === 1 ? candidates[0] : null;
  }

  function scanPage() {
    const resources = new Map();
    const site = siteMediaResource(location.href, document.title);
    if (site) return [site];
    for (const element of document.querySelectorAll("audio, video, a[href]")) {
      const item = element instanceof HTMLMediaElement ? mediaResource(element, false) : linkResource(element);
      if (item && !resources.has(item.url)) resources.set(item.url, item);
      if (resources.size >= 50) break;
    }
    return [...resources.values()];
  }

  function buttonHost() {
    if (shadow?.host.isConnected) return shadow;
    const host = document.createElement("div");
    host.style.setProperty("all", "initial", "important");
    host.style.setProperty("position", "fixed", "important");
    host.style.setProperty("inset", "0", "important");
    host.style.setProperty("z-index", "2147483647", "important");
    host.style.setProperty("pointer-events", "none", "important");
    shadow = host.attachShadow({ mode: "closed" });
    const style = new CSSStyleSheet();
    style.replaceSync(`
      button {
        all: initial; box-sizing: border-box; position: fixed; pointer-events: auto;
        display: block; padding: 4px 9px; color: #fff; background: #0b7468;
        border: 1px solid #fff9; border-radius: 5px; box-shadow: 0 2px 7px #0004;
        font: 600 12px/1.4 "Segoe UI", "Microsoft YaHei", sans-serif;
        white-space: nowrap; cursor: pointer; text-align: center;
      }
      button:hover { background: #095c55; }
      button:focus-visible { outline: 2px solid #7ad7c5; outline-offset: 1px; }
      button:disabled { cursor: wait; }
    `);
    shadow.adoptedStyleSheets = [style];
    document.documentElement.append(host);
    return shadow;
  }

  function createButton(resource) {
    const button = document.createElement("button");
    button.type = "button";
    const label = "使用归流下载";
    const title = `${label} · ${resource.label}`;
    button.textContent = label;
    button.title = title;
    button.addEventListener("click", async (event) => {
      event.stopPropagation();
      if (!event.isTrusted || button.disabled) return;
      button.disabled = true;
      button.title = title;
      try {
        const result = await chrome.runtime.sendMessage({ type: "guiliu:send", url: resource.url, finalUrl: resource.finalUrl, media: resource.media, fileName: resource.fileName });
        button.textContent = result?.ok ? "已交给归流" : "发送失败";
        if (!result?.ok) button.title = result?.error ?? "请确认归流正在运行";
      } catch {
        button.textContent = "发送失败";
      } finally {
        setTimeout(() => {
          button.disabled = false;
          button.textContent = label;
          schedule();
        }, 1800);
      }
    });
    buttonHost().append(button);
    return { button, resource };
  }

  function visibleRect(element) {
    const rect = element?.getBoundingClientRect();
    if (!rect || !rect.width || !rect.height || rect.right <= 0 || rect.bottom <= 0
      || rect.left >= innerWidth || rect.top >= innerHeight || getComputedStyle(element).visibility !== "visible") return null;
    return rect;
  }

  function position(button, rect, video) {
    const width = button.offsetWidth;
    const height = button.offsetHeight;
    const side = rect.right + 4;
    const left = video ? rect.right - width - 7 : side;
    const top = video || side + width <= innerWidth - 4 ? rect.top + (video ? 6 : 0) : rect.bottom + 3;
    button.style.left = `${Math.max(4, Math.min(left, innerWidth - width - 4))}px`;
    button.style.top = `${Math.max(4, Math.min(top, innerHeight - height - 4))}px`;
  }

  function render() {
    frame = 0;
    if (!enabled) return;
    const link = activeLink?.isConnected ? linkResource(activeLink) : null;
    const rect = link ? visibleRect(activeLink) : null;
    if (linkButton && (!rect || linkButton.resource.url !== link.url || linkButton.resource.fileName !== link.fileName
      || !linkButton.button.isConnected)) {
      linkButton.button.remove();
      linkButton = undefined;
    }
    if (rect) {
      if (!linkButton) {
        linkButton = createButton(link);
        linkButton.button.addEventListener("pointerenter", () => clearTimeout(leaveTimer));
        linkButton.button.addEventListener("pointerleave", leaveLink);
        linkButton.button.addEventListener("focusout", leaveLink);
      }
      position(linkButton.button, rect, false);
    }

    if (mediaChanged) {
      mediaElements = [...document.querySelectorAll("video, audio")];
      mediaChanged = false;
    }
    const visible = new Set();
    const site = siteMediaResource(location.href, document.title);
    const primary = site ? mediaElements.filter((element) => element.localName === "video")
      .map((element) => [element, visibleRect(element)]).filter(([, rect]) => rect)
      .sort(([, a], [, b]) => b.width * b.height - a.width * a.height)[0]?.[0] : null;
    for (const element of mediaElements) {
      if (visible.size >= 8) break;
      const bounds = visibleRect(element);
      if (!bounds) continue;
      if (site && element !== primary) continue;
      const resource = site ?? mediaResource(element, mediaElements.length === 1);
      if (!resource) continue;
      visible.add(element);
      let entry = mediaButtons.get(element);
      if (!entry?.button.isConnected || entry.resource.url !== resource.url || entry.resource.fileName !== resource.fileName) {
        entry?.button.remove();
        entry = createButton(resource);
        mediaButtons.set(element, entry);
      }
      position(entry.button, bounds, element.localName === "video");
    }
    for (const [element, entry] of mediaButtons) {
      if (visible.has(element)) continue;
      entry.button.remove();
      mediaButtons.delete(element);
    }
  }

  function schedule() {
    if (enabled && !frame) frame = requestAnimationFrame(render);
  }

  function leaveLink() {
    clearTimeout(leaveTimer);
    leaveTimer = setTimeout(() => {
      if (activeLink !== document.activeElement && linkButton?.button !== shadow?.activeElement) {
        activeLink = null;
        schedule();
      }
    }, 280);
  }

  function enterLink(event) {
    const link = event.target.closest?.("a[href]");
    if (!enabled || !link || !linkResource(link)) return;
    clearTimeout(leaveTimer);
    activeLink = link;
    schedule();
  }

  document.addEventListener("pointerover", enterLink, true);
  document.addEventListener("focusin", enterLink, true);
  document.addEventListener("pointerout", (event) => {
    if (activeLink?.contains(event.target) && !(event.relatedTarget instanceof Node && activeLink.contains(event.relatedTarget))) leaveLink();
  }, true);
  document.addEventListener("focusout", (event) => {
    if (event.target === activeLink) leaveLink();
  }, true);
  window.addEventListener("resize", schedule);
  window.addEventListener("popstate", schedule);
  document.addEventListener("yt-navigate-finish", schedule);
  window.addEventListener("scroll", schedule, { capture: true, passive: true });
  for (const event of ["loadstart", "loadedmetadata", "emptied", "play"]) document.addEventListener(event, schedule, true);

  const observer = new MutationObserver((records) => {
    if (records.some((record) => record.type === "childList")) mediaChanged = true;
    schedule();
  });

  function showButtons(show) {
    enabled = show;
    if (enabled) {
      mediaChanged = true;
      observer.observe(document.documentElement, { childList: true, subtree: true, attributes: true, attributeFilter: ["href", "download", "src", "hidden"] });
      schedule();
    } else {
      observer.disconnect();
      shadow?.host.remove();
      mediaButtons.clear();
      linkButton = undefined;
      activeLink = null;
    }
  }

  function remember(resource) {
    if (!resource?.url) return;
    detected.delete(resource.url);
    detected.set(resource.url, resource);
    if (detected.size > 50) detected.delete(detected.keys().next().value);
    schedule();
  }

  chrome.runtime.onMessage.addListener((message, _sender, respond) => {
    if (message?.type === "guiliu:resource") remember(message.resource);
    if (message?.type === "guiliu:scan-page") respond(scanPage());
  });
  chrome.storage.onChanged.addListener((changes, area) => {
    if (area === "local" && changes.showPageButtons) showButtons(changes.showPageButtons.newValue !== false);
  });
  void chrome.storage.local.get({ showPageButtons: true }).then(({ showPageButtons }) => showButtons(showPageButtons)).catch(() => {});
  void chrome.runtime.sendMessage({ type: "guiliu:frame-resources" }).then((resources) => {
    for (const resource of resources ?? []) {
      if (!detected.has(resource.url)) remember(resource);
    }
  }).catch(() => {});
})();
