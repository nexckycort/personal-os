import {
  useCapabilities,
  useInfo,
  usePermissions,
  useSession,
} from '../api/hooks'
import {
  Badge,
  ErrorNote,
  PageHeader,
  Panel,
  Spinner,
  StatusBadge,
} from '../components/ui'
import { relativeTime } from '../lib/format'
import { isRecord } from '../lib/guards'

export function SettingsPage() {
  const info = useInfo()
  const session = useSession()
  const caps = useCapabilities()
  const perms = usePermissions()
  const bySubject = new Map<string, { p: string; granted: boolean }[]>()
  for (const g of perms.data?.grants ?? []) {
    const l = bySubject.get(g.subject) ?? []
    l.push({ p: g.permission, granted: g.source === 'granted' })
    bySubject.set(g.subject, l)
  }
  const env = caps.data?.environment ?? {}
  // environment.tools maps tool name → found on PATH.
  const tools = Object.entries(isRecord(env.tools) ? env.tools : {})
    .map(([t, ok]): [string, boolean] => [t, ok === true])
    .sort(([a], [b]) => a.localeCompare(b))
  return (
    <div className='space-y-3'>
      <PageHeader
        title='Settings'
        subtitle='Read-only view. Change configuration in ~/.config/personal-os/config.toml and permissions with `pc permissions grant|revoke`.'
      />
      <div className='grid gap-3 lg:grid-cols-2'>
        <Panel title='Daemon'>
          {info.isLoading && <Spinner />}
          {info.error && <ErrorNote error={info.error} />}
          {info.data && (
            <dl className='grid grid-cols-[max-content_1fr] gap-x-3 gap-y-1 text-xs'>
              {(
                [
                  ['Version', `${info.data.version} ${info.data.commit}`],
                  ['Protocol', info.data.protocol],
                  ['Socket', info.data.socket],
                  ['Database', info.data.database],
                  ['Config', info.data.config],
                  ['Actions', info.data.actions],
                  ['Started', relativeTime(info.data.started_at)],
                  [
                    'This client',
                    `${info.data.client.id} (${info.data.client.kind})`,
                  ],
                ] as const
              ).map(([k, v]) => (
                <div key={k} className='contents'>
                  <dt className='text-muted'>{k}</dt>
                  <dd className='truncate font-mono'>{String(v)}</dd>
                </div>
              ))}
            </dl>
          )}
        </Panel>
        <Panel title='Session'>
          {session.data && (
            <dl className='grid grid-cols-[max-content_1fr] gap-x-3 gap-y-1 text-xs'>
              <dt className='text-muted'>Kind</dt>
              <dd className='font-mono'>{session.data.kind}</dd>
              <dt className='text-muted'>Session</dt>
              <dd className='font-mono'>{session.data.id}</dd>
              <dt className='text-muted'>Expires</dt>
              <dd className='font-mono'>
                {relativeTime(session.data.expires_at)}
              </dd>
            </dl>
          )}
          <p className='mt-2 text-[11px] text-muted'>
            Revoke sessions and paired devices with `pc auth sessions` / `pc
            auth revoke`.
          </p>
        </Panel>
        <Panel title='Environment'>
          <dl className='grid grid-cols-[max-content_1fr] gap-x-3 gap-y-1 text-xs'>
            {Object.entries(env)
              .filter(([, v]) => typeof v !== 'object')
              .map(([k, v]) => (
                <div key={k} className='contents'>
                  <dt className='text-muted'>{k}</dt>
                  <dd className='truncate font-mono'>{String(v)}</dd>
                </div>
              ))}
          </dl>
          <div className='mt-3 flex flex-wrap gap-1'>
            {tools.map(([t, ok]) => (
              <Badge key={t} t={ok ? 'ok' : 'muted'}>
                {t}
              </Badge>
            ))}
          </div>
        </Panel>
        <Panel title='Capabilities'>
          {caps.error && <ErrorNote error={caps.error} />}
          <ul className='space-y-1'>
            {(caps.data?.capabilities ?? []).map((c) => (
              <li key={c.id} className='flex items-center gap-2 text-xs'>
                <span className='w-28 font-mono'>{c.id}</span>
                <StatusBadge s={c.availability.status} />
                <span className='truncate text-muted'>
                  {c.availability.reason}
                </span>
              </li>
            ))}
          </ul>
        </Panel>
      </div>
      <Panel title='Permissions by client kind'>
        {perms.isLoading && <Spinner />}
        {perms.error && <ErrorNote error={perms.error} />}
        <div className='space-y-2'>
          {[...bySubject.entries()].map(([s, ps]) => (
            <div key={s}>
              <div className='mb-1 font-mono text-xs'>
                {s} <span className='text-muted'>({ps.length})</span>
              </div>
              <div className='flex flex-wrap gap-1'>
                {ps.map((p) => (
                  <Badge key={p.p} t={p.granted ? 'accent' : 'muted'}>
                    {p.p}
                  </Badge>
                ))}
              </div>
            </div>
          ))}
        </div>
      </Panel>
    </div>
  )
}
