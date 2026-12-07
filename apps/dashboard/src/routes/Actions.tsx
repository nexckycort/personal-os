import { useNavigate, useSearch } from '@tanstack/react-router'
import { useMemo, useState } from 'react'
import { useActions } from '../api/hooks'
import { ActionForm } from '../components/ActionForm'
import {
  Badge,
  ErrorNote,
  PageHeader,
  Panel,
  Spinner,
  statusTone,
} from '../components/ui'

export function ActionsPage() {
  const { data, isLoading, error } = useActions()
  const search = useSearch({ strict: false }) as { id?: string }
  const navigate = useNavigate()
  const [q, setQ] = useState('')
  const list = useMemo(() => {
    const n = q.toLowerCase()
    return (data ?? []).filter(
      (a) => !n || a.id.includes(n) || a.description.toLowerCase().includes(n)
    )
  }, [data, q])
  const selected = data?.find((a) => a.id === search.id)

  return (
    <div>
      <PageHeader
        title='Actions'
        subtitle="Every capability registered in the daemon. Forms are generated from each action's input schema."
      />
      <div className='grid gap-3 lg:grid-cols-[minmax(16rem,22rem)_1fr]'>
        <Panel title={`${data?.length ?? 0} actions`}>
          <input
            className='input mb-2'
            placeholder='Search…'
            aria-label='Search actions'
            value={q}
            onChange={(e) => setQ(e.target.value)}
          />
          {isLoading && <Spinner />}
          {error && <ErrorNote error={error} />}
          <ul className='max-h-[65vh] overflow-y-auto'>
            {list.map((a) => (
              <li key={a.id}>
                <button
                  className={`flex w-full items-center gap-2 rounded px-2 py-1 text-left text-xs hover:bg-panel-2 ${a.id === search.id ? 'bg-panel-2' : ''} ${a.availability.status === 'unavailable' || !a.allowed ? 'opacity-50' : ''}`}
                  onClick={() =>
                    navigate({ to: '/actions', search: { id: a.id } })
                  }
                >
                  <span className='flex-1 truncate font-mono'>{a.id}</span>
                  {a.risk !== 'read' && (
                    <Badge t={statusTone(a.risk)}>{a.risk}</Badge>
                  )}
                </button>
              </li>
            ))}
          </ul>
        </Panel>
        <Panel title={selected ? selected.name : 'Select an action'}>
          {selected ? (
            <div>
              <p className='mb-3 text-xs text-muted'>
                <span className='font-mono text-fg'>{selected.id}</span> —{' '}
                {selected.description}
              </p>
              <ActionForm key={selected.id} action={selected} />
            </div>
          ) : (
            <p className='text-xs text-muted'>
              Pick an action from the list or press Ctrl+K.
            </p>
          )}
        </Panel>
      </div>
    </div>
  )
}
