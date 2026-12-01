import { tr } from "./i18n";
import { api } from "./api";
import type { SiteLogin } from "./types";

const $ = <T extends HTMLElement>(id: string): T => document.getElementById(id) as T;
const message = (error: unknown) => error instanceof Error ? error.message : String(error);

export function wireSiteCapture(pickFolder: (input: HTMLInputElement) => Promise<boolean>): void {
  const form = $<HTMLFormElement>("site-capture");
  const directory = $<HTMLInputElement>("site-dir");
  const start = $<HTMLButtonElement>("capture-site");
  const status = $("site-capture-status");
  $("site-pick-dir").addEventListener("click", () => void pickFolder(directory));
  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (start.disabled) return;
    start.disabled = true;
    status.textContent = "";
    try {
      await api.createJob({
        kind: "site",
        url: $<HTMLInputElement>("site-url").value,
        dir: directory.value.trim() || undefined,
        queueId: $<HTMLSelectElement>("site-queue").value || undefined,
        site: {
          depth: $<HTMLInputElement>("site-depth").valueAsNumber,
          maxFiles: $<HTMLInputElement>("site-files").valueAsNumber,
        },
      });
      status.textContent = tr("镜像任务已加入下载队列。");
    } catch (err) {
      status.textContent = message(err);
    } finally {
      start.disabled = false;
    }
  });
}

export function wireSiteLogins(): () => Promise<void> {
  const form = $<HTMLFormElement>("site-login-form");
  const list = $("login-list");
  const origin = $<HTMLInputElement>("login-origin");
  const mode = $<HTMLSelectElement>("login-mode");
  const username = $<HTMLInputElement>("login-user");
  const secret = $<HTMLInputElement>("login-secret");
  const save = $<HTMLButtonElement>("save-login");
  const status = $("site-login-status");
  let busy = false;

  function syncMode(): void {
    const cookie = mode.value === "cookie";
    $("login-user-row").hidden = cookie;
    username.required = !cookie;
    $("login-secret-label").textContent = cookie ? tr("会话 Cookie") : tr("密码");
  }

  function render(entries: SiteLogin[]): void {
    const items = entries.map((entry) => {
      const row = document.createElement("li");
      row.className = "login-item";
      const text = document.createElement("span");
      text.textContent = entry.username ? `${entry.origin} · ${entry.username}` : `${entry.origin} · Cookie`;
      const actions = document.createElement("div");
      actions.className = "link-tools";
      const edit = document.createElement("button");
      edit.type = "button";
      edit.className = "ghost-btn";
      edit.textContent = tr("编辑");
      edit.addEventListener("click", () => {
        origin.value = entry.origin;
        mode.value = entry.mode;
        username.value = entry.username ?? "";
        secret.value = "";
        syncMode();
        secret.focus();
      });
      const remove = document.createElement("button");
      remove.type = "button";
      remove.className = "ghost-btn danger";
      remove.textContent = tr("删除");
      remove.addEventListener("click", () => void change(() => api.removeSiteLogin(entry.origin), tr("已删除站点登录信息。")));
      actions.append(edit, remove);
      row.append(text, actions);
      return row;
    });
    if (!items.length) {
      const empty = document.createElement("li");
      empty.textContent = tr("没有已保存的站点。");
      items.push(empty);
    }
    list.replaceChildren(...items);
  }

  async function change(request: () => Promise<SiteLogin[]>, result = ""): Promise<void> {
    if (busy) return;
    busy = true;
    save.disabled = true;
    status.textContent = "";
    try {
      render(await request());
      status.textContent = result;
      secret.value = "";
    } catch (error) {
      status.textContent = message(error);
    } finally {
      busy = false;
      save.disabled = false;
    }
  }

  syncMode();
  mode.addEventListener("change", () => { secret.value = ""; syncMode(); });
  form.addEventListener("submit", (event) => {
    event.preventDefault();
    void change(() => api.saveSiteLogin({
      origin: origin.value.trim(),
      mode: mode.value === "cookie" ? "cookie" : "password",
      username: username.value,
      secret: secret.value,
    }), tr("已保存站点登录信息。"));
  });
  return () => change(api.siteLogins);
}
