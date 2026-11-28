import type { JobStatus, JobView } from "./types";

export const STATUS_TEXT: Record<JobStatus, string> = {
  queued: "排队中",
  downloading: "下载中",
  paused: "已暂停",
  completed: "已完成",
  error: "出错",
  canceled: "已取消",
};

export const DIAGNOSIS: Record<string, [label: string, detail: string]> = {
  scheduled: ["等待定时", "任务将在设定时间进入下载队列。"],
  queue_wait: ["等待队列", "任务在等候队列派发，请检查是否暂停队列、超出同时下载数或处于派发时段之外。"],
  probing: ["探测中", "正在读取文件大小和可用的分段下载能力。"],
  checking: ["正在校验", "已读取文件数据，正在核对 SHA-256。"],
  fingerprinting: ["记录指纹", "正在读取本机文件并保存指纹，供以后找回文件。"],
  disk_wait: ["等待磁盘", "当前磁盘写入或同步已等待超过 750 毫秒。"],
  bt_metadata: ["获取元数据", "正在寻找能提供种子元数据的对等节点。"],
  bt_no_peers: ["等待节点", "当前没有已连接的 BT 对等节点。"],
  bt_no_seeders: ["等待分片", "目前未发现已知的完整做种者，仍可能从现有节点获取部分文件。"],
  waiting_data: ["等待数据", "暂时没有收到新的数据，还没有能确认具体原因的错误。"],
  link_rejected: ["链接被拒", "服务器拒绝了请求，链接可能已过期或需要登录。可重新获取下载链接。"],
  link_missing: ["链接失效", "服务器返回 HTTP 404。可重新获取下载链接。"],
  server_throttle: ["服务器限流", "服务器返回 HTTP 429。可稍后重试或减少连接数。"],
  server_error: ["服务器故障", "服务器返回 HTTP 5xx。可稍后重试。"],
  network_timeout: ["网络超时", "连接或读取数据超时。可检查网络或代理设置。"],
  file_io: ["文件读写失败", "本机文件系统返回错误。可检查磁盘空间、文件夹权限或文件是否被占用。"],
  file_missing: ["文件已移动", "原路径不再有这个文件，可以通过找回文件更新路径。"],
};

const PRIORITY_TEXT: Record<string, string> = {
  high: "高优先",
  low: "低优先",
};

/**
 * The connection-ish column: torrents count peers, plain downloads count
 * parallel segments. Finished jobs skip it — the status column already says so.
 */
function jobLineDetail(job: JobView): string {
  if (job.status === "completed" || job.status === "canceled") return "";
  if (job.kind === "torrent") {
    if (job.bt?.awaitingFiles) return "等待选择文件";
    if (job.status === "downloading" && job.bt && !job.bt.metadataReady) {
      return job.peers > 0 ? `获取元数据 · ${job.peers} 个连接` : "寻找元数据节点";
    }
    const peers = job.peers > 0 ? `${job.peers} 个对等` : "等待对等连接";
    return job.infoHash ? `${peers} · ${job.infoHash.slice(0, 8)}` : peers;
  }
  if (job.kind === "media") return "媒体下载";
  if (job.kind === "zip") return "ZIP 条目";
  return job.supportsRange && job.connections > 1 ? `${job.connections} 连接` : "";
}

const UNITS = ["B", "KB", "MB", "GB", "TB"] as const;

export function formatBytes(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return "0 B";
  let value = n;
  let unit = 0;
  while (value >= 1024 && unit < UNITS.length - 1) {
    value /= 1024;
    unit += 1;
  }
  const digits = value >= 100 || unit === 0 ? 0 : 1;
  return `${value.toFixed(digits)} ${UNITS[unit]}`;
}

export function formatSpeed(n: number): string {
  return n > 0 ? `${formatBytes(n)}/s` : "—";
}

/** "2:05" style remaining time; empty when it cannot be estimated. */
function formatEta(remaining: number, speed: number): string {
  if (speed <= 0 || remaining <= 0) return "";
  const seconds = Math.round(remaining / speed);
  if (seconds < 1) return "即将完成";
  if (seconds < 60) return `约剩 ${seconds} 秒`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `约剩 ${minutes}:${String(seconds % 60).padStart(2, "0")}`;
  const hours = Math.floor(minutes / 60);
  const rest = minutes % 60;
  return rest > 0 ? `约剩 ${hours} 小时 ${rest} 分` : `约剩 ${hours} 小时`;
}

