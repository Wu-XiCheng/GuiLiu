import "../extension/site-media.js";

declare global {
  var guiliuSiteMedia: { isMediaLink(url: string): boolean };
}

export const isMediaLink = globalThis.guiliuSiteMedia.isMediaLink;
