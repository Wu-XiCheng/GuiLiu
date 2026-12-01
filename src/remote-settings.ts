import { tr } from "./i18n";
import { api } from "./api";
import type { RemoteSettings } from "./types";

export function wireRemoteSettings(copyText: (value: string, message: string) => Promise<void>): () => Promise<void> {
  const form = document.querySelector<HTMLFormElement>("#remote-form")!;
  const enabled = form.querySelector<HTMLInputElement>("#remote-enabled")!;
  const lan = form.querySelector<HTMLInputElement>("#remote-lan")!;
  const port = form.querySelector<HTMLInputElement>("#remote-port")!;
  const save = form.querySelector<HTMLButtonElement>("#remote-save")!;
  const state = form.querySelector<HTMLElement>("#remote-state")!;
  const credentials = document.getElementById("remote-credentials")!;
  const endpoint = credentials.querySelector<HTMLSelectElement>("#remote-endpoint")!;
  const secret = credentials.querySelector<HTMLInputElement>("#remote-secret")!;
  const reveal = credentials.querySelector<HTMLButtonElement>("#remote-reveal")!;
  const rotate = credentials.querySelector<HTMLButtonElement>("#remote-rotate")!;
  const pair = document.querySelector<HTMLButtonElement>("#phone-pair")!;
  const revoke = document.querySelector<HTMLButtonElement>("#phone-revoke")!;
  const code = document.getElementById("phone-code")!;
  const qr = document.querySelector<HTMLImageElement>("#phone-qr")!;
  const phoneState = document.getElementById("phone-state")!;
  let phoneURL = "";
  let phoneTimer = 0;
  let phoneBusy = false;
  let phoneAvailable = false;
  let phoneEpoch = 0;
  let loaded = false;

  function phoneNotice(text: string, error = false): void {
    phoneState.textContent = text;
    phoneState.dataset.state = error ? "bad" : "";
  }

  function clearCode(): void {
    phoneEpoch++;
    window.clearTimeout(phoneTimer);
    phoneURL = "";
    code.hidden = true;
    qr.removeAttribute("src");
  }

  function phoneButtons(): void {
    pair.disabled = phoneBusy || !phoneAvailable || !endpoint.value || endpoint.value.startsWith("http://127.");
    revoke.disabled = phoneBusy || !phoneAvailable;
  }

  async function changePhonePair(revokeAll: boolean): Promise<void> {
    if (phoneBusy) return;
    clearCode();
    const epoch = phoneEpoch;
    phoneBusy = true;
    phoneButtons();
    try {
      if (revokeAll) {
        await api.revokePhones();
        phoneNotice(tr("已撤销全部手机会话"));
      } else {
        const result = await api.pairPhone(endpoint.value);
        if (epoch !== phoneEpoch) return;
        phoneURL = result.url;
        qr.src = result.png;
        code.hidden = false;
        phoneNotice("");
        phoneTimer = window.setTimeout(() => {
          clearCode();
          phoneNotice(tr("配对码已过期，可重新生成"));
        }, result.expiresIn * 1000);
      }
    } catch (error) {
      phoneNotice(error instanceof Error ? error.message : String(error), true);
    } finally {
      phoneBusy = false;
      phoneButtons();
    }
  }

  function revealSecret(visible: boolean): void {
    secret.type = visible ? "text" : "password";
    reveal.setAttribute("aria-pressed", String(visible));
    reveal.textContent = visible ? tr("隐藏") : tr("显示");
  }

  function render(config: RemoteSettings): void {
    enabled.checked = config.enabled;
    lan.checked = config.lan;
    lan.disabled = !config.enabled;
    port.value = String(config.port);
    credentials.hidden = !config.running;
    const addresses = config.endpoints ?? [];
    endpoint.replaceChildren(...addresses.map((url) => new Option(url, url)));
    if (addresses[1]) endpoint.value = addresses[1];
    clearCode();
    phoneNotice("");
    phoneAvailable = config.running && config.lan;
    phoneButtons();
    secret.value = config.secret ?? "";
    revealSecret(false);
    state.textContent = config.error || (config.running ? tr("远程服务已启动") : tr("远程服务已关闭"));
    state.dataset.state = config.error ? "bad" : config.running ? "ok" : "";
  }

  function showError(error: unknown): void {
    state.textContent = error instanceof Error ? error.message : String(error);
    state.dataset.state = "bad";
  }

  async function saveConfig(rotateSecret: boolean): Promise<void> {
    if (save.disabled || !form.reportValidity()) return;
    save.disabled = rotate.disabled = true;
    try {
      render(await api.setRemote({ enabled: enabled.checked, lan: lan.checked, port: port.valueAsNumber, rotate: rotateSecret }));
      loaded = true;
      if (rotateSecret) state.textContent = tr("密钥已换新，原密钥已失效");
    } catch (error) {
      showError(error);
    } finally {
      save.disabled = rotate.disabled = false;
    }
  }

  enabled.addEventListener("change", () => { lan.disabled = !enabled.checked; });
  form.addEventListener("submit", (event) => {
    event.preventDefault();
    void saveConfig(false);
  });
  reveal.addEventListener("click", () => revealSecret(secret.type === "password"));
  rotate.addEventListener("click", () => void saveConfig(true));
  endpoint.addEventListener("change", () => { clearCode(); phoneNotice(""); phoneButtons(); });
  pair.addEventListener("click", () => void changePhonePair(false));
  revoke.addEventListener("click", () => void changePhonePair(true));
  document.getElementById("phone-copy")!.addEventListener("click", () => {
    if (phoneURL) void copyText(phoneURL, tr("已复制手机配对链接"));
  });
  credentials.querySelector("#remote-copy-url")!.addEventListener("click", () => void copyText(endpoint.value, tr("已复制 RPC 地址")));
  credentials.querySelector("#remote-copy-secret")!.addEventListener("click", () => void copyText(secret.value, tr("已复制 RPC 密钥")));

  return async () => {
    revealSecret(false);
    if (loaded || save.disabled) return;
    save.disabled = true;
    try {
      render(await api.getRemote());
      loaded = true;
    } catch (error) {
      showError(error);
    } finally {
      save.disabled = false;
    }
  };
}
