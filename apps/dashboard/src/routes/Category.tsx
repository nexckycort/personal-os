import { useRouterState } from '@tanstack/react-router'
import { useActionQuery, useActions } from '../api/hooks'
import { ActionForm } from '../components/ActionForm'
import { DataView } from '../components/DataView'
import {
  Badge,
  Empty,
  ErrorNote,
  PageHeader,
  Panel,
  Spinner,
  statusTone,
} from '../components/ui'
import { isRecord } from '../lib/guards'
import { sections } from '../lib/sections'

function Primary({ id }: { id: string }) {
  const q = useActionQuery<unknown>(id)
  if (!q.action) return null
  return (
    <Panel
      title={q.action.name}
      actions={
        <button
          className='btn'
          onClick={() => q.refetch()}
          disabled={!q.usable}
        >
          Refresh
        </button>
      }
    >
      {q.isLoading && <Spinner />}
      {q.error && <ErrorNote error={q.error} />}
      {!q.usable && (
        <p className='text-xs text-muted'>
          Unavailable
          {q.action.availability.reason
            ? `: ${q.action.availability.reason}`
            : ''}
        </p>
      )}
      {q.data !== undefined && <DataView data={q.data} />}
    </Panel>
  )
}

/** Generic, action-driven page for a dashboard section. */
export function CategoryPage() {
  const path = useRouterState({ select: (s) => s.location.pathname })
  const section = sections.find((s) => s.path === path)
  const { data, isLoading, error } = useActions()
  if (!section) return null
  const acts = (data ?? []).filter((a) =>
    section.categories?.includes(a.category)
  )
  const primary = (section.primary ?? []).filter((id) => {
    const a = acts.find((x) => x.id === id)
    if (!a || a.risk !== 'read') return false
    return !hasRequiredInput(a.input_schema)
  })
  return (
    <div className='space-y-3'>
      <PageHeader
        title={section.title}
        subtitle={section.categories?.join(' · ')}
      />
      {isLoading && <Spinner />}
      {error && <ErrorNote error={error} />}
      {data && acts.length === 0 && (
        <Panel>
          <Empty>
            No {section.title.toLowerCase()} actions are registered in this
            daemon build.
          </Empty>
        </Panel>
      )}
      <div className='grid gap-3 lg:grid-cols-2'>
        {primary.map((id) => (
          <Primary key={id} id={id} />
        ))}
      </div>
      {acts.length > 0 && (
        <Panel title='Actions'>
          <div className='divide-y divide-line'>
            {acts.map((a) => (
              <details key={a.id} className='py-2'>
                <summary className='flex cursor-pointer items-center gap-2 text-xs'>
                  <span className='font-mono'>{a.id}</span>
                  <span className='truncate text-muted'>{a.description}</span>
                  <span className='ml-auto flex gap-1'>
                    {a.risk !== 'read' && (
                      <Badge t={statusTone(a.risk)}>{a.risk}</Badge>
                    )}
                    {a.availability.status !== 'available' && (
                      <Badge t={statusTone(a.availability.status)}>
                        {a.availability.status}
                      </Badge>
                    )}
                  </span>
                </summary>
                <div className='mt-2 pl-2'>
                  <ActionForm action={a} />
                </div>
              </details>
            ))}
          </div>
        </Panel>
      )}
    </div>
  )
}

/** True when the action's input schema lists required properties. */
function hasRequiredInput(schema: unknown): boolean {
  return (
    isRecord(schema) &&
    Array.isArray(schema.required) &&
    schema.required.length > 0
  )
}
