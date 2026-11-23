const state = document.getElementById("state");
const button = document.getElementById("send");

button.addEventListener("click", async () => {
  state.className = "state";
  state.textContent = "正在发送…";
  const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
  const url = tab?.url ?? "";
  if (!/^https?:/i.test(url)) {
    state.className = "state bad";
    state.textContent = "当前页不是 http(s) 地址。";
    return;
  }
  const result = await chrome.runtime.sendMessage({ type: "guiliu:send", url });
  if (result?.ok) {
    state.textContent = "已发送，归流会弹窗确认。";
  } else {
    state.className = "state bad";
    state.textContent = `发送失败：${result?.error ?? "归流未启动"}`;
  }
});
