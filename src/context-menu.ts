export interface ContextAction {
  label: string;
  run: () => void | Promise<void>;
  danger?: boolean;
  checked?: boolean;
}

export interface ContextGroup {
  label?: string;
  actions: ContextAction[];
}

export function wireContextMenu(
  menu: HTMLElement,
  resolve: (target: Element) => { anchor: HTMLElement; groups: ContextGroup[] } | undefined,
): void {
  let anchor: HTMLElement | undefined;

  function close(restore = false): void {
    if (menu.hidden) return;
    menu.hidden = true;
    anchor?.classList.remove("context-active");
    if (restore) anchor?.focus({ preventScroll: true });
    anchor = undefined;
  }

  function open(target: Element, x?: number, y?: number): boolean {
    const context = resolve(target);
    close();
    if (!context) return false;
    for (const details of document.querySelectorAll<HTMLDetailsElement>(".job-menu[open]")) details.open = false;
    anchor = context.anchor;
    anchor.classList.add("context-active");
    const bounds = anchor.getBoundingClientRect();
    menu.replaceChildren();
    for (const { label, actions } of context.groups) {
      if (!actions.length) continue;
      if (menu.childElementCount) {
        const divider = document.createElement("div");
        divider.className = "context-divider";
        divider.setAttribute("role", "separator");
        menu.append(divider);
      }
      const group = document.createElement("div");
      group.setAttribute("role", "group");
      if (label) {
        const heading = document.createElement("div");
        heading.className = "context-label";
        heading.textContent = label;
        heading.setAttribute("aria-hidden", "true");
        group.setAttribute("aria-label", label);
        group.append(heading);
      }
      for (const { label: name, run, danger, checked } of actions) {
        const item = document.createElement("button");
        item.type = "button";
        item.className = "context-action";
        item.classList.toggle("danger", !!danger);
        item.tabIndex = -1;
        item.setAttribute("role", checked === undefined ? "menuitem" : "menuitemradio");
        if (checked !== undefined) item.setAttribute("aria-checked", String(checked));
        item.textContent = name;
        item.addEventListener("click", () => {
          close(true);
          void run();
        });
        group.append(item);
      }
      menu.append(group);
    }
    menu.hidden = false;
    menu.scrollTop = 0;
    const margin = 8;
    menu.style.left = `${Math.max(margin, Math.min(x ?? bounds.left + 16, window.innerWidth - menu.offsetWidth - margin))}px`;
    menu.style.top = `${Math.max(margin, Math.min(y ?? bounds.bottom, window.innerHeight - menu.offsetHeight - margin))}px`;
    menu.querySelector("button")?.focus({ preventScroll: true });
    return true;
  }

  document.addEventListener("contextmenu", (event) => {
    if (!(event.target instanceof Element)) return;
    if (menu.contains(event.target)) {
      event.preventDefault();
      return;
    }
    if (open(event.target, event.clientX, event.clientY)) event.preventDefault();
  });
  document.addEventListener("pointerdown", (event) => {
    if (event.target instanceof Node && !menu.contains(event.target)) close();
  });
  document.addEventListener("focusin", (event) => {
    if (event.target instanceof Node && !menu.contains(event.target)) close();
  });
  document.addEventListener("keydown", (event) => {
    if ((event.key === "ContextMenu" || (event.shiftKey && event.key === "F10"))
      && event.target instanceof Element && open(event.target)) {
      event.preventDefault();
      return;
    }
    if (menu.hidden) return;
    if (event.key === "Escape" || event.key === "Tab") {
      if (event.key === "Escape") {
        event.preventDefault();
        event.stopImmediatePropagation();
      }
      close(true);
      return;
    }
    const items = [...menu.querySelectorAll("button")];
    const index = items.findIndex((item) => item === document.activeElement);
    const next = event.key === "Home" ? items[0] : event.key === "End" ? items.at(-1)
      : event.key === "ArrowDown" ? items[(index + 1) % items.length]
      : event.key === "ArrowUp" ? items[(index + items.length - 1) % items.length] : undefined;
    if (next) {
      event.preventDefault();
      next.focus();
    }
  }, true);
  document.addEventListener("scroll", (event) => {
    if (event.target !== menu) close();
  }, true);
  window.addEventListener("resize", () => close());
  window.addEventListener("blur", () => close());
}
