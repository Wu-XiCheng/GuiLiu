import { DEFAULT_RULES, parseRules } from "./capture-rules.js";

const status = document.getElementById("status");
const fields = Object.keys(DEFAULT_RULES);

function show(message, error = false) {
  status.textContent = message;
  status.dataset.error = String(error);
}

function fill(rules) {
  for (const key of fields) document.getElementById(key).value = rules[key] ?? DEFAULT_RULES[key];
}

document.getElementById("rules-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  const captureRules = Object.fromEntries(fields.map((key) => [key, document.getElementById(key).value.trim()]));
  try {
    parseRules(captureRules);
    await chrome.storage.local.set({ captureRules });
    show("已保存，新下载会按新规则接管。");
  } catch (error) {
    show(error.message, true);
  }
});

document.getElementById("reset").addEventListener("click", () => {
  fill(DEFAULT_RULES);
  show("已填入默认规则，保存后生效。");
});

void chrome.storage.local.get({ captureRules: DEFAULT_RULES }).then(({ captureRules }) => fill(captureRules), () => show("无法读取规则。", true));
