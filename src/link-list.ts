import { tr } from "./i18n";
const RANGE = /\[(\d{1,9}):(\d{1,9})\]/;
const MAX_BATCH = 200;

export function expandLinkTemplates(text: string): string {
  const expanded: string[] = [];
  for (const raw of text.split(/\r?\n/)) {
    const line = raw.trim();
    if (!line || line.startsWith("#")) continue;
    const range = RANGE.exec(line);
    if (!range) {
      expanded.push(line);
    } else {
      const first = range[1] ?? "";
      const last = range[2] ?? "";
      const start = Number(first);
      const end = Number(last);
      if (end < start || end - start + 1 > MAX_BATCH || RANGE.test(line.slice(range.index + range[0].length))) {
        throw new Error(tr("每行可使用一组递增编号，单次最多添加 200 个链接。"));
      }
      const width = first.startsWith("0") || last.startsWith("0") ? Math.max(first.length, last.length) : 0;
      for (let value = start; value <= end; value += 1) {
        expanded.push(line.replace(range[0], String(value).padStart(width, "0")));
      }
    }
    if (expanded.length > MAX_BATCH) throw new Error(tr("单次最多添加 200 个链接。"));
  }
  return expanded.join("\n");
}
