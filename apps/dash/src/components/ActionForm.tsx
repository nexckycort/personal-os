import { useMemo, useState } from 'react'
import { useExecute } from '../api/hooks'
import type { Action } from '../api/types.gen'
import {
  buildInput,
  fieldsOf,
  parseSchema,
  type FormValues,
} from '../lib/schema'
import { DataView } from './DataView'
import { Badge, ErrorNote, statusTone } from './ui'

/** Form generated from an action's input JSON Schema; runs via the approval-aware executor. */
export function ActionForm({ action }: { action: Action }) {
  const fields = useMemo(
    () => fieldsOf(parseSchema(action.input_schema)),
    [action]
  )
  const [values, setValues] = useState<FormValues>({})
  const [errors, setErrors] = useState<Record<string, string>>({})
  const [result, setResult] = useState<{
    output?: unknown
    task?: string
    error?: unknown
  } | null>(null)
  const [busy, setBusy] = useState(false)
  const [dryRun, setDryRun] = useState(false)
  const run = useExecute()
  const disabled =
    !action.allowed || action.availability.status === 'unavailable'

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    const { input, errors: fieldErrors } = buildInput(fields, values)
    setErrors(fieldErrors)
    if (Object.keys(fieldErrors).length) return
    setBusy(true)
    setResult(null)
    try {
      const r = await run(action.id, input, { dryRun })
      setResult(r.task_id ? { task: r.task_id } : { output: r.output })
    } catch (err) {
      setResult({ error: err })
    } finally {
      setBusy(false)
    }
  }

  return (
    <form onSubmit={submit} className='space-y-3'>
      <div className='flex flex-wrap items-center gap-1.5'>
        <Badge t={statusTone(action.risk)}>{action.risk}</Badge>
        <Badge t={statusTone(action.availability.status)}>
          {action.availability.status}
        </Badge>
        {action.requires_confirmation && <Badge t='warn'>confirmation</Badge>}
        {action.privileged && <Badge t='warn'>privileged</Badge>}
        {!action.allowed && <Badge t='bad'>not allowed for this session</Badge>}
        <span className='font-mono text-[11px] text-muted'>
          {(action.permissions ?? []).join(', ')}
        </span>
      </div>
      {action.availability.reason && (
        <p className='text-xs text-muted'>{action.availability.reason}</p>
      )}
      {fields.length === 0 && (
        <p className='text-xs text-muted'>This action takes no input.</p>
      )}
      {fields.map((f) => {
        const id = `f-${action.id}-${f.name}`
        return (
          <div key={f.name}>
            <label htmlFor={id} className='mb-0.5 block text-xs'>
              <span className='font-mono'>{f.name}</span>
              {f.required && <span className='text-bad'> *</span>}
              <span className='ml-1 text-muted'>{f.kind}</span>
            </label>
            {f.kind === 'boolean' ? (
              <input
                id={id}
                type='checkbox'
                checked={values[f.name] === true}
                onChange={(e) =>
                  setValues({ ...values, [f.name]: e.target.checked })
                }
              />
            ) : f.enum ? (
              <select
                id={id}
                className='input'
                value={String(values[f.name] ?? '')}
                onChange={(e) =>
                  setValues({ ...values, [f.name]: e.target.value })
                }
              >
                <option value=''>—</option>
                {f.enum.map((o) => (
                  <option key={o}>{o}</option>
                ))}
              </select>
            ) : f.kind === 'json' ? (
              <textarea
                id={id}
                rows={3}
                className='input font-mono'
                value={String(values[f.name] ?? '')}
                onChange={(e) =>
                  setValues({ ...values, [f.name]: e.target.value })
                }
              />
            ) : (
              <input
                id={id}
                className='input'
                inputMode={f.kind === 'string' ? 'text' : 'decimal'}
                value={String(values[f.name] ?? '')}
                onChange={(e) =>
                  setValues({ ...values, [f.name]: e.target.value })
                }
                aria-invalid={!!errors[f.name]}
              />
            )}
            {f.description && (
              <p className='mt-0.5 text-[11px] text-muted'>{f.description}</p>
            )}
            {errors[f.name] && (
              <p className='mt-0.5 text-[11px] text-bad'>{errors[f.name]}</p>
            )}
          </div>
        )
      })}
      <div className='flex items-center gap-3'>
        <button
          type='submit'
          className={
            action.risk === 'dangerous' ? 'btn btn-danger' : 'btn btn-primary'
          }
          disabled={disabled || busy}
        >
          {busy ? 'Running…' : 'Run'}
        </button>
        {action.dry_run && (
          <label className='flex items-center gap-1 text-xs text-muted'>
            <input
              type='checkbox'
              checked={dryRun}
              onChange={(e) => setDryRun(e.target.checked)}
            />{' '}
            dry-run
          </label>
        )}
      </div>
      {result?.error != null && <ErrorNote error={result.error} />}
      {result?.task && (
        <p className='text-xs'>
          Started task <span className='font-mono'>{result.task}</span> (see
          Activity).
        </p>
      )}
      {result && 'output' in result && result.output !== undefined && (
        <div className='rounded-md border border-line bg-bg p-2'>
          <DataView data={result.output} />
        </div>
      )}
    </form>
  )
}
