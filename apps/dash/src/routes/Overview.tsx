import { Link } from '@tanstack/react-router'
import {
  useHealth,
  useActionQuery,
  useExecute,
  useActionInfo,
  isUsable,
  useApprovals,
} from '../api/hooks'
import { Table } from '../components/DataView'
import { Lock, Moon, Volume2 } from '../components/icons'
import {
  Badge,
  ErrorNote,
  Meter,
  Panel,
  Spinner,
  Stat,
  Unavailable,
} from '../components/ui'
import { useEvents, useLatestEvent, useNow } from '../lib/events'
import {
  formatBytes,
  formatDuration,
  formatRate,
  relativeTime,
} from '../lib/format'
import { isRecord, isRecordArray, toText } from '../lib/guards'

// Shapes produced by the system capability (internal/capabilities/system).
interface Metrics {
  time: string
  uptime_seconds: number
  cpu: {
    usage_percent: number
    per_core_percent?: number[]
    load?: { load1: number; load5: number; load15: number }
  }
  memory: {
    total_bytes: number
    used_bytes: number
    used_percent: number
    swap_total_bytes: number
    swap_used_bytes: number
  }
  disks?: {
    device: string
    read_bytes_per_sec: number
    write_bytes_per_sec: number
  }[]
  network?: {
    interface: string
    rx_bytes_per_sec: number
    tx_bytes_per_sec: number
  }[]
  temperatures?: { cpu_celsius?: number; max_celsius?: number }
  battery?: { present: boolean; percent?: number; status?: string }
}
/** Shallow check of a metrics event payload (sent by the daemon). */
function isMetrics(v: unknown): v is Metrics {
  return (
    isRecord(v) &&
    typeof v.uptime_seconds === 'number' &&
    isRecord(v.cpu) &&
    typeof v.cpu.usage_percent === 'number' &&
    isRecord(v.memory) &&
    typeof v.memory.used_percent === 'number'
  )
}

interface Status {
  hostname: string
  distribution: string
  kernel: string
  session_type: string
  desktop?: string
  uptime: { seconds: number; human: string }
}
interface Usage {
  [k: string]: unknown
}

function QuickActions() {
  const run = useExecute()
  const lock = useActionInfo('power.lock').action
  const mute = useActionInfo('audio.mute').action
  const suspend = useActionInfo('power.suspend').action
  const items = [
    { a: lock, icon: Lock, label: 'Lock', go: () => run('power.lock') },
    { a: mute, icon: Volume2, label: 'Mute', go: () => run('audio.mute') },
    {
      a: suspend,
      icon: Moon,
      label: 'Suspend',
      go: () => run('power.suspend'),
    },
  ].filter((i) => isUsable(i.a))
  if (items.length === 0)
    return (
      <p className='text-xs text-muted'>
        No quick actions available for this session.
      </p>
    )
  return (
    <div className='flex flex-wrap gap-2'>
      {items.map((i) => (
        <button
          key={i.label}
          className='btn'
          onClick={() => i.go().catch(() => {})}
        >
          <i.icon className='h-3.5 w-3.5' aria-hidden /> {i.label}
        </button>
      ))}
    </div>
  )
}

