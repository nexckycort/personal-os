import type { ReactNode } from 'react'
import { ApiError } from '../api/client'
import { AlertTriangle, Inbox, Loader2 } from './icons'

export function Panel({
  title,
  actions,
  children,
  className = '',
}: {
  title?: ReactNode
  actions?: ReactNode
  children: ReactNode
  className?: string
}) {
  return (
    <section className={`panel flex min-w-0 flex-col ${className}`}>
      {(title || actions) && (
        <header className='flex items-center justify-between gap-2 border-b border-line px-3 py-2'>
          <h2 className='truncate text-[11px] font-semibold uppercase tracking-wider text-muted'>
            {title}
          </h2>
          <div className='flex items-center gap-1.5'>{actions}</div>
        </header>
      )}
      <div className='min-w-0 flex-1 p-3'>{children}</div>
    </section>
  )
}

export function PageHeader({
  title,
  subtitle,
  actions,
}: {
  title: string
  subtitle?: ReactNode
  actions?: ReactNode
}) {
  return (
    <div className='mb-3 flex flex-wrap items-end justify-between gap-2'>
      <div>
        <h1 className='text-base font-semibold'>{title}</h1>
        {subtitle && <p className='text-xs text-muted'>{subtitle}</p>}
      </div>
      <div className='flex items-center gap-2'>{actions}</div>
    </div>
  )
}

export function Spinner({ label = 'Loading' }: { label?: string }) {
  return (
    <div
      role='status'
      className='flex items-center gap-2 py-3 text-xs text-muted'
    >
      <Loader2 className='h-3.5 w-3.5 animate-spin' aria-hidden /> {label}…
    </div>
  )
}

export function Empty({ children }: { children: ReactNode }) {
  return (
    <div className='flex items-center gap-2 py-3 text-xs text-muted'>
      <Inbox className='h-3.5 w-3.5' aria-hidden /> {children}
    </div>
  )
}

export function ErrorNote({ error }: { error: unknown }) {
  const msg = error instanceof Error ? error.message : String(error)
  const code = error instanceof ApiError ? error.code : undefined
  return (
    <div
      role='alert'
      className='flex items-start gap-2 rounded-md border border-bad/40 bg-bad/10 px-2.5 py-2 text-xs text-bad'
    >
      <AlertTriangle className='mt-0.5 h-3.5 w-3.5 shrink-0' aria-hidden />
      <span>
        {code && <span className='mr-1 font-mono'>{code}</span>}
        {msg}
      </span>
    </div>
  )
}

const tone: Record<string, string> = {
  ok: 'border-ok/40 bg-ok/10 text-ok',
  warn: 'border-warn/40 bg-warn/10 text-warn',
  bad: 'border-bad/40 bg-bad/10 text-bad',
  muted: 'border-line bg-panel-2 text-muted',
  accent: 'border-accent/40 bg-accent/10 text-accent',
}

export function statusTone(s: string | undefined): keyof typeof tone {
  switch (s) {
    case 'available':
    case 'ok':
    case 'active':
    case 'running':
    case 'completed':
    case 'approved':
    case 'read':
      return 'ok'
    case 'degraded':
    case 'pending':
    case 'permission_required':
    case 'waiting_for_approval':
    case 'approval_required':
    case 'write':
    case 'activating':
      return 'warn'
    case 'unavailable':
    case 'failed':
    case 'rejected':
    case 'dangerous':
    case 'interrupted':
      return 'bad'
    default:
      return 'muted'
  }
}

export function Badge({
  children,
  t,
}: {
  children: ReactNode
  t?: keyof typeof tone
}) {
  return (
    <span
      className={`inline-flex items-center rounded border px-1.5 py-px font-mono text-[10px] ${tone[t ?? 'muted']}`}
    >
      {children}
    </span>
  )
}

export function StatusBadge({ s }: { s: string | undefined }) {
  return <Badge t={statusTone(s)}>{s ?? 'unknown'}</Badge>
}

export function Meter({
  value,
  label,
  sub,
}: {
  value: number | null | undefined
  label: string
  sub?: ReactNode
}) {
  const v = value == null ? null : Math.max(0, Math.min(100, value))
  const color =
    v == null ? 'bg-line' : v > 90 ? 'bg-bad' : v > 70 ? 'bg-warn' : 'bg-accent'
  return (
    <div className='min-w-0'>
      <div className='flex items-baseline justify-between gap-2'>
        <span className='text-[11px] uppercase tracking-wider text-muted'>
          {label}
        </span>
        <span className='tabular font-mono text-sm'>
          {v == null ? '—' : `${v.toFixed(0)}%`}
        </span>
      </div>
      <div
        className='mt-1 h-1.5 overflow-hidden rounded bg-panel-2'
        role='meter'
        aria-label={label}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={v ?? undefined}
      >
        <div
          className={`h-full ${color} transition-[width] duration-500`}
          style={{ width: `${v ?? 0}%` }}
        />
      </div>
      {sub && <div className='mt-1 truncate text-[11px] text-muted'>{sub}</div>}
    </div>
  )
}

export function Stat({
  label,
  value,
  sub,
}: {
  label: string
  value: ReactNode
  sub?: ReactNode
}) {
  return (
    <div className='min-w-0'>
      <div className='text-[11px] uppercase tracking-wider text-muted'>
        {label}
      </div>
      <div className='tabular truncate font-mono text-sm'>{value}</div>
      {sub && <div className='truncate text-[11px] text-muted'>{sub}</div>}
    </div>
  )
}

/** Shown when an optional capability is missing on this machine. */
export function Unavailable({ id, reason }: { id: string; reason?: string }) {
  return (
    <div className='text-xs text-muted'>
      <span className='font-mono'>{id}</span> is not available
      {reason ? `: ${reason}` : ''}.
    </div>
  )
}