/** Actions still offered for a job in the given state. */
export function actionsFor(job: JobView): Array<{ action: string; label: string; danger?: boolean }> {
  const detail = { action: "detail", label: "详情" };
  switch (job.status) {
    case "downloading":
      return [
        { action: "pause", label: "暂停" },
        { action: "cancel", label: "取消", danger: true },
        detail,
      ];
    case "queued":
      return [
        job.startAt ? { action: "resume", label: "提前排队" } : { action: "pause", label: "暂停" },
        { action: "cancel", label: "取消", danger: true },
        detail,
      ];
    case "paused":
      return [
        job.bt?.awaitingFiles ? { action: "detail", label: "选择文件" } : { action: "resume", label: "继续" },
        { action: "cancel", label: "取消", danger: true },
        detail,
      ];
    case "error":
      if (job.completedAt) return [{ action: "find-file", label: "找回文件" }, { action: "remove", label: "移除记录", danger: true }, detail];
      return [
        job.kind === "http" && (job.diagnosis === "link_rejected" || job.diagnosis === "link_missing")
          ? { action: "refresh-link", label: "换链接" } : { action: "resume", label: "重试" },
        { action: "cancel", label: "取消", danger: true },
        detail,
      ];
    case "completed":
      return [
        { action: "open", label: "打开" },
        { action: "reveal", label: "打开位置" },
        { action: "remove", label: "移除记录", danger: true },
        detail,
      ];
    case "canceled":
      return [detail, { action: "remove", label: "移除记录", danger: true }];
  }
}

class JobRow {
  readonly el: HTMLDivElement;
  private readonly pick: HTMLInputElement;
  private readonly fileIcon: HTMLElement;
  private readonly name: HTMLElement;
  private readonly status: HTMLElement;
  private readonly statusText: HTMLElement;
  private readonly pct: HTMLElement;
  private readonly size: HTMLElement;
  private readonly speed: HTMLElement;
  private readonly conns: HTMLElement;
  private readonly fill: HTMLElement;
  private readonly segments: HTMLElement;
  private readonly segmentBars: HTMLElement[] = [];
  private readonly actions: HTMLElement;
  private readonly error: HTMLElement;
  private readonly eta: HTMLElement;
  private readonly prio: HTMLElement;
  private readonly kind: HTMLElement;
  private lastActionState = "";
  private lastSegmentCount = 0;

  constructor(
    job: JobView,
    private readonly onToggle?: (id: string, picked: boolean) => void,
  ) {
    this.el = document.createElement("div");
    this.el.className = "job";
    this.el.dataset.id = job.id;
    this.el.tabIndex = 0;
    this.el.setAttribute("role", "row");
    this.el.innerHTML = `
      <div class="job-pick-cell" role="cell" hidden><input class="job-pick" type="checkbox" /></div>
      <div class="job-file" role="cell">
        <span class="job-file-icon" aria-hidden="true"></span>
        <div class="job-main">
          <div class="job-top">
            <span class="job-name"></span>
            <span class="job-kind" hidden></span>
            <span class="job-prio" hidden></span>
          </div>
          <span class="conns"></span>
          <div class="job-error" hidden></div>
        </div>
      </div>
      <div class="job-progress" role="cell">
        <div class="job-meta"><span class="size"></span><span class="job-pct"></span></div>
        <div class="track"><div class="track-fill"></div></div>
        <div class="segments"></div>
      </div>
      <div class="job-rate" role="cell"><span class="speed"></span><span class="eta"></span></div>
      <div class="job-side" role="cell"><span class="job-status"><span class="job-status-text"></span></span></div>
      <div class="job-actions" role="cell"></div>`;
    this.pick = this.el.querySelector(".job-pick") as HTMLInputElement;
    this.fileIcon = this.el.querySelector(".job-file-icon") as HTMLElement;
    this.prio = this.el.querySelector(".job-prio") as HTMLElement;
    this.kind = this.el.querySelector(".job-kind") as HTMLElement;
    this.name = this.el.querySelector(".job-name") as HTMLElement;
    this.status = this.el.querySelector(".job-status") as HTMLElement;
    this.statusText = this.el.querySelector(".job-status-text") as HTMLElement;
    this.pct = this.el.querySelector(".job-pct") as HTMLElement;
    this.size = this.el.querySelector(".size") as HTMLElement;
    this.speed = this.el.querySelector(".speed") as HTMLElement;
    this.conns = this.el.querySelector(".conns") as HTMLElement;
    this.fill = this.el.querySelector(".track-fill") as HTMLElement;
    this.segments = this.el.querySelector(".segments") as HTMLElement;
    this.actions = this.el.querySelector(".job-actions") as HTMLElement;
    this.error = this.el.querySelector(".job-error") as HTMLElement;
    this.eta = this.el.querySelector(".eta") as HTMLElement;
    this.pick.addEventListener("change", () => {
      this.el.classList.toggle("is-picked", this.pick.checked);
      this.onToggle?.(this.el.dataset.id ?? "", this.pick.checked);
    });
  }

