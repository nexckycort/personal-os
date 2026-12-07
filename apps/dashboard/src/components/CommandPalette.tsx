import { useNavigate } from '@tanstack/react-router'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useActions } from '../api/hooks'
import { sections } from '../lib/sections'
import { Search } from './icons'
import { Badge, statusTone } from './ui'

interface Item {
  kind: 'section' | 'action'
  label: string
  hint: string
  risk?: string
  go: () => void
}

/**
 * Ctrl/Cmd+K palette. Selecting an action only opens it in the Actions
 * explorer: nothing is ever executed directly from a search match.
 * Mounted only while open, so every opening starts with an empty query.
 */
export function CommandPalette({ onClose }: { onClose: () => void }) {
  const navigate = useNavigate()
  const { data: actions } = useActions()
  const [q, setQ] = useState('')
  const [sel, setSel] = useState(0)
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    const id = setTimeout(() => inputRef.current?.focus(), 0)
    return () => clearTimeout(id)
  }, [])

  const items = useMemo<Item[]>(() => {
    const all: Item[] = [
      ...sections.map((s) => ({
        kind: 'section' as const,
        label: s.title,
        hint: s.path,
        go: () => navigate({ to: s.path }),
      })),
      ...(actions ?? []).map((a) => ({
        kind: 'action' as const,
        label: a.id,
        hint: a.description,
        risk: a.risk,
        go: () => navigate({ to: '/actions', search: { id: a.id } }),
      })),
    ]
    const n = q.trim().toLowerCase()
    if (!n) return all.slice(0, 40)
    return all
      .map((i) => {
        const l = i.label.toLowerCase()
        const score = l.startsWith(n)
          ? 0
          : l.includes(n)
            ? 1
            : i.hint.toLowerCase().includes(n)
              ? 2
              : 9
        return { i, score }
      })
      .filter((x) => x.score < 9)
      .sort((a, b) => a.score - b.score)
      .slice(0, 40)
      .map((x) => x.i)
  }, [q, actions, navigate])

  const pick = (i: Item | undefined) => {
    if (!i) return
    i.go()
    onClose()
  }
  return (
    <div
      className='fixed inset-0 z-40 flex items-start justify-center bg-black/50 p-4 pt-[12vh]'
      onClick={onClose}
    >
      <div
        role='dialog'
        aria-modal='true'
        aria-label='Command palette'
        className='panel w-full max-w-xl overflow-hidden shadow-2xl'
        onClick={(e) => e.stopPropagation()}
      >
        <div className='flex items-center gap-2 border-b border-line px-3'>
          <Search className='h-4 w-4 text-muted' aria-hidden />
          <input
            ref={inputRef}
            className='w-full bg-transparent py-2.5 text-sm outline-none placeholder:text-muted'
            placeholder='Search sections and actions…'
            value={q}
            role='combobox'
            aria-expanded='true'
            aria-controls='palette-list'
            aria-activedescendant={`pi-${sel}`}
            onChange={(e) => {
              setQ(e.target.value)
              setSel(0)
            }}
            onKeyDown={(e) => {
              if (e.key === 'Escape') onClose()
              else if (e.key === 'ArrowDown') {
                e.preventDefault()
                setSel((s) => Math.min(s + 1, items.length - 1))
              } else if (e.key === 'ArrowUp') {
                e.preventDefault()
                setSel((s) => Math.max(s - 1, 0))
              } else if (e.key === 'Enter') pick(items[sel])
            }}
          />
          <kbd className='text-[10px] text-muted'>esc</kbd>
        </div>
        <ul
          id='palette-list'
          role='listbox'
          className='max-h-[50vh] overflow-y-auto py-1'
        >
          {items.map((i, idx) => (
            <li
              key={i.kind + i.label}
              id={`pi-${idx}`}
              role='option'
              aria-selected={idx === sel}
              className={`flex cursor-pointer items-center gap-2 px-3 py-1.5 ${idx === sel ? 'bg-panel-2' : ''}`}
              onMouseEnter={() => setSel(idx)}
              onClick={() => pick(i)}
            >
              <span className='w-12 text-[10px] uppercase text-muted'>
                {i.kind === 'section' ? 'go to' : 'action'}
              </span>
              <span className='font-mono text-xs'>{i.label}</span>
              <span className='truncate text-[11px] text-muted'>{i.hint}</span>
              {i.risk && i.risk !== 'read' && (
                <span className='ml-auto'>
                  <Badge t={statusTone(i.risk)}>{i.risk}</Badge>
                </span>
              )}
            </li>
          ))}
          {items.length === 0 && (
            <li className='px-3 py-2 text-xs text-muted'>No matches</li>
          )}
        </ul>
      </div>
    </div>
  )
}
