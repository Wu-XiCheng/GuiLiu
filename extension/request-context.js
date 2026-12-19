const replayable = new Set([
  "accept", "accept-language", "authorization", "cookie", "origin", "referer", "user-agent",
  "x-requested-with", "x-csrf-token", "x-xsrf-token", "x-api-key", "x-auth-token", "x-access-token",
  "x-session-token", "x-download-token", "x-authorization", "x-signature", "x-timestamp", "x-client-id",
  "sec-fetch-dest", "sec-fetch-mode", "sec-fetch-site", "sec-fetch-user",
]);

export function captureHeaders(headers = []) {
  const result = {};
  for (const { name, value } of headers) {
    const key = name.toLowerCase();
    if (typeof value !== "string" || (!replayable.has(key) && !key.startsWith("sec-ch-ua"))) continue;
    if (key === "cookie" && result[key]) result[key] += "; " + value;
    else result[key] = value;
  }
  return result;
}
