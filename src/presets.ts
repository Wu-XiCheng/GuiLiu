import { tr } from "./i18n";
import type { DownloadPreset } from "./types";

export function wirePresets() {
  const list = document.getElementById("preset-list")!;
  const add = document.querySelector<HTMLButtonElement>("#preset-add")!;
  let rules: DownloadPreset[] = [];

  function render(): void {
    add.disabled = rules.length >= 32;
    list.replaceChildren(...rules.map((rule, index) => {
      const row = document.createElement("div");
      row.className = "preset-item";
      const fields = [
        ["host", tr("站点"), "github.com"],
        ["suffix", tr("后缀"), "zip"],
        ["folder", tr("子目录"), tr("软件")],
      ] as const;
      for (const [key, label, example] of fields) {
        const field = document.createElement("label");
        field.className = "field";
        const caption = document.createElement("span");
        caption.className = "field-label";
        caption.textContent = label;
        const input = document.createElement("input");
        input.type = "text";
        input.value = rule[key];
        input.placeholder = example;
        input.maxLength = 160;
        input.spellcheck = false;
        input.addEventListener("input", () => { rule[key] = input.value; });
        field.append(caption, input);
        row.append(field);
      }
      const rowActions = document.createElement("div");
      rowActions.className = "inbox-actions";
      const label = document.createElement("label");
      label.className = "setting-switch";
      const checksum = document.createElement("input");
      checksum.type = "checkbox";
      checksum.checked = rule.sha256;
      checksum.addEventListener("change", () => { rule.sha256 = checksum.checked; });
      label.append(checksum, tr(" SHA-256 校验"));
      rowActions.append(label);
      function action(title: string, disabled: boolean, run: () => void): void {
        const button = document.createElement("button");
        button.type = "button";
        button.className = "ghost-btn";
        button.textContent = title;
        button.setAttribute("aria-label", tr("第 {0} 条规则：{1}", index + 1, title));
        button.disabled = disabled;
        button.addEventListener("click", () => { run(); render(); });
        rowActions.append(button);
      }
      action(tr("上移"), index === 0, () => { rules.splice(index, 1); rules.splice(index - 1, 0, rule); });
      action(tr("下移"), index === rules.length - 1, () => { rules.splice(index, 1); rules.splice(index + 1, 0, rule); });
      action(tr("移除"), false, () => { rules.splice(index, 1); });
      row.append(rowActions);
      return row;
    }));
  }

  add.addEventListener("click", () => {
    rules.push({ host: "", suffix: "", folder: "", sha256: false });
    render();
    list.lastElementChild?.querySelector("input")?.focus();
  });
  return {
    load(next: DownloadPreset[]) {
      rules = next.map((rule) => ({ ...rule }));
      render();
    },
    values: () => rules.map((rule) => ({ ...rule })),
  };
}
