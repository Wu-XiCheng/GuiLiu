import test from "node:test";
import assert from "node:assert/strict";
import { resourceFromResponse, siteMediaResource, isPlayerDelivery } from "../extension/resources.js";

test("canonicalize sites and keep a Bilibili part selection", () => {
  assert.equal(siteMediaResource("https://www.youtube.com/shorts/jNQXAC9IVRw?si=unused").url, "https://www.youtube.com/watch?v=jNQXAC9IVRw");
  assert.equal(siteMediaResource("https://www.bilibili.com/video/BV1xx411c7mD?p=3&spm_id_from=unused").url, "https://www.bilibili.com/video/BV1xx411c7mD?p=3");
  assert.equal(siteMediaResource("https://player.vimeo.com/video/12345?h=123abc").site, "Vimeo");
  assert.equal(siteMediaResource("https://dai.ly/x12345").url, "https://www.dailymotion.com/video/x12345");
  assert.equal(siteMediaResource("https://www.youtube.com.example.test/watch?v=jNQXAC9IVRw"), null);
  assert.equal(siteMediaResource("https://www.youtube.com/playlist?list=1234"), null);
  assert.equal(isPlayerDelivery("https://media.googlevideo.com/videoplayback"), true);
});

test("extensionless HLS and DASH are media tasks and segments stay filtered", () => {
  const base = { url: "https://example.test/stream", tabId: 1, method: "GET", statusCode: 200, type: "xmlhttprequest" };
  for (const value of ["application/dash+xml", "application/vnd.apple.mpegurl"]) {
    const manifest = resourceFromResponse({ ...base, responseHeaders: [{ name: "Content-Type", value }] });
    assert.equal(manifest.media, true);
    assert.equal(manifest.kind, "播放列表");
  }
  assert.equal(resourceFromResponse({ ...base, url: "https://example.test/seg.m4s", responseHeaders: [{ name: "Content-Type", value: "video/mp4" }] }), null);
});
