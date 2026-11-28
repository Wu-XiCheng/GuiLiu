// Shared by the worker and the isolated content scripts.
globalThis.guiliuResourceTypes = (() => {
  const FILE_TYPES = {
    "视频": "mp4|m4v|webm|mkv|mov|avi|wmv|flv|mpeg|mpg|ogv",
    "音频": "mp3|m4a|aac|ogg|opus|wav|flac|wma|aiff",
    "图片": "jpg|jpeg|png|gif|webp|avif|svg|ico|bmp|tiff?",
    "文档": "pdf|epub|docx?|xlsx?|pptx?|od[stp]|rtf|txt|csv",
    "压缩包": "zip|7z|rar|tar|gz|bz2|xz|tgz|zst",
    "程序": "exe|msi|msix|apk|dmg|deb|rpm|appimage|iso",
    "文件": "bin|torrent",
    "播放列表": "m3u8?|mpd",
  };
  const SUFFIX_TYPES = Object.entries(FILE_TYPES).map(([kind, suffix]) => [kind, new RegExp(`\\.(?:${suffix})$`, "i")]);
  const MIME_SUFFIXES = new Map([
    ["video/mp4", "mp4"], ["video/webm", "webm"], ["video/quicktime", "mov"],
    ["audio/mpeg", "mp3"], ["audio/mp4", "m4a"], ["audio/wav", "wav"], ["audio/flac", "flac"],
    ["application/pdf", "pdf"], ["application/zip", "zip"], ["application/x-7z-compressed", "7z"],
  ]);

  function httpUrl(raw) {
    if (typeof raw !== "string" || raw.length > 8192) return null;
    try {
      const url = new URL(raw);
      if (!["http:", "https:"].includes(url.protocol) || url.username || url.password) return null;
      return url;
    } catch {
      return null;
    }
  }

  function decode(value) {
    try {
      return decodeURIComponent(value);
    } catch {
      return value;
    }
  }

  function fileName(raw = "") {
    return raw.split(/[/\\]/).at(-1).replace(/[\u0000-\u001f\u007f]/g, "").trim().slice(0, 255);
  }

  function describeResource(raw, { mime = "", name = "", attachment = false, media = "", size = 0 } = {}) {
    const url = httpUrl(raw);
    if (!url) return null;
    url.hash = "";
    const urlName = fileName(decode(url.pathname.split("/").at(-1)));
    name = fileName(name);
    const suffix = SUFFIX_TYPES.find(([, pattern]) => pattern.test(name || urlName))?.[0];
    if (!attachment && /^(?:text\/html|application\/xhtml\+xml)$/.test(mime)) return null;
    if (!attachment && (/\.(?:m4s|cmfv|cmfa|ts)$/i.test(urlName) || /^(?:video\/mp2t|(?:audio|video)\/iso\.segment)$/.test(mime))) return null;

    let kind = suffix;
    if (/^(?:(?:application|audio)\/(?:vnd\.apple\.mpegurl|x-mpegurl|mpegurl)|application\/dash\+xml)$/.test(mime)) kind = "播放列表";
    else if (suffix !== "播放列表" && mime.startsWith("video/")) kind = "视频";
    else if (suffix !== "播放列表" && mime.startsWith("audio/")) kind = "音频";
    else if (!kind && /^(?:application\/(?:pdf|epub\+zip|msword|rtf|vnd\.(?:ms-(?:excel|powerpoint)|openxmlformats-officedocument\..+|oasis\.opendocument\..+))|text\/csv)$/.test(mime)) kind = "文档";
    else if (!kind && /^application\/(?:zip|x-(?:7z-compressed|rar-compressed|tar)|vnd\.rar|gzip)$/.test(mime)) kind = "压缩包";
    else if (!kind && mime.startsWith("image/")) kind = "图片";
    else if (!kind && media) kind = media === "audio" ? "音频" : "视频";
    else if (!kind && (attachment || /^application\/(?:octet-stream|x-msdownload|x-bittorrent)$/.test(mime))) kind = "文件";
    if (!kind) return null;

    const mimeSuffix = MIME_SUFFIXES.get(mime);
    if (!name && !suffix && mimeSuffix) name = fileName(`${(urlName || "download").slice(0, 250)}.${mimeSuffix}`);
    return { url: url.href, label: name || urlName || url.hostname, fileName: kind === "播放列表" ? "" : name, kind, size, media: kind === "播放列表" };
  }
  return { httpUrl, fileName, describeResource };
})();