export function Overview() {
  const health = useHealth()
  const { state } = useEvents()
  const live = useLatestEvent('system.metrics.updated', isMetrics)
  // Fallback when no live events arrive (telemetry disabled or SSE down).
  const polled = useActionQuery<Metrics>('system.metrics', undefined, {
    refetchInterval: live.at && state === 'open' ? false : 5_000,
  })
  const metrics = live.data ?? polled.data
  const updatedAt = live.at ?? polled.dataUpdatedAt
  const now = useNow(5_000)
  const stale = updatedAt ? now - updatedAt > 15_000 : false
  const status = useActionQuery<Status>('system.status')
  const procs = useActionQuery<{ processes: Record<string, unknown>[] }>(
    'processes.list',
    { limit: 8, sort: 'cpu' },
    { refetchInterval: 10_000 }
  )
  const net = useActionQuery<Usage>('network.status')
  const storage = useActionQuery<Usage>('storage.usage')
  const pending = useApprovals(true).data ?? []

  return (
    <div className='grid gap-3 lg:grid-cols-3'>
      <Panel
        className='lg:col-span-2'
        title='System'
        actions={
          <span className={`text-[11px] ${stale ? 'text-warn' : 'text-muted'}`}>
            {live.at ? 'live' : 'polled'} ·{' '}
            {updatedAt ? relativeTime(new Date(updatedAt)) : '—'}
            {stale && ' (stale)'}
          </span>
        }
      >
        {!metrics && polled.isLoading && <Spinner />}
        {polled.error && !metrics && <ErrorNote error={polled.error} />}
        {!polled.usable && !live.data && !polled.isLoading && (
          <Unavailable
            id='system.metrics'
            reason={polled.action?.availability.reason}
          />
        )}
        {metrics && (
          <div
            className={`grid grid-cols-2 gap-4 sm:grid-cols-4 ${stale ? 'opacity-60' : ''}`}
          >
            <Meter
              label='CPU'
              value={metrics.cpu.usage_percent}
              sub={
                metrics.cpu.load
                  ? `load ${metrics.cpu.load.load1.toFixed(2)}`
                  : undefined
              }
            />
            <Meter
              label='Memory'
              value={metrics.memory.used_percent}
              sub={`${formatBytes(metrics.memory.used_bytes)} / ${formatBytes(metrics.memory.total_bytes)}`}
            />
            <Meter
              label='Swap'
              value={
                metrics.memory.swap_total_bytes
                  ? (metrics.memory.swap_used_bytes /
                      metrics.memory.swap_total_bytes) *
                    100
                  : null
              }
              sub={`${formatBytes(metrics.memory.swap_used_bytes)} / ${formatBytes(metrics.memory.swap_total_bytes)}`}
            />
            <Stat
              label='Temperature'
              value={
                metrics.temperatures?.cpu_celsius != null
                  ? `${metrics.temperatures.cpu_celsius.toFixed(0)} °C`
                  : '—'
              }
              sub={
                metrics.temperatures?.max_celsius != null
                  ? `max ${metrics.temperatures.max_celsius.toFixed(0)} °C`
                  : undefined
              }
            />
            <Stat
              label='Uptime'
              value={formatDuration(metrics.uptime_seconds)}
            />
            <Stat
              label='Network'
              value={`↓ ${formatRate((metrics.network ?? []).reduce((s, n) => s + n.rx_bytes_per_sec, 0))}`}
              sub={`↑ ${formatRate((metrics.network ?? []).reduce((s, n) => s + n.tx_bytes_per_sec, 0))}`}
            />
            <Stat
              label='Disk I/O'
              value={`R ${formatRate((metrics.disks ?? []).reduce((s, d) => s + d.read_bytes_per_sec, 0))}`}
              sub={`W ${formatRate((metrics.disks ?? []).reduce((s, d) => s + d.write_bytes_per_sec, 0))}`}
            />
            <Stat
              label='Battery'
              value={
                metrics.battery?.present && metrics.battery.percent != null
                  ? `${metrics.battery.percent.toFixed(0)}%`
                  : '—'
              }
              sub={metrics.battery?.status}
            />
          </div>
        )}
        {metrics?.cpu.per_core_percent && (
          <div
            className='mt-4 flex h-10 items-end gap-0.5'
            aria-label='Per-core CPU usage'
          >
            {metrics.cpu.per_core_percent
              .map((p, core) => ({ core, p }))
              .map(({ core, p }) => (
                <div
                  key={core}
                  className='flex-1 rounded-sm bg-accent/70'
                  style={{ height: `${Math.max(3, p)}%` }}
                  title={`core ${core}: ${p.toFixed(0)}%`}
                />
              ))}
          </div>
        )}
      </Panel>

      <Panel title='Host & daemon'>
        <div className='grid grid-cols-2 gap-3'>
          <Stat
            label='Daemon'
            value={
              health.data ? (
                <Badge t='ok'>{health.data.status}</Badge>
              ) : health.error ? (
                <Badge t='bad'>down</Badge>
              ) : (
                '…'
              )
            }
            sub={
              health.data
                ? `v${health.data.version} · pid ${health.data.pid}`
                : undefined
            }
          />
          <Stat
            label='Daemon uptime'
            value={formatDuration(health.data?.uptime_seconds)}
          />
          {status.data && (
            <>
              <Stat
                label='Host'
                value={status.data.hostname}
                sub={status.data.distribution}
              />
              <Stat
                label='Kernel'
                value={status.data.kernel}
                sub={`${status.data.session_type} ${status.data.desktop ?? ''}`}
              />
            </>
          )}
        </div>
        {pending.length > 0 && (
          <Link
            to='/activity'
            className='mt-3 block rounded-md border border-warn/40 bg-warn/10 px-2 py-1.5 text-xs text-warn'
          >
            {pending.length} approval{pending.length > 1 ? 's' : ''} pending →
          </Link>
        )}
        <div className='mt-3'>
          <QuickActions />
        </div>
      </Panel>

      <Panel
        className='lg:col-span-2'
        title='Top processes'
        actions={
          <Link to='/processes' className='text-[11px] text-accent'>
            all →
          </Link>
        }
      >
        {procs.isLoading && <Spinner />}
        {procs.error && <ErrorNote error={procs.error} />}
        {!procs.usable && !procs.isLoading && (
          <Unavailable id='processes.list' />
        )}
        {procs.data && (
          <Table
            rows={procs.data.processes}
            columns={[
              'pid',
              'name',
              'user',
              'cpu_percent',
              'mem_percent',
              'rss_bytes',
            ]}
            searchable={false}
            rowKey={(r) => String(r.pid)}
          />
        )}
      </Panel>

      <div className='grid gap-3'>
        <Panel title='Network'>
          {net.isLoading && <Spinner />}
          {net.error && <ErrorNote error={net.error} />}
          {!net.usable && !net.isLoading && <Unavailable id='network.status' />}
          {net.data && <SummaryKV data={net.data} />}
        </Panel>
        <Panel title='Storage'>
          {storage.isLoading && <Spinner />}
          {storage.error && <ErrorNote error={storage.error} />}
          {!storage.usable && !storage.isLoading && (
            <Unavailable id='storage.usage' />
          )}
          {storage.data && <StorageSummary data={storage.data} />}
        </Panel>
      </div>
    </div>
  )
}