  update(job: JobView): void {
    this.el.dataset.status = job.status;
    let name = job.fileName;
    if (!name && job.kind === "http") {
      try { name = decodeURIComponent(new URL(job.url).pathname.split("/").at(-1) ?? ""); } catch { /* use the fallback label */ }
    }
    this.name.textContent = name || "等待解析";
    this.name.title = job.path || job.url;
    this.pick.setAttribute("aria-label", `选择 ${this.name.textContent}`);
    this.fileIcon.dataset.category = job.category;
    const extension = name.match(/\.([a-z0-9]{1,5})$/i)?.[1];
    this.fileIcon.textContent = (extension || (job.kind === "torrent" ? "BT" : "文件")).toUpperCase();

    this.status.dataset.status = job.status;
    const diagnosis = job.diagnosis ? DIAGNOSIS[job.diagnosis] : undefined;
    this.statusText.textContent = diagnosis?.[0] ?? (job.status === "downloading" && job.checksum === "checking" ? "正在校验"
      : job.startAt && job.status === "queued" ? "等待定时" : STATUS_TEXT[job.status]);
    this.statusText.title = diagnosis?.[1] ?? (job.startAt ? new Date(job.startAt).toLocaleString() : "");

    const total = job.totalSize > 0 ? formatBytes(job.totalSize) : "未知大小";
    this.size.textContent = job.status === "completed" ? total : `${formatBytes(job.downloaded)} / ${total}`;
    this.size.title = this.size.textContent;
    this.speed.textContent = job.status === "downloading" ? formatSpeed(job.speed) : "—";
    this.conns.textContent = jobLineDetail(job);
    this.eta.textContent =
      job.status === "downloading"
        ? formatEta(job.totalSize - job.downloaded, job.speed)
        : "";

    // Only unusual priorities are worth a badge; "normal" is the default.
    this.prio.hidden = job.priority === "normal";
    this.prio.textContent = PRIORITY_TEXT[job.priority] ?? "";
    this.prio.dataset.priority = job.priority;
    // A torrent job downloads from a swarm, not from one URL; the tag keeps
    // that visible once the row no longer shows peer counts.
    this.kind.hidden = job.kind !== "torrent";
    this.kind.textContent = "种子";

    const pct =
      job.totalSize > 0
        ? Math.min(100, Math.max(0, (job.downloaded / job.totalSize) * 100))
        : 0;
    // A finished job already says "已完成" in the status column.
    this.pct.textContent =
      job.totalSize > 0 && job.status !== "completed" ? `${pct.toFixed(pct >= 10 ? 0 : 1)}%` : "";
    this.fill.style.width = `${pct}%`;
    this.fill.classList.toggle("is-paused", job.status === "paused" || job.status === "queued");
    this.fill.classList.toggle("is-error", job.status === "error" || job.status === "canceled");

    this.renderSegments(job);

    if (job.error) {
      this.error.hidden = false;
      this.error.textContent = job.error;
    } else {
      this.error.hidden = true;
      this.error.textContent = "";
    }

    const actionState = `${job.status}:${!!job.startAt}:${!!job.bt?.awaitingFiles}:${!!job.completedAt}:${job.status === "error" ? job.diagnosis ?? "" : ""}`;
    if (this.lastActionState !== actionState) {
      this.lastActionState = actionState;
      const [primary, ...rest] = actionsFor(job);
      const buttonFor = (action: NonNullable<typeof primary>) => {
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = action.danger ? "action danger" : "action";
        btn.dataset.action = action.action;
        btn.dataset.id = job.id;
        btn.textContent = action.label;
        return btn;
      };
      this.actions.replaceChildren();
      if (primary) this.actions.append(buttonFor(primary));
      if (rest.length) {
        const menu = document.createElement("details");
        menu.className = "job-menu";
        const toggle = document.createElement("summary");
        toggle.textContent = "···";
        toggle.setAttribute("aria-label", "更多操作");
        const panel = document.createElement("div");
        panel.className = "job-menu-panel";
        panel.append(...rest.map(buttonFor));
        menu.append(toggle, panel);
        this.actions.append(menu);
      }
    }
  }

