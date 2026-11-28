import "./resource-types.js";
import "./site-media.js";

export const { httpUrl, fileName, describeResource } = globalThis.guiliuResourceTypes;
export const { siteMediaResource, isPlayerDelivery } = globalThis.guiliuSiteMedia;
export const MAX_RESOURCES = 50;
export const RESOURCE_KEY = "resources:";

function decode(value) {
  try {
    return decodeURIComponent(value);
  } catch {
    return value;
  }
}

function dispositionName(value) {
  const encoded = value.match(/(?:^|;)\s*filename\*\s*=\s*"?utf-8'[^']*'([^";]+)/i);
  if (encoded) return fileName(decode(encoded[1].trim()));
  const plain = value.match(/(?:^|;)\s*filename\s*=\s*(?:"((?:[^"\\]|\\.)*)"|([^;]+))/i);
  return plain ? fileName(plain[1]?.replace(/\\(["\\])/g, "$1") ?? plain[2]) : "";
}

export function resourceFromResponse(details) {
  if (details.tabId < 0 || details.method !== "GET" || ![200, 206, 304].includes(details.statusCode)) return null;
  if (details.documentLifecycle && details.documentLifecycle !== "active") return null;
  const headers = new Map((details.responseHeaders ?? []).map(({ name, value }) => [name.toLowerCase(), value ?? ""]));
  const mime = (headers.get("content-type") ?? "").split(";", 1)[0].trim().toLowerCase();
  const disposition = headers.get("content-disposition") ?? "";
  const attachment = /^\s*attachment(?:\s*;|\s*$)/i.test(disposition);
  if (!attachment && ["script", "stylesheet", "font", "image"].includes(details.type)) return null;
  const length = details.statusCode === 206
    ? headers.get("content-range")?.match(/\/(\d+)$/)?.[1]
    : headers.get("content-length");
  const size = Number(length);
  return describeResource(details.url, {
    mime,
    name: dispositionName(disposition),
    attachment,
    media: details.type === "media" && mime !== "application/octet-stream" ? "video" : "",
    size: Number.isSafeInteger(size) && size > 0 ? size : 0,
  });
}
