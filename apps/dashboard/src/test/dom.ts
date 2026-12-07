// Minimal DOM test helpers built on react-dom/client + act, so component
// tests need no testing library.
import type { ReactNode } from "react";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach } from "vitest";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const cleanups: Array<() => void> = [];
afterEach(() => {
  while (cleanups.length) cleanups.pop()?.();
});

export function render(ui: ReactNode): { container: HTMLElement } {
  const container = document.createElement("div");
  document.body.appendChild(container);
  const root = createRoot(container);
  act(() => root.render(ui));
  cleanups.push(() => {
    act(() => root.unmount());
    container.remove();
  });
  return { container };
}

/** Finds the element whose own text content equals text. */
export function getByText(text: string): HTMLElement {
  const all = Array.from(document.body.querySelectorAll<HTMLElement>("*"));
  const el = all.find((e) => Array.from(e.childNodes).some((n) => n.nodeType === 3 && n.textContent?.trim() === text));
  if (!el) throw new Error(`text not found: ${text}`);
  return el;
}

export function getByLabelText(label: string): HTMLElement {
  const el = document.body.querySelector<HTMLElement>(`[aria-label="${CSS.escape(label)}"]`);
  if (!el) throw new Error(`label not found: ${label}`);
  return el;
}

/** Sets an input's value the way a user would, so React's onChange fires. */
export function changeValue(el: HTMLElement, value: string): void {
  const input = el as HTMLInputElement;
  const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(input), "value")?.set;
  act(() => {
    setter?.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

export function click(el: HTMLElement): void {
  act(() => {
    el.dispatchEvent(new MouseEvent("click", { bubbles: true }));
  });
}
