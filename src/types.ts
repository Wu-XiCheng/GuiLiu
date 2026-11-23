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
  kind: "http" | "torrent";
  infoHash?: string;
  magnet?: string;
  peers: number;
  error?: string;
  contentType?: string;
  segments: Segment[];
  createdAt: string;
  updatedAt: string;
  completedAt?: string;
}

export interface SiteLimit {
  host: string;
  kbps: number;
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

export interface Settings {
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
