export type JobStatus =
  | "queued"
  | "downloading"
  | "paused"
  | "completed"
  | "error"
  | "canceled";

export type Priority = "high" | "normal" | "low";

export interface Segment {
  start: number;
  end: number;
  done: number;
}

export interface JobView {
  id: string;
  url: string;
  finalUrl: string;
  sourceUrl?: string;
  checksum?: "checking" | "verified" | "missing" | "mismatch" | "error";
  fingerprint?: string;
  diagnosis?: string;
  archiveEntry?: string;
  fileName: string;
  path: string;
  dir: string;
  totalSize: number;
  downloaded: number;
  speed: number;
  connections: number;
  supportsRange: boolean;
  status: JobStatus;
  priority: Priority;
  queueSeq: number;
  queueId: string;
  kind: "http" | "torrent" | "media" | "zip" | "ftp" | "site";
  mirrors?: string[];
  expectedSha256?: string;
  site?: { files: number; skipped: number };
  seed?: { enabled: boolean; active: boolean; uploaded: number; error?: string };
  category: CategoryKind;
  infoHash?: string;
  magnet?: string;
  trackers?: string[];
  publicMagnet?: boolean;
  bt?: { metadataReady: boolean; knownPeers: number; seeders: number; trackerCount: number; bootstrapActive: boolean; awaitingFiles?: boolean; fileCount?: number };
  peers: number;
  error?: string;
  contentType?: string;
  segments: Segment[];
  createdAt: string;
  updatedAt: string;
  completedAt?: string;
  startAt?: string;
}

export interface SiteLogin {
  origin: string;
  mode: "password" | "cookie";
  username?: string;
}

export interface AppUpdate {
  current: string;
  latest: string;
  available: boolean;
  page: string;
  installer?: string;
  installerSha256?: string;
  publishedAt: string;
}

export interface TorrentFile { index: number; name: string; size: number }

export interface ZIPEntry { index: number; name: string; size: number; compressed: number }
export interface ZIPPreview { entries: ZIPEntry[]; skipped: number; size: number; stamp: string }
export interface CollectionItem { url: string; fileName: string; folder: string; sha256?: string }
export interface FileSearch { matches: string[]; scanned: number; limited: boolean }

export type ReleasePlatform = "all" | "windows-x64" | "windows-arm64" | "linux-x64" | "mac-arm64";
export interface ReleaseSubscription {
  repo: string;
  platform: ReleasePlatform;
  seen?: string;
  checked: string;
  error?: string;
  latest?: {
    tag_name: string;
    name: string;
    body: string;
    published_at: string;
    assets: { id: number; name: string; size: number; digest?: string }[];
  };
}

export interface SiteLimit {
  host: string;
  kbps: number;
  connections?: number;
}

export type CategoryKind =
  | "video"
  | "audio"
  | "image"
  | "document"
  | "archive"
  | "program"
  | "other";

export type AfterAllDone = "" | "shutdown" | "sleep";

export interface DownloadPreset {
  host: string;
  suffix: string;
  folder: string;
  sha256: boolean;
}

export interface Settings {
  userAgent?: string;
  downloadDir: string;
  connections: number;
  maxConcurrent: number;
  speedLimitKBps: number;
  autoOpenFolder: boolean;
  proxy: string;
  categoriesEnabled: boolean;
  categoryDirs: Record<CategoryKind, string>;
  siteLimits: SiteLimit[] | null;
  afterAllDone: AfterAllDone;
  queuePaused?: boolean;
  queueWindow: { start: string; end: string };
  downloadQueues?: DownloadQueue[];
  torrentTrackers?: string[];
  downloadPresets?: DownloadPreset[];
  btNetwork?: { port: number; disableIPv6: boolean; portMapping: boolean; bootstrapTrackers: boolean };
}

export interface DownloadQueue {
  id: string;
  name: string;
  maxConcurrent: number;
  paused: boolean;
  window: Settings["queueWindow"];
}

export interface BTNetworkStatus {
  port: number;
  ipv6: boolean;
  portMapping: boolean;
  fallbackPort: boolean;
  dhtNodes: number;
}

export type TrackerSource = "ngosang" | "xiu2";

export interface RemoteSettings {
  enabled: boolean;
  lan: boolean;
  port: number;
  secret?: string;
  running: boolean;
  endpoints: string[] | null;
  error?: string;
}

/** The pending "when everything is done" action pushed over SSE. */
export interface PowerState {
  action: "" | "shutdown" | "sleep";
  seconds: number;
}

export interface ProbeResult {
  finalUrl: string;
  fileName: string;
  size: number;
  ranges: boolean;
  etag?: string;
  lastModified?: string;
  contentType?: string;
  contentLength: number;
}
