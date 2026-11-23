import type { JobView, PowerState, Priority, ProbeResult, Settings } from "./types";

export interface EngineInfo {
  port: number;
  token: string;
}

let engine: EngineInfo | null = null;

export function setEngine(info: EngineInfo): void {
  engine = info;
}

export function engineBase(): string {
  if (!engine) throw new Error("引擎尚未就绪");
  return `http://127.0.0.1:${engine.port}`;
}

export function engineToken(): string {
  if (!engine) throw new Error("引擎尚未就绪");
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
    throw new Error(message);
  }
  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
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
  probe: (url: string) =>
    request<ProbeResult>("/api/probe", { method: "POST", body: JSON.stringify({ url }) }),
  createJob: (payload: {
    url?: string;
    kind?: "http" | "torrent";
    magnet?: string;
    seedFile?: string;
    seedName?: string;
    fileName?: string;
    dir?: string;
    connections?: number;
    priority?: Priority;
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
  getSettings: () => request<Settings>("/api/settings"),
  putSettings: (s: Settings) =>
    request<Settings>("/api/settings", { method: "PUT", body: JSON.stringify(s) }),
};

/** Opens the SSE stream; the callback receives a full job snapshot each time. */
export function subscribeJobs(
  onJobs: (jobs: JobView[]) => void,
  onError: () => void,
  onIngest?: (url: string) => void,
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
      const payload = JSON.parse((ev as MessageEvent<string>).data) as { url?: string };
      if (payload.url) onIngest?.(payload.url);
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
