import { invoke, isTauri } from "@tauri-apps/api/core";
import englishText from "./locales/en";
import englishErrors from "./locales/en-errors";

const preference = "guiliu.language";
const restoreSettings = "guiliu.languageSettings";
export const language = localStorage.getItem(preference) === "en" ? "en" : "zh-CN";
const interpolate = (text: string, args: readonly unknown[]) =>
  text.replace(/\{(\d+)\}/g, (placeholder, index: string) => Number(index) < args.length ? String(args[Number(index)]) : placeholder);

export function tr(key: string, ...args: unknown[]): string {
  const value = language === "en" && Object.hasOwn(englishText, key) ? englishText[key]! : key;
  return args.length ? interpolate(value, args) : value;
}

const errorPatterns = Object.entries(englishErrors).filter(([key]) => key.includes("{0}")).map(([key, translation]) => {
  const escape = (part: string) => part.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return { pattern: new RegExp("^" + key.split("{0}").map(escape).join("([\\s\\S]+)") + "$"), translation };
});

export function trMessage(message: string): string {
  if (language !== "en") return message;
  if (Object.hasOwn(englishErrors, message)) return englishErrors[message]!;
  const translated = tr(message);
  if (translated !== message) return translated;
  for (const { pattern, translation } of errorPatterns) {
    const match = pattern.exec(message);
    if (match && match[1] !== message) return interpolate(translation, match.slice(1).map(trMessage));
  }
  if (message.startsWith("FTP: ")) return "FTP: " + trMessage(message.slice(5));
  return message;
}

export function localizeMarkup(root: Element | DocumentFragment): void {
  if (language !== "en") return;
  const translateText = (node: Text): void => {
    const key = node.data.trim();
    if (key) node.data = node.data.replace(key, () => tr(key));
  };
  const translateAttrs = (element: Element): void => {
    for (const attr of ["title", "aria-label", "placeholder", "alt"]) {
      const value = element.getAttribute(attr);
      if (value) element.setAttribute(attr, tr(value));
    }
    if (element instanceof HTMLTemplateElement) localizeMarkup(element.content);
  };
  if (root instanceof Element) translateAttrs(root);
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT | NodeFilter.SHOW_ELEMENT);
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    if (node instanceof Text) translateText(node);
    else if (node instanceof Element) translateAttrs(node);
  }
}

export function wireLanguage(): boolean {
  document.documentElement.lang = language;
  localizeMarkup(document.documentElement);
  const selector = document.getElementById("app-language") as HTMLSelectElement;
  selector.value = language;
  selector.addEventListener("change", () => {
    localStorage.setItem(preference, selector.value);
    sessionStorage.setItem(restoreSettings, "1");
    window.location.reload();
  });
  if (isTauri()) void invoke("set_desktop_language", { english: language === "en" }).catch(console.warn);
  const returnToSettings = sessionStorage.getItem(restoreSettings) === "1";
  sessionStorage.removeItem(restoreSettings);
  return returnToSettings;
}
