import { tr } from "./i18n";
import defaults from "./clipboard-suffixes.txt?raw";

const ENABLED_KEY = "guiliu.clipboardWatch";
const SUFFIXES_KEY = "guiliu.clipboardSuffixes";
export const DEFAULT_SUFFIXES = defaults.trim().split(/\s+/);

export function parseSuffixes(text: string): string[] {
  const suffixes = [...new Set(text.toLowerCase().split(/[\s,，;；]+/).filter(Boolean).map((entry) => entry.replace(/^\./, "")))];
  if (suffixes.length > 128) throw new Error(tr("最多可以保存 128 个文件后缀。"));
  for (const entry of suffixes) {
    if (entry.length > 32 || !/^[a-z0-9][a-z0-9+-]*(?:\.[a-z0-9][a-z0-9+-]*)*$/.test(entry)) {
      throw new Error(tr("无效后缀「{0}」。请输入 zip、.pdf 或 tar.gz 这样的后缀。", entry || "."));
    }
  }
  return suffixes;
}

export function clipboardEnabled(): boolean {
  return localStorage.getItem(ENABLED_KEY) !== "0";
}

export function clipboardSuffixes(): string[] {
  const stored = localStorage.getItem(SUFFIXES_KEY);
  if (stored === null) return DEFAULT_SUFFIXES;
  try {
    return parseSuffixes(stored);
  } catch {
    return DEFAULT_SUFFIXES;
  }
}

export function saveClipboardPreferences(enabled: boolean, suffixes: string[]): void {
  localStorage.setItem(ENABLED_KEY, enabled ? "1" : "0");
  localStorage.setItem(SUFFIXES_KEY, suffixes.join(" "));
}
