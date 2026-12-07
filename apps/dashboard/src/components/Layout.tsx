import { Link, Outlet, useRouterState } from '@tanstack/react-router'
import { useEffect, useState } from 'react'
import { api } from '../api/client'
import { useApprovals, useAudit, useHealth } from '../api/hooks'
import { useEvents } from '../lib/events'
import { relativeTime } from '../lib/format'
import { mobileSections, sections } from '../lib/sections'
import { CommandPalette } from './CommandPalette'
import { Command, LogOut, Menu, X } from './icons'
import { StatusBadge } from './ui'

function ConnectionIndicator() {
  const { state } = useEvents()
  const health = useHealth()
  const daemonOk = health.data?.status === 'ok' && !health.isError
  const color = !daemonOk ? 'bg-bad' : state === 'open' ? 'bg-ok' : 'bg-warn'
  const label = !daemonOk
    ? 'daemon unreachable'
    : state === 'open'
      ? 'live'
      : state === 'connecting'
        ? 'reconnecting'
        : 'offline'
  return (
    <span
      className='flex items-center gap-1.5 text-[11px] text-muted'
      role='status'
      aria-live='polite'
    >
      <span className={`h-2 w-2 rounded-full ${color}`} aria-hidden />
      {label}
    </span>
  )
}

function RecentActivity() {
  const { data } = useAudit('limit=8')
  return (
    <div className='border-t border-line px-3 py-2'>
      <div className='mb-1 text-[10px] uppercase tracking-wider text-muted'>
        Recent activity
      </div>
      <ul className='space-y-0.5'>
        {(data?.entries ?? []).map((e) => (
          <li
            key={e.id}
            className='flex items-center justify-between gap-2 text-[11px]'
          >
            <span
              className='truncate font-mono'
              title={`${e.action_id} · ${e.client_id}`}
            >
              {e.action_id}
            </span>
            <span className={e.status === 'failed' ? 'text-bad' : 'text-muted'}>
              {relativeTime(e.time)}
            </span>
          </li>
        ))}
        {data && (data.entries ?? []).length === 0 && (
          <li className='text-[11px] text-muted'>nothing yet</li>
        )}
      </ul>
    </div>
  )
}

function NavList({ onNavigate }: { onNavigate?: () => void }) {
  const pending = useApprovals(true).data?.length ?? 0
  return (
    <nav aria-label='Main' className='flex-1 overflow-y-auto py-2'>
      {sections.map((s) => (
        <Link
          key={s.path}
          to={s.path}
          onClick={onNavigate}
          activeOptions={{ exact: s.path === '/' }}
          className='mx-2 flex items-center gap-2 rounded-md px-2 py-1.5 text-xs text-muted hover:bg-panel-2 hover:text-fg data-[status=active]:bg-panel-2 data-[status=active]:text-fg'
        >
          <s.icon className='h-3.5 w-3.5' aria-hidden />
          <span className='flex-1'>{s.title}</span>
          {s.path === '/activity' && pending > 0 && (
            <span className='rounded bg-warn/20 px-1 font-mono text-[10px] text-warn'>
              {pending}
            </span>
          )}
        </Link>
      ))}
    </nav>
  )
}

async function logout() {
  await api('/api/logout', { method: 'POST' }).catch(() => {})
  window.location.reload()
}

export function Layout() {
  const [palette, setPalette] = useState(false)
  const [drawer, setDrawer] = useState(false)
  const path = useRouterState({ select: (s) => s.location.pathname })
  const title = sections.find((s) => s.path === path)?.title ?? 'Personal OS'

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        setPalette((p) => !p)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

  useEffect(() => {
    document.title = `${title} · Personal OS`
  }, [title])

  return (
    <div className='flex h-full'>
      <a
        href='#main'
        className='sr-only focus:not-sr-only focus:absolute focus:z-50 focus:bg-panel focus:p-2'
      >
        Skip to content
      </a>
      <aside className='hidden w-52 shrink-0 flex-col border-r border-line bg-panel md:flex'>
        <div className='flex h-11 items-center gap-2 border-b border-line px-3'>
          <img src='/icon.svg' alt='' className='h-5 w-5' />
          <span className='text-xs font-semibold tracking-wide'>
            Personal OS
          </span>
        </div>
        <NavList />
        <RecentActivity />
      </aside>

      {drawer && (
        <div
          className='fixed inset-0 z-30 bg-black/60 md:hidden'
          onClick={() => setDrawer(false)}
        >
          <aside
            className='flex h-full w-64 flex-col border-r border-line bg-panel'
            onClick={(e) => e.stopPropagation()}
            aria-label='Navigation drawer'
          >
            <div className='flex h-11 items-center justify-between border-b border-line px-3'>
              <span className='text-xs font-semibold'>Personal OS</span>
              <button
                className='btn'
                onClick={() => setDrawer(false)}
                aria-label='Close menu'
              >
                <X className='h-3.5 w-3.5' />
              </button>
            </div>
            <NavList onNavigate={() => setDrawer(false)} />
          </aside>
        </div>
      )}

      <div className='flex min-w-0 flex-1 flex-col'>
        <header className='flex h-11 shrink-0 items-center gap-2 border-b border-line bg-panel/60 px-3 backdrop-blur'>
          <button
            className='btn md:hidden'
            onClick={() => setDrawer(true)}
            aria-label='Open menu'
          >
            <Menu className='h-3.5 w-3.5' />
          </button>
          <span className='text-xs font-medium'>{title}</span>
          <button
            className='btn ml-auto hidden sm:inline-flex'
            onClick={() => setPalette(true)}
            aria-label='Open command palette'
          >
            <Command className='h-3 w-3' />{' '}
            <span className='text-muted'>Search</span>{' '}
            <kbd className='text-[10px] text-muted'>Ctrl K</kbd>
          </button>
          <button
            className='btn ml-auto sm:hidden'
            onClick={() => setPalette(true)}
            aria-label='Search'
          >
            <Command className='h-3.5 w-3.5' />
          </button>
          <ConnectionIndicator />
          <button
            className='btn'
            onClick={() => void logout()}
            aria-label='Sign out'
            title='Sign out'
          >
            <LogOut className='h-3.5 w-3.5' />
          </button>
        </header>
        <main
          id='main'
          className='min-w-0 flex-1 overflow-y-auto p-3 pb-20 md:p-4 md:pb-4'
        >
          <Outlet />
        </main>
        <nav
          aria-label='Quick'
          className='fixed inset-x-0 bottom-0 z-20 flex border-t border-line bg-panel pb-[env(safe-area-inset-bottom)] md:hidden'
        >
          {mobileSections.map((s) => (
            <Link
              key={s.path}
              to={s.path}
              activeOptions={{ exact: s.path === '/' }}
              className='flex flex-1 flex-col items-center gap-0.5 py-2 text-[10px] text-muted data-[status=active]:text-accent'
            >
              <s.icon className='h-4 w-4' aria-hidden />
              {s.title}
            </Link>
          ))}
          <button
            className='flex flex-1 flex-col items-center gap-0.5 py-2 text-[10px] text-muted'
            onClick={() => setDrawer(true)}
          >
            <Menu className='h-4 w-4' aria-hidden />
            More
          </button>
        </nav>
      </div>
      {palette && <CommandPalette onClose={() => setPalette(false)} />}
    </div>
  )
}

export { StatusBadge }
