import { useState } from 'react'
import {
  useApprovals,
  useAudit,
  useCancelTask,
  useResolveApproval,
  useTasks,
} from '../api/hooks'
import { Table } from '../components/DataView'
import {
  Badge,
  Empty,
  ErrorNote,
  PageHeader,
  Panel,
  Spinner,
  StatusBadge,
  statusTone,
} from '../components/ui'
import { relativeTime } from '../lib/format'

export function ActivityPage() {
  const pending = useApprovals(true)
  const resolve = useResolveApproval()
  const tasks = useTasks()
  const cancel = useCancelTask()
  const [filter, setFilter] = useState({ action: '', status: '' })
  const q = new URLSearchParams({
    limit: '100',
    ...(filter.action && { action: filter.action }),
    ...(filter.status && { status: filter.status }),
  }).toString()
  const audit = useAudit(q)

  return (
    <div className='space-y-3'>
      <PageHeader
        title='Activity'
        subtitle='Approvals, tasks and the audit log'
      />
      <Panel title={`Pending approvals (${pending.data?.length ?? 0})`}>
        {pending.isLoading && <Spinner />}
        {pending.error && <ErrorNote error={pending.error} />}
        {resolve.error && <ErrorNote error={resolve.error} />}
        {pending.data?.length === 0 && <Empty>No pending approvals</Empty>}
        <ul className='divide-y divide-line'>
          {pending.data?.map((a) => (
            <li
              key={a.id}
              className='flex flex-wrap items-center gap-2 py-2 text-xs'
            >
              <Badge t={statusTone(a.risk)}>{a.risk}</Badge>
              <span className='font-mono'>{a.action_id}</span>
              <span className='text-fg'>{a.summary}</span>
              <span className='text-muted'>
                by {a.requested_by} · expires {relativeTime(a.expires_at)}
              </span>
              <span className='ml-auto flex gap-1'>
                <button
                  className='btn btn-primary'
                  disabled={resolve.isPending}
                  onClick={() => resolve.mutate({ id: a.id, approve: true })}
                >
                  Approve
                </button>
                <button
                  className='btn'
                  disabled={resolve.isPending}
                  onClick={() => resolve.mutate({ id: a.id, approve: false })}
                >
                  Reject
                </button>
              </span>
            </li>
          ))}
        </ul>
      </Panel>

      <Panel title='Tasks'>
        {tasks.isLoading && <Spinner />}
        {tasks.error && <ErrorNote error={tasks.error} />}
        {(tasks.data?.tasks ?? []).length === 0 && <Empty>No tasks</Empty>}
        <ul className='divide-y divide-line'>
          {(tasks.data?.tasks ?? []).map((t) => (
            <li
              key={t.id}
              className='flex flex-wrap items-center gap-2 py-1.5 text-xs'
            >
              <StatusBadge s={t.status} />
              <span className='font-mono'>{t.action_id}</span>
              {t.progress != null && (
                <span className='tabular font-mono text-muted'>
                  {Math.round(t.progress * 100)}%
                </span>
              )}
              {t.message && <span className='text-muted'>{t.message}</span>}
              {t.error && <span className='text-bad'>{t.error.message}</span>}
              <span className='ml-auto text-muted'>
                {relativeTime(t.created_at)}
              </span>
              {t.status === 'running' && (
                <button className='btn' onClick={() => cancel.mutate(t.id)}>
                  Cancel
                </button>
              )}
            </li>
          ))}
        </ul>
      </Panel>

      <Panel
        title='Audit log'
        actions={
          <span className='flex gap-1'>
            <input
              className='input w-40'
              placeholder='action id'
              aria-label='Filter by action'
              value={filter.action}
              onChange={(e) =>
                setFilter({ ...filter, action: e.target.value.trim() })
              }
            />
            <select
              className='input w-28'
              aria-label='Filter by status'
              value={filter.status}
              onChange={(e) => setFilter({ ...filter, status: e.target.value })}
            >
              <option value=''>any status</option>
              <option>completed</option>
              <option>failed</option>
              <option>approval_required</option>
            </select>
          </span>
        }
      >
        {audit.isLoading && <Spinner />}
        {audit.error && <ErrorNote error={audit.error} />}
        {audit.data && (
          <Table
            rows={audit.data.entries ?? []}
            columns={[
              'time',
              'action_id',
              'client_id',
              'status',
              'error_code',
              'duration_ms',
            ]}
            rowKey={(r) => String(r.id)}
            searchable={false}
          />
        )}
      </Panel>
    </div>
  )
}
