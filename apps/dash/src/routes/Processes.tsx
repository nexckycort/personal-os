import { useState } from 'react'
import {
  useActionQuery,
  useExecute,
  useActionInfo,
  isUsable,
} from '../api/hooks'
import { Table } from '../components/DataView'
import {
  ErrorNote,
  PageHeader,
  Panel,
  Spinner,
  Unavailable,
} from '../components/ui'

interface Proc {
  pid: number
  name: string
  user: string
  cpu_percent: number
  mem_percent: number
  rss_bytes: number
  state: string
  start_ticks: number
  [k: string]: unknown
}

export function Processes() {
  const [limit, setLimit] = useState(200)
  const q = useActionQuery<{ total: number; processes: Proc[] }>(
    'processes.list',
    { limit, sort: 'cpu' },
    { refetchInterval: 5_000 }
  )
  const term = useActionInfo('processes.terminate').action
  const run = useExecute()
  const [err, setErr] = useState<unknown>(null)
  const [inspect, setInspect] = useState<number | null>(null)
  const detail = useActionQuery<Record<string, unknown>>(
    'processes.inspect',
    { pid: inspect ?? 1 },
    { enabled: inspect != null }
  )

  const terminate = async (p: Proc, signal: 'TERM' | 'KILL') => {
    setErr(null)
    try {
      // The daemon requests approval; the confirmation dialog appears then.
      await run('processes.terminate', {
        pid: p.pid,
        start_ticks: p.start_ticks,
        signal,
      })
      void q.refetch()
    } catch (e) {
      setErr(e)
    }
  }

  return (
    <div>
      <PageHeader
        title='Processes'
        subtitle={
          q.data ? `${q.data.total} processes · refreshed every 5s` : undefined
        }
        actions={
          <select
            className='input w-auto'
            value={limit}
            onChange={(e) => setLimit(Number(e.target.value))}
            aria-label='Rows'
          >
            {[50, 200, 1000].map((n) => (
              <option key={n} value={n}>
                top {n}
              </option>
            ))}
          </select>
        }
      />
      {err != null && (
        <div className='mb-2'>
          <ErrorNote error={err} />
        </div>
      )}
      <Panel>
        {q.isLoading && <Spinner />}
        {q.error && <ErrorNote error={q.error} />}
        {!q.usable && !q.isLoading && (
          <Unavailable
            id='processes.list'
            reason={q.action?.availability.reason}
          />
        )}
        {q.data && (
          <Table
            rows={q.data.processes}
            columns={[
              'pid',
              'name',
              'user',
              'state',
              'cpu_percent',
              'mem_percent',
              'rss_bytes',
              'threads',
            ]}
            rowKey={(r) => String(r.pid)}
            initialSort={{ key: 'cpu_percent', desc: true }}
            renderActions={(r) => (
              <span className='inline-flex gap-1'>
                <button className='btn' onClick={() => setInspect(r.pid)}>
                  Inspect
                </button>
                {isUsable(term) && (
                  <>
                    <button
                      className='btn btn-danger'
                      onClick={() => void terminate(r, 'TERM')}
                      title='Send SIGTERM'
                    >
                      End
                    </button>
                    <button
                      className='btn btn-danger'
                      onClick={() => void terminate(r, 'KILL')}
                      title='Send SIGKILL'
                    >
                      Kill
                    </button>
                  </>
                )}
              </span>
            )}
          />
        )}
      </Panel>
      {inspect != null && (
        <Panel
          className='mt-3'
          title={`Process ${inspect}`}
          actions={
            <button className='btn' onClick={() => setInspect(null)}>
              Close
            </button>
          }
        >
          {detail.isLoading && <Spinner />}
          {detail.error && <ErrorNote error={detail.error} />}
          {detail.data && (
            <pre className='max-h-80 overflow-auto font-mono text-[11px]'>
              {JSON.stringify(detail.data, null, 2)}
            </pre>
          )}
        </Panel>
      )}
    </div>
  )
}