  /** Batch mode only: show the checkbox and reflect the current selection.
   *  The `has-pick` class adds the checkbox column; without it the grid would
   *  reserve space for a hidden input that is not a grid item at all. */
  setPicked(on: boolean, selectable: boolean): void {
    this.pick.parentElement!.hidden = !selectable;
    this.el.classList.toggle("has-pick", selectable);
    this.pick.checked = on;
    this.el.classList.toggle("is-picked", on);
  }

  private renderSegments(job: JobView): void {
    // Per-segment bars describe work in flight; finished or failed jobs read
    // better as one aggregate bar.
    const multi =
      job.segments.length > 1 &&
      job.status !== "completed" &&
      job.status !== "error" &&
      job.status !== "canceled";
    this.el.classList.toggle("has-segments", multi);
    if (!multi) {
      if (this.lastSegmentCount !== 0) {
        this.segments.replaceChildren();
        this.segmentBars.length = 0;
        this.lastSegmentCount = 0;
      }
      return;
    }
    if (this.segmentBars.length !== job.segments.length) {
      this.segments.replaceChildren();
      this.segmentBars.length = 0;
      for (let i = 0; i < job.segments.length; i += 1) {
        const seg = job.segments[i];
        const bar = document.createElement("div");
        bar.className = "segment";
        // Segment widths mirror their byte ranges so the strip stays honest
        // when the last segment is shorter than the rest.
        bar.style.flexGrow = String(seg ? seg.end - seg.start + 1 : 1);
        const fill = document.createElement("div");
        fill.className = "segment-done";
        bar.appendChild(fill);
        this.segments.appendChild(bar);
        this.segmentBars.push(fill);
      }
      this.lastSegmentCount = job.segments.length;
    }
    job.segments.forEach((seg, i) => {
      const bar = this.segmentBars[i];
      if (!bar) return;
      const size = seg.end - seg.start + 1;
      const done = Math.min(Math.max(seg.done, 0), size);
      bar.style.width = size > 0 ? `${(done / size) * 100}%` : "0%";
    });
  }
}

export interface JobListOptions {
  /** Show row checkboxes for batch actions (downloads page only). */
  selectable?: boolean;
  selected?: Set<string>;
  onToggle?: (id: string, picked: boolean) => void;
  /** Let rows be dragged to change the queue order (downloads page only). */
  draggable?: boolean;
}

export class JobList {
  private readonly rows = new Map<string, JobRow>();

  constructor(
    private readonly root: HTMLElement,
    private readonly empty?: HTMLElement,
    private readonly opts: JobListOptions = {},
  ) {}

  update(jobs: JobView[]): void {
    if (this.empty) this.empty.hidden = jobs.length > 0;
    const seen = new Set<string>();

    let previous: HTMLElement | null = null;
    for (const job of jobs) {
      seen.add(job.id);
      let row = this.rows.get(job.id);
      if (!row) {
        row = new JobRow(job, this.opts.onToggle);
        this.rows.set(job.id, row);
      }
      row.update(job);
      row.setPicked(this.opts.selected?.has(job.id) ?? false, this.opts.selectable ?? false);
      row.el.draggable = this.opts.draggable ?? false;
      // Keep DOM order in sync with the newest-first API order.
      const desired: ChildNode | null = previous
        ? previous.nextSibling
        : this.root.firstChild;
      if (row.el !== desired) {
        this.root.insertBefore(row.el, desired);
      }
      previous = row.el;
    }

    for (const [id, row] of this.rows) {
      if (!seen.has(id)) {
        row.el.remove();
        this.rows.delete(id);
      }
    }
  }
}
