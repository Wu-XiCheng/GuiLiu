import { tr } from "./i18n";
import type { TorrentFile } from "./types";
import { formatBytes } from "./ui";

export class TorrentPicker {
  private files: TorrentFile[] = [];
  private checked = new Set<number>();
  private list = document.createElement("div");
  private count = document.createElement("span");
  private filter = document.createElement("input");
  private shown = 150;

  constructor(private host: HTMLElement) {
    this.list.className = "torrent-file-list";
    this.count.className = "field-note";
    this.count.setAttribute("role", "status");
    this.filter.type = "search";
    this.filter.placeholder = tr("搜索种子内的文件");
    this.filter.setAttribute("aria-label", this.filter.placeholder);
    this.filter.addEventListener("input", () => { this.shown = 150; this.render(); });
    const tools = document.createElement("div");
    tools.className = "torrent-file-tools";
    for (const [caption, add] of [[tr("全选"), true], [tr("清空"), false]] as const) {
      const button = document.createElement("button");
      button.type = "button";
      button.className = "text-btn";
      button.textContent = caption;
      button.addEventListener("click", () => {
        this.checked = new Set(add ? this.files.map(({ index }) => index) : []);
        this.render();
      });
      tools.append(button);
    }
    tools.append(this.count);
    host.append(this.filter, tools, this.list);
  }

  setFiles(files: TorrentFile[]): void {
    this.files = files;
    this.checked = new Set(files.map(({ index }) => index));
    this.filter.value = "";
    this.shown = 150;
    this.host.hidden = files.length < 2;
    this.render();
  }

  selection(): number[] | undefined {
    return this.checked.size === this.files.length ? undefined : [...this.checked];
  }

  selectedIndices(): number[] { return [...this.checked]; }

  private updateCount(): void {
    const size = this.files.reduce((bytes, file) => bytes + (this.checked.has(file.index) ? file.size : 0), 0);
    this.count.textContent = tr("已选 {0} / {1} · {2}", this.checked.size, this.files.length, formatBytes(size));
  }

  private render(): void {
    const query = this.filter.value.trim().toLocaleLowerCase();
    const matches = query ? this.files.filter((file) => file.name.toLocaleLowerCase().includes(query)) : this.files;
    const rows = matches.slice(0, this.shown).map((file) => {
      const row = document.createElement("label");
      const check = document.createElement("input");
      const name = document.createElement("span");
      const size = document.createElement("small");
      check.type = "checkbox";
      check.checked = this.checked.has(file.index);
      check.addEventListener("change", () => {
        if (check.checked) this.checked.add(file.index);
        else this.checked.delete(file.index);
        this.updateCount();
      });
      name.textContent = name.title = file.name;
      size.textContent = formatBytes(file.size);
      row.append(check, name, size);
      return row;
    });
    this.list.replaceChildren(...rows);
    if (matches.length > this.shown) {
      const more = document.createElement("button");
      more.type = "button";
      more.className = "text-btn";
      more.textContent = tr("显示更多文件");
      more.addEventListener("click", () => { this.shown += 150; this.render(); });
      this.list.append(more);
    }
    if (!matches.length && query) this.list.textContent = tr("没有匹配的文件");
    this.updateCount();
  }
}
