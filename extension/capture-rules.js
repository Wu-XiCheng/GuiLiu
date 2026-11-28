export const DEFAULT_RULES = {
  extensions: "7z aac aiff apk appimage avi avif bin bmp bz2 cab csv deb dmg doc docx epub exe flac flv gif gz heic ico iso jpeg jpg jar m4a m4v mkv mov mp3 mp4 mpeg mpg msi msix ogg opus pdf pkg png ppt pptx rar rpm rtf sha256sums svg tar tgz tiff torrent txt wav webm webp wma wmv xls xlsx xz zip zst",
  excludedSites: "*.windowsupdate.com\n*.update.microsoft.com",
  excludedAddresses: "",
};

function tokens(text) {
  return [...new Set(text.trim().split(/\s+/).filter(Boolean))];
}

export function parseRules(rules) {
  const extensions = new Set(tokens(rules.extensions.toLowerCase()).map((item) => item.replace(/^\./, "")));
  if ([...extensions].some((item) => item !== "*" && !/^[a-z0-9][a-z0-9.+-]*$/.test(item))) {
    throw new Error("文件后缀填写 zip、tar.gz 等，或用 * 接管所有文件类型。");
  }
  const sites = tokens(rules.excludedSites.toLowerCase()).map((item) => {
    const wild = item.startsWith("*.");
    const hostname = item.replace(/^\*\./, "").replace(/\.$/, "");
    if (!hostname || /[/\\*:@?#]/.test(hostname)) throw new Error(`无效站点：${item}`);
    const canonical = new URL(`https://${hostname}`).hostname;
    return { hostname: canonical, wild };
  });
  const addresses = tokens(rules.excludedAddresses).map((item) => {
    const prefix = item.endsWith("*");
    const url = new URL(prefix ? item.slice(0, -1) : item);
    if (!/^https?:$/.test(url.protocol) || url.username || url.password || url.href.includes("*")) {
      throw new Error(`无效地址：${item}`);
    }
    url.hash = "";
    return { url: url.href, prefix };
  });
  return { extensions, sites, addresses };
}

export function allowsCapture(rules, name, downloadAddresses, referrer) {
  for (const raw of [...downloadAddresses, referrer]) {
    if (!raw) continue;
    const address = new URL(raw);
    address.hash = "";
    const host = address.hostname.replace(/\.$/, "");
    if (rules.sites.some(({ hostname, wild }) => host === hostname || (wild && host.endsWith(`.${hostname}`)))) return false;
    if (rules.addresses.some(({ url, prefix }) => prefix ? address.href.startsWith(url) : address.href === url)) return false;
  }
  if (rules.extensions.has("*")) return true;
  const paths = downloadAddresses.map((address) => new URL(address).pathname);
  const names = name?.includes(".") ? [name] : paths;
  return names.some((value) => {
    let decoded = value;
    try { decoded = decodeURIComponent(value); } catch { /* keep the original path */ }
    const lower = decoded.toLowerCase();
    return [...rules.extensions].some((extension) => lower.endsWith(`.${extension}`));
  });
}
