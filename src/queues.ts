import { api } from "./api";
import { tr } from "./i18n";
import type { DownloadQueue, Settings } from "./types";

const $ = <T extends HTMLElement>(id: string): T => document.getElementById(id) as T;

export const DEFAULT_QUEUE: DownloadQueue = {
  id: "default", name: "默认队列", maxConcurrent: 0, paused: false, window: { start: "", end: "" },
};

export function queueName(queue: DownloadQueue): string {
  return queue.id === DEFAULT_QUEUE.id && queue.name === DEFAULT_QUEUE.name ? tr(queue.name) : queue.name;
}

export function fillQueueSelect(select: HTMLSelectElement, queues: DownloadQueue[], placeholder?: string): void {
  const previous = select.value;
  const options = queues.map((queue) => new Option(queueName(queue), queue.id));
  select.replaceChildren(...(placeholder ? [new Option(placeholder, ""), ...options] : options));
  if (options.some((option) => option.value === previous)) select.value = previous;
}

export function wireQueueEditor(onSave: (settings: Settings) => void): (queues: DownloadQueue[]) => void {
  const editor = $<HTMLFormElement>("queue-editor");
  const select = $<HTMLSelectElement>("edit-queue");
  const name = $<HTMLInputElement>("queue-name");
  const limit = $<HTMLInputElement>("queue-limit");
  const start = $<HTMLInputElement>("policy-start");
  const end = $<HTMLInputElement>("policy-end");
  const paused = $<HTMLInputElement>("queue-paused");
  const save = $<HTMLButtonElement>("save-queue");
  const remove = $<HTMLButtonElement>("delete-queue");
  const cancel = $<HTMLButtonElement>("cancel-delete-queue");
  const status = $("queue-editor-status");
  let queues: DownloadQueue[] = [];
  let busy = false;
  let confirming = false;

  function syncButtons(): void {
    select.disabled = busy || queues.length === 0;
    save.disabled = select.disabled;
    for (const field of [name, limit, start, end, paused, remove]) field.disabled = select.disabled;
    remove.hidden = !select.value || select.value === DEFAULT_QUEUE.id;
    remove.textContent = confirming ? tr("确认删除") : tr("删除队列");
    cancel.hidden = !confirming;
  }

  function render(): void {
    const queue = queues.find(({ id }) => id === select.value);
    name.value = queue ? queueName(queue) : "";
    limit.value = String(queue?.maxConcurrent ?? 0);
    paused.checked = queue?.paused ?? false;
    start.value = queue?.window.start ?? "";
    end.value = queue?.window.end ?? "";
    confirming = false;
    status.textContent = "";
    syncButtons();
  }

  function load(next: DownloadQueue[]): void {
    if (JSON.stringify(queues) === JSON.stringify(next)) return;
    const previous = queues.find(({ id }) => id === select.value);
    const firstLoad = queues.length === 0;
    queues = next;
    fillQueueSelect(select, queues, tr("新建队列…"));
    if (firstLoad) select.value = DEFAULT_QUEUE.id;
    if (JSON.stringify(previous) !== JSON.stringify(queues.find(({ id }) => id === select.value)) || firstLoad) render();
  }

  async function persist(deleting: boolean): Promise<void> {
    if (busy) return;
    const id = select.value;
    const saved = queues.find((queue) => queue.id === id);
    const draftName = name.value.trim();
    const queue: DownloadQueue = {
      id, name: saved && draftName === queueName(saved) ? saved.name : draftName, maxConcurrent: limit.valueAsNumber, paused: paused.checked,
      window: { start: start.value, end: end.value },
    };
    busy = true;
    confirming = false;
    syncButtons();
    status.textContent = "";
    try {
      const settings = deleting ? await api.deleteDownloadQueue(id) : await api.saveDownloadQueue(queue);
      onSave(settings);
      select.value = deleting ? DEFAULT_QUEUE.id : id || settings.downloadQueues?.at(-1)?.id || DEFAULT_QUEUE.id;
      render();
      status.textContent = deleting ? tr("队列已删除，任务已转入默认队列。") : tr("队列已保存。");
    } catch (error) {
      status.textContent = error instanceof Error ? error.message : String(error);
    } finally {
      busy = false;
      syncButtons();
    }
  }

  syncButtons();
  select.addEventListener("change", render);
  editor.addEventListener("submit", (event) => {
    event.preventDefault();
    void persist(false);
  });
  remove.addEventListener("click", () => {
    if (confirming) {
      void persist(true);
      return;
    }
    confirming = true;
    status.textContent = tr("删除后，此队列的任务会转入默认队列。");
    syncButtons();
  });
  cancel.addEventListener("click", () => {
    confirming = false;
    status.textContent = "";
    syncButtons();
    remove.focus();
  });
  return load;
}
