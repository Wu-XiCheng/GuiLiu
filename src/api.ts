import { tr, trMessage } from "./i18n";
import type { AppUpdate, SiteLogin, BTNetworkStatus, CollectionItem, DownloadQueue, FileSearch, JobView, PowerState, Priority, ProbeResult, ReleasePlatform, ReleaseSubscription, RemoteSettings, Settings, TorrentFile, TrackerSource, ZIPPreview } from "./types";

export interface EngineInfo {
  port: number;
  token: string;
}

export interface BrowserLink {
  url: string;
  sourceUrl?: string;
  fileName?: string;
  mediaUrls?: string[];
  requestHeaders?: Record<string, BrowserHeaders>;
}

export type BrowserHeaders = Record<string, string>;

let engine: EngineInfo | null = null;

export function setEngine(info: EngineInfo): void {
  engine = info;
}

export function engineBase(): string {
  if (!engine) throw new Error(tr("引擎尚未就绪"));
  return `http://127.0.0.1:${engine.port}`;
}

export function engineToken(): string {
  if (!engine) throw new Error(tr("引擎尚未就绪"));
  return engine.token;
}

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  const headers = new Headers(init.headers);
  headers.set("X-Guiliu-Token", engineToken());
  if (init.body !== undefined && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }
  const res = await fetch(engineBase() + path, { ...init, headers });
  if (!res.ok) {
    let message = `${res.status} ${res.statusText}`;
    try {
      const body = (await res.json()) as { error?: string };
      if (body.error) message = body.error;
    } catch {
      /* non-JSON error bodies fall back to the status line */
    }
    throw new Error(trMessage(message));
  }
  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
}

function releasePath(repo: string): string {
  return "/api/releases/" + repo.split("/").map(encodeURIComponent).join("/");
}