function SummaryKV({ data }: { data: Usage }) {
  const entries = Object.entries(data).filter(
    ([, v]) => v === null || typeof v !== 'object'
  )
  return (
    <dl className='grid grid-cols-[max-content_1fr] gap-x-3 gap-y-1 text-xs'>
      {entries.slice(0, 8).map(([k, v]) => (
        <div key={k} className='contents'>
          <dt className='text-muted'>{k.replace(/_/g, ' ')}</dt>
          <dd className='truncate font-mono'>{String(v)}</dd>
        </div>
      ))}
    </dl>
  )
}

function StorageSummary({ data }: { data: Usage }) {
  const list = Object.values(data).find(Array.isArray)
  if (!isRecordArray(list) || list.length === 0)
    return <SummaryKV data={data} />
  const filesystems = list.slice(0, 6).map((fs, i) => ({
    fs,
    label: toText(fs.mountpoint ?? fs.mount ?? fs.target ?? fs.device ?? i),
  }))
  return (
    <div className='space-y-2'>
      {filesystems.map(({ fs, label }) => (
        <Meter
          key={label}
          label={label}
          value={typeof fs.used_percent === 'number' ? fs.used_percent : null}
          sub={
            typeof fs.size_bytes === 'number'
              ? `${formatBytes(typeof fs.used_bytes === 'number' ? fs.used_bytes : undefined)} / ${formatBytes(fs.size_bytes)}`
              : undefined
          }
        />
      ))}
    </div>
  )
}
