// Shared by the extension worker, isolated content scripts and desktop UI.
globalThis.guiliuSiteMedia = (() => {
  function httpURL(raw) {
    try {
      const url = new URL(raw);
      return (url.protocol === "https:" || url.protocol === "http:") && !url.username && !url.password ? url : null;
    } catch { return null; }
  }

  function siteMediaResource(raw, title = "") {
    const url = httpURL(raw);
    if (!url) return null;
    const path = url.pathname;
    const host = url.hostname;
    let address, site;
    if (["youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com", "youtu.be", "youtube-nocookie.com", "www.youtube-nocookie.com"].includes(host)) {
      const id = host === "youtu.be" ? path.split("/")[1]
        : path === "/watch" ? url.searchParams.get("v") : path.match(/^\/(?:shorts|embed|live)\/([^/]+)/)?.[1];
      if (!/^[\w-]{11}$/.test(id ?? "")) return null;
      address = `https://www.youtube.com/watch?v=${id}`;
      site = "YouTube";
    } else if (["bilibili.com", "www.bilibili.com", "m.bilibili.com", "player.bilibili.com", "b23.tv"].includes(host)) {
      let id = path.match(/^\/video\/((?:BV[0-9a-z]+|av\d+))(?:\/|$)/i)?.[1];
      if (host === "player.bilibili.com" && path === "/player.html") {
        const bvid = url.searchParams.get("bvid");
        const aid = url.searchParams.get("aid");
        id = /^BV[0-9A-Za-z]+$/.test(bvid ?? "") ? bvid : /^\d+$/.test(aid ?? "") ? `av${aid}` : undefined;
      }
      const episode = path.match(/^\/bangumi\/play\/((?:ep|ss)\d+)(?:\/|$)/)?.[1];
      if (id) address = `https://www.bilibili.com/video/${id}`;
      else if (episode) address = `https://www.bilibili.com/bangumi/play/${episode}`;
      else if (host === "b23.tv" && /^\/[\w-]+\/?$/.test(path)) address = `https://b23.tv${path}`;
      if (!address) return null;
      const part = url.searchParams.get("p") ?? url.searchParams.get("page");
      if (id && /^\d+$/.test(part ?? "") && Number(part) > 1) address += `?p=${part}`;
      site = "哔哩哔哩";
    } else if (["vimeo.com", "www.vimeo.com", "player.vimeo.com"].includes(host) && /(?:^|\/)\d+\/?$/.test(path)) {
      address = `${url.origin}${path}${url.searchParams.has("h") ? `?h=${encodeURIComponent(url.searchParams.get("h"))}` : ""}`;
      site = "Vimeo";
    } else if (["dailymotion.com", "www.dailymotion.com", "dai.ly"].includes(host)) {
      const id = path.match(host === "dai.ly" ? /^\/([a-z0-9]+)\/?$/i : /^\/(?:embed\/)?video\/([a-z0-9]+)(?:[\/_-]|$)/i)?.[1];
      if (!id) return null;
      address = `https://www.dailymotion.com/video/${id}`;
      site = "Dailymotion";
    }
    if (!address) return null;
    const label = title.replace(/\s*(?:[-–—]\s*YouTube|_哔哩哔哩_bilibili|\s+on Vimeo)\s*$/i, "").trim().slice(0, 200);
    return { url: address, label: label || `${site} 视频`, site, fileName: "", kind: "网页视频", media: true, size: 0 };
  }

  function isMediaLink(raw) {
    const url = httpURL(raw);
    return !!url && (/\.(?:m3u8?|mpd)$/i.test(url.pathname) || !!siteMediaResource(raw));
  }

  function isPlayerDelivery(raw) {
    const host = httpURL(raw)?.hostname ?? "";
    return /(^|\.)(?:googlevideo\.com|bilivideo\.(?:com|cn|net)|bilivideo\.cn)$/i.test(host);
  }

  return { siteMediaResource, isMediaLink, isPlayerDelivery };
})();
