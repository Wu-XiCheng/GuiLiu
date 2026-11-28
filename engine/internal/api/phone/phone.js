const get = (id) => document.getElementById(id);
const tokenKey = "guiliu.phone.session";
let token = "";
try { token = localStorage.getItem(tokenKey) || ""; } catch { /* In-memory session. */ }
let busy = false;
const statusText = {
  queued: "排队中", downloading: "下载中", paused: "已暂停", completed: "已完成",
  error: "下载失败，请在电脑上查看详情", canceled: "已取消",
};

function notice(value, error = false) {
  get("connection").textContent = value;
  get("connection").classList.toggle("bad", error);
}

function saveSession(value) {
  token = value;
  try {
    if (value) localStorage.setItem(tokenKey, value);
    else localStorage.removeItem(tokenKey);
  } catch { /* In-memory session. */ }
}

function controls() {
  get("pairing").hidden = !!token;
  get("send-panel").hidden = get("tasks").hidden = !token;
}

async function request(path, body) {
  const headers = { Accept: "application/json" };
  if (path === "jobs" && token) headers.Authorization = "Bearer " + token;
  if (body !== undefined) headers["Content-Type"] = "application/json";
  const response = await fetch("api/" + path, {
    method: body === undefined ? "GET" : "POST",
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
    credentials: "omit",
    cache: "no-store",
  });
  const payload = await response.json();
  if (!response.ok) {
    if (path === "jobs" && response.status === 401) {
      saveSession("");
      controls();
    }
    throw new Error(payload.error || "无法连接电脑");
  }
  return payload;
}

function bytes(value) {
  if (value < 1024) return value + " B";
  const units = ["KiB", "MiB", "GiB", "TiB"];
  let index = 0;
  let number = value / 1024;
  while (number >= 1024 && index < units.length - 1) {
    number /= 1024;
    index++;
  }
  return number.toFixed(number >= 10 ? 0 : 1) + " " + units[index];
}

function updateJobs(jobs) {
  get("jobs-empty").hidden = jobs.length > 0;
  get("jobs").replaceChildren(...jobs.map((job) => {
    const row = document.createElement("li");
    const name = document.createElement("strong");
    name.textContent = job.name;
    const status = document.createElement("span");
    status.textContent = (job.status === "downloading" && job.checksum === "checking" ? "正在校验" : statusText[job.status] || "等待状态") +
      (job.total > 0 ? " · " + bytes(job.downloaded) + " / " + bytes(job.total) : "") +
      (job.speed > 0 ? " · " + bytes(job.speed) + "/s" : "");
    row.append(name, status);
    if (job.total > 0) {
      const progress = document.createElement("progress");
      progress.setAttribute("aria-label", job.name + "的下载进度");
      progress.max = job.total;
      progress.value = Math.min(job.total, job.downloaded);
      row.append(progress);
    }
    return row;
  }));
}

async function refresh() {
  if (!token || busy || document.hidden) return;
  busy = true;
  try {
    updateJobs(await request("jobs"));
  } catch (error) {
    notice(error.message, true);
  } finally {
    busy = false;
  }
}

function sharedURL(text) {
  return text.trim().match(/(?:https?:\/\/|magnet:\?)[^\s<>"\u3000]+/i)?.[0] || "";
}

window.guiliuReceiveShare = (text) => {
  if (typeof text !== "string") return;
  const url = sharedURL(text);
  if (!url) {
    notice("分享内容里没有可用的下载链接。", true);
    return;
  }
  get("link").value = url;
  if (token) {
    notice("已收到分享链接。");
    get("link").focus();
  }
};

let code = "";
async function readFragment() {
  const input = new URLSearchParams(location.hash.slice(1));
  const pair = input.get("pair");
  if (pair && /^[A-Za-z0-9_-]{22}$/.test(pair)) {
    code = pair;
    get("pair").hidden = false;
    get("pair-instructions").textContent = "配对码只能使用一次，请选择要投递链接的方式。";
    get("pairing").hidden = false;
    if (!/GuiLiuShare\//.test(navigator.userAgent) && /Android/i.test(navigator.userAgent)) {
      try {
        if ((await fetch("guiliu-share.apk", { method: "HEAD" })).ok) {
          get("android-pair").href = "guiliu-share://pair?url=" + encodeURIComponent(location.origin + location.pathname + "#pair=" + code);
          get("android").hidden = false;
        }
      } catch { /* The browser pairing action stays available. */ }
    }
  }
  const shared = input.get("share");
  if (shared) {
    window.guiliuReceiveShare(shared);
    history.replaceState(null, "", location.pathname);
  }
}

get("pair").addEventListener("click", async () => {
  const button = get("pair");
  button.disabled = true;
  try {
    const response = await request("pair", { code });
    saveSession(response.token);
    code = "";
    get("pair").hidden = get("android").hidden = true;
    get("pair-instructions").textContent = "在电脑上生成配对码，然后用手机扫码。";
    history.replaceState(null, "", location.pathname);
    controls();
    notice("电脑已配对。");
    await refresh();
  } catch (error) {
    notice(error.message, true);
  } finally {
    button.disabled = false;
  }
});

get("send").addEventListener("submit", async (event) => {
  event.preventDefault();
  const button = get("submit");
  const field = get("link");
  const url = sharedURL(field.value);
  if (!url) return notice("请输入 HTTP(S) 链接或磁力链接。", true);
  button.disabled = true;
  try {
    await request("jobs", { url });
    if (sharedURL(field.value) === url) field.value = "";
    notice("任务已送到电脑。");
    await refresh();
  } catch (error) {
    notice(error.message, true);
  } finally {
    button.disabled = false;
  }
});

get("disconnect").addEventListener("click", async () => {
  try {
    const response = await fetch("api/session", {
      method: "DELETE", headers: { Authorization: "Bearer " + token }, credentials: "omit", cache: "no-store",
    });
    if (!response.ok && response.status !== 401) throw new Error("电脑拒绝解除配对");
    saveSession("");
    controls();
    notice("本机配对已解除。");
  } catch (error) {
    notice(error.message, true);
  }
});
get("shortcut-address").textContent = location.origin + location.pathname + "#share=";
controls();
notice(token ? "已配对，可向电脑投递。" : "等待配对");
void readFragment();
void refresh();
window.addEventListener("hashchange", () => void readFragment());
window.setInterval(() => void refresh(), 2200);
