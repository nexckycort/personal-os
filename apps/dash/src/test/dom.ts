// Minimal DOM test helpers built on react-dom/client + act, so component
// tests need no testing library.
import { act, type ReactNode } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach } from 'vitest'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const cleanups: (() => void)[] = []
afterEach(() => {
  while (cleanups.length) cleanups.pop()?.()
})

export function render(ui: ReactNode): { container: HTMLElement } {
  const container = document.createElement('div')
  document.body.appendChild(container)
  const root = createRoot(container)
  act(() => root.render(ui))
  cleanups.push(() => {
    act(() => root.unmount())
    container.remove()
  })
  return { container }
}

/** Finds the element whose own text content equals text. */
export function getByText(text: string): HTMLElement {
  const all = Array.from(document.body.querySelectorAll<HTMLElement>('*'))
  const el = all.find((e) =>
    Array.from(e.childNodes).some(
      (n) => n.nodeType === 3 && n.textContent?.trim() === text
    )
  )
  if (!el) throw new Error(`text not found: ${text}`)
  return el
}

export function getByLabelText(label: string): HTMLElement {
  const el = document.body.querySelector<HTMLElement>(
    `[aria-label="${CSS.escape(label)}"]`
  )
  if (!el) throw new Error(`label not found: ${label}`)
  return el
}

/** Sets an input's value the way a user would, so React's onChange fires. */
export function changeValue(el: HTMLElement, value: string): void {
  act(() => {
    // Call the prototype's value setter (bypassing React's instance tracker).
    Reflect.set(Object.getPrototypeOf(el), 'value', value, el)
    el.dispatchEvent(new Event('input', { bubbles: true }))
  })
}

export function click(el: HTMLElement): void {
  act(() => {
    el.dispatchEvent(new MouseEvent('click', { bubbles: true }))
  })
}