export const api = {
  health: () =>
    request<{
      ok: boolean;
      version: string;
      ingestPort: number;
      ingestReady: boolean;
      ingestError?: string;
    }>("/api/health"),
  listJobs: () => request<JobView[]>("/api/jobs"),
  replaceUrl: (id: string, url: string, resume = false, browserHeaders?: BrowserHeaders) => request<JobView>(`/api/jobs/${id}/url`, { method: "PUT", body: JSON.stringify({ url, continue: resume, browserHeaders }) }),
  probe: (url: string, browserHeaders?: BrowserHeaders) =>
    request<ProbeResult>("/api/probe", { method: "POST", body: JSON.stringify({ url, browserHeaders }) }),
  previewZIP: (url: string) => request<ZIPPreview>("/api/zip/preview", { method: "POST", body: JSON.stringify({ url }) }),
  extractZIP: (url: string, dir: string, stamp: string, selection: number[]) =>
    request<JobView[]>("/api/zip/jobs", { method: "POST", body: JSON.stringify({ url, dir, stamp, selection }) }),
  createCollection: (base: string, items: CollectionItem[]) =>
    request<JobView[]>("/api/collections/jobs", { method: "POST", body: JSON.stringify({ base, items }) }),
  locateFile: (id: string, directory: string, signal: AbortSignal) =>
    request<FileSearch>(`/api/jobs/${id}/locate`, { method: "POST", body: JSON.stringify({ directory }), signal }),
  indexFile: (id: string, signal: AbortSignal) =>
    request<JobView>(`/api/jobs/${id}/fingerprint`, { method: "POST", signal }),
  relinkFile: (id: string, path: string, signal: AbortSignal) =>
    request<JobView>(`/api/jobs/${id}/location`, { method: "PUT", body: JSON.stringify({ path }), signal }),
  releases: () => request<ReleaseSubscription[]>("/api/releases"),
  putRelease: (repo: string, platform: ReleasePlatform) =>
    request<ReleaseSubscription[]>("/api/releases", { method: "PUT", body: JSON.stringify({ repo, platform }) }),
  refreshReleases: () => request<ReleaseSubscription[]>("/api/releases/refresh", { method: "POST" }),
  removeRelease: (repo: string) => request<ReleaseSubscription[]>(releasePath(repo), { method: "DELETE" }),
  markReleaseSeen: (repo: string, tag: string) =>
    request<void>(releasePath(repo) + "/seen", { method: "POST", body: JSON.stringify({ tag }) }),
  downloadRelease: (repo: string, tag: string, assetId: number) =>
    request<JobView>(releasePath(repo) + "/download", { method: "POST", body: JSON.stringify({ tag, assetId }) }),
  createJob: (payload: {
    url?: string;
    sourceUrl?: string;
    browserHeaders?: BrowserHeaders;
    kind?: "http" | "torrent" | "media" | "site";
    site?: { depth: number; maxFiles: number };
    mirrors?: string[];
    sha256?: string;
    magnet?: string;
    seedFile?: string;
    seedName?: string;
    fileName?: string;
    dir?: string;
    connections?: number;
    priority?: Priority;
    later?: boolean;
    startAt?: string;
    queueId?: string;
    trackers?: string[];
    publicMagnet?: boolean;
    files?: number[];
    selectFiles?: boolean;
  }) => request<JobView>("/api/jobs", { method: "POST", body: JSON.stringify(payload) }),
  setPriority: (id: string, priority: Priority) =>
    request<JobView>(`/api/jobs/${id}/priority`, {
      method: "PUT",
      body: JSON.stringify({ priority }),
    }),
  pause: (id: string) => request<JobView>(`/api/jobs/${id}/pause`, { method: "POST" }),
  resume: (id: string) => request<JobView>(`/api/jobs/${id}/resume`, { method: "POST" }),
  cancel: (id: string) => request<JobView>(`/api/jobs/${id}/cancel`, { method: "POST" }),
  reveal: (id: string) => request<JobView>(`/api/jobs/${id}/reveal`, { method: "POST" }),
  open: (id: string) => request<JobView>(`/api/jobs/${id}/open`, { method: "POST" }),
  remove: (id: string) => request<void>(`/api/jobs/${id}`, { method: "DELETE" }),
  setOrder: (ids: string[]) =>
    request<JobView[]>("/api/jobs/order", { method: "PUT", body: JSON.stringify({ ids }) }),
  cancelPower: () => request<PowerState>("/api/power/cancel", { method: "POST" }),
  setQueuePaused: (paused: boolean) => request<Settings>(`/api/queue/${paused ? "pause" : "start"}`, { method: "POST" }),
  saveDownloadQueue: ({ id, ...queue }: DownloadQueue) =>
    request<Settings>(id ? `/api/download-queues/${encodeURIComponent(id)}` : "/api/download-queues", {
      method: id ? "PUT" : "POST", body: JSON.stringify(queue),
    }),
  deleteDownloadQueue: (id: string) =>
    request<Settings>(`/api/download-queues/${encodeURIComponent(id)}`, { method: "DELETE" }),
  setDownloadQueuePaused: (id: string, paused: boolean) =>
    request<Settings>(`/api/download-queues/${encodeURIComponent(id)}/pause`, { method: "PUT", body: JSON.stringify({ paused }) }),
  moveToQueue: (id: string, queueId: string) =>
    request<JobView>(`/api/jobs/${id}/queue`, { method: "PUT", body: JSON.stringify({ queueId }) }),
  pauseAll: () => request<void>("/api/queue/pause-all", { method: "POST" }),
  getSettings: () => request<Settings>("/api/settings"),
  siteLogins: () => request<SiteLogin[]>("/api/site-logins"),
  saveSiteLogin: (entry: SiteLogin & { secret: string }) =>
    request<SiteLogin[]>("/api/site-logins", { method: "PUT", body: JSON.stringify(entry) }),
  removeSiteLogin: (origin: string) =>
    request<SiteLogin[]>(`/api/site-logins?origin=${encodeURIComponent(origin)}`, { method: "DELETE" }),
  setSeeding: (id: string, enabled: boolean) =>
    request<JobView>(`/api/jobs/${id}/seeding`, { method: "PUT", body: JSON.stringify({ enabled }) }),
  checkUpdate: () => request<AppUpdate>("/api/updates"),
  downloadUpdate: (tag: string) =>
    request<JobView>("/api/updates/download", { method: "POST", body: JSON.stringify({ tag }) }),
  getTrackers: (source: TrackerSource) => request<string[]>(`/api/trackers/${source}`),
  setTrackers: (id: string, trackers: string[], publicMagnet: boolean) => request<JobView>(`/api/jobs/${id}/trackers`, { method: "PUT", body: JSON.stringify({ trackers, publicMagnet }) }),
  getBTNetwork: () => request<BTNetworkStatus>("/api/bt/network"),
  mediaTools: () => request<{ ytDlp: string; ffmpeg: string; jsRuntime: string }>("/api/media/tools"),
  previewTorrent: (seedFile: string) => request<TorrentFile[]>("/api/bt/preview", { method: "POST", body: JSON.stringify({ seedFile }) }),
  torrentFiles: (id: string) => request<TorrentFile[]>(`/api/jobs/${id}/torrent-files`),
  selectTorrentFiles: (id: string, files: number[]) => request<JobView>(`/api/jobs/${id}/torrent-files`, { method: "PUT", body: JSON.stringify(files) }),
  getRemote: () => request<RemoteSettings>("/api/remote"),
  pairPhone: (endpoint: string) => request<{ url: string; png: string; expiresIn: number }>("/api/phone/pair", {
    method: "POST", body: JSON.stringify({ endpoint }),
  }),
  revokePhones: () => request<void>("/api/phone/pair", { method: "DELETE" }),
  setRemote: (value: Pick<RemoteSettings, "enabled" | "lan" | "port"> & { rotate: boolean }) =>
    request<RemoteSettings>("/api/remote", { method: "PUT", body: JSON.stringify(value) }),
  putSettings: (s: Settings) =>
    request<Settings>("/api/settings", { method: "PUT", body: JSON.stringify(s) }),
};

/** Opens the SSE stream; the callback receives a full job snapshot each time. */
export function subscribeJobs(
  onJobs: (jobs: JobView[]) => void,
  onError: () => void,
  onIngest?: (link: BrowserLink) => void,
  onPower?: (state: PowerState) => void,
): () => void {
  const source = new EventSource(`${engineBase()}/api/events?token=${encodeURIComponent(engineToken())}`);
  source.addEventListener("jobs", (ev) => {
    try {
      onJobs(JSON.parse((ev as MessageEvent<string>).data) as JobView[]);
    } catch {
      /* a malformed frame is dropped; the next snapshot recovers */
    }
  });
  source.addEventListener("ingest", (ev) => {
    try {
      const payload = JSON.parse((ev as MessageEvent<string>).data) as BrowserLink & { urls?: string[] };
      if (typeof payload.url === "string") onIngest?.(payload);
      else if (Array.isArray(payload.urls)) onIngest?.({ url: payload.urls.join("\n"), mediaUrls: payload.mediaUrls, requestHeaders: payload.requestHeaders });
    } catch {
      /* ignore malformed ingest frames */
    }
  });
  source.addEventListener("power", (ev) => {
    try {
      onPower?.(JSON.parse((ev as MessageEvent<string>).data) as PowerState);
    } catch {
      /* ignore malformed power frames */
    }
  });
  source.onerror = onError;
  return () => source.close();
}
