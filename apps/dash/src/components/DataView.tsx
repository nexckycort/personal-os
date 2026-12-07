import { useMemo, useState } from 'react'
import { formatCell, humanize } from '../lib/format'
import { isObject, isRecord, toText } from '../lib/guards'
import { Empty } from './ui'

type Row = Record<string, unknown>

function isRowArray(v: unknown): v is Row[] {
  return Array.isArray(v) && v.length > 0 && v.every(isRecord)
}

/** Finds the main list inside an action output (e.g. {processes:[...]}). */
export function findRows(v: unknown): { key: string; rows: Row[] } | null {
  if (isRowArray(v)) return { key: '', rows: v }
  if (isRecord(v)) {
    for (const [k, x] of Object.entries(v))
      if (isRowArray(x)) return { key: k, rows: x }
    for (const [k, x] of Object.entries(v))
      if (Array.isArray(x) && x.length === 0) return { key: k, rows: [] }
  }
  return null
}

/** Reads a column of any row object (typed rows have no index signature). */
function cell(r: object, key: string): unknown {
  return Reflect.get(r, key)
}

function isNumericColumn(rows: object[], key: string): boolean {
  const first = rows.at(0)
  return first !== undefined && typeof cell(first, key) === 'number'
}

export function Table<R extends object>({
  rows,
  columns,
  rowKey,
  renderActions,
  initialSort,
  searchable = true,
}: {
  rows: R[]
  columns?: string[]
  rowKey?: (r: R, i: number) => string
  renderActions?: (r: R) => React.ReactNode
  initialSort?: { key: string; desc: boolean }
  searchable?: boolean
}) {
  const cols = useMemo(() => {
    if (columns) return columns
    const set = new Set<string>()
    for (const r of rows.slice(0, 50))
      for (const [k, v] of Object.entries(r))
        if (v === null || typeof v !== 'object' || Array.isArray(v)) set.add(k)
    return [...set].slice(0, 8)
  }, [rows, columns])
  const [q, setQ] = useState('')
  const [sort, setSort] = useState(initialSort ?? null)
  const view = useMemo(() => {
    const needle = q.trim().toLowerCase()
    let out = needle
      ? rows.filter((r) =>
          cols.some((c) => toText(cell(r, c)).toLowerCase().includes(needle))
        )
      : rows
    if (sort) {
      out = [...out].sort((a, b) => {
        const x = cell(a, sort.key)
        const y = cell(b, sort.key)
        const c =
          typeof x === 'number' && typeof y === 'number'
            ? x - y
            : toText(x).localeCompare(toText(y))
        return sort.desc ? -c : c
      })
    }
    return out
  }, [rows, q, sort, cols])
  if (rows.length === 0) return <Empty>No entries</Empty>
  return (
    <div className='min-w-0'>
      {searchable && (
        <input
          className='input mb-2 max-w-xs'
          placeholder='Filter…'
          aria-label='Filter rows'
          value={q}
          onChange={(e) => setQ(e.target.value)}
        />
      )}
      <div className='overflow-x-auto'>
        <table className='w-full border-collapse text-xs'>
          <thead>
            <tr className='border-b border-line text-left text-[11px] uppercase tracking-wider text-muted'>
              {cols.map((c) => (
                <th
                  key={c}
                  className='whitespace-nowrap px-2 py-1.5 font-medium'
                >
                  <button
                    className='hover:text-fg'
                    onClick={() =>
                      setSort((s) => ({
                        key: c,
                        desc: s?.key === c ? !s.desc : isNumericColumn(rows, c),
                      }))
                    }
                    aria-sort={
                      sort?.key === c
                        ? sort.desc
                          ? 'descending'
                          : 'ascending'
                        : 'none'
                    }
                  >
                    {humanize(c)}
                    {sort?.key === c ? (sort.desc ? ' ↓' : ' ↑') : ''}
                  </button>
                </th>
              ))}
              {renderActions && <th className='px-2 py-1.5' />}
            </tr>
          </thead>
          <tbody>
            {view.map((r, i) => (
              <tr
                key={rowKey ? rowKey(r, i) : i}
                className='border-b border-line/60 hover:bg-panel-2'
              >
                {cols.map((c) => (
                  <td
                    key={c}
                    className='tabular max-w-[28ch] truncate whitespace-nowrap px-2 py-1 font-mono'
                    title={toText(cell(r, c))}
                  >
                    {formatCell(c, cell(r, c))}
                  </td>
                ))}
                {renderActions && (
                  <td className='whitespace-nowrap px-2 py-1 text-right'>
                    {renderActions(r)}
                  </td>
                )}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <div className='mt-1 text-[11px] text-muted'>
        {view.length} of {rows.length}
      </div>
    </div>
  )
}

/** Generic renderer for any action output. */
export function DataView({ data }: { data: unknown }) {
  if (data == null) return <Empty>No output</Empty>
  const found = findRows(data)
  if (found) return <Table rows={found.rows} />
  if (!isObject(data))
    return <pre className='font-mono text-xs'>{toText(data)}</pre>
  const entries = Object.entries(data)
  const scalars = entries.filter(
    ([, v]) =>
      v === null ||
      typeof v !== 'object' ||
      (Array.isArray(v) && v.every((x) => typeof x !== 'object'))
  )
  const nested = entries.filter(
    ([, v]) =>
      !(
        v === null ||
        typeof v !== 'object' ||
        (Array.isArray(v) && v.every((x) => typeof x !== 'object'))
      )
  )
  return (
    <div className='space-y-3'>
      {scalars.length > 0 && (
        <dl className='grid grid-cols-[minmax(8rem,max-content)_1fr] gap-x-4 gap-y-1 text-xs'>
          {scalars.map(([k, v]) => (
            <div key={k} className='contents'>
              <dt className='text-muted'>{humanize(k)}</dt>
              <dd className='tabular truncate font-mono'>{formatCell(k, v)}</dd>
            </div>
          ))}
        </dl>
      )}
      {nested.map(([k, v]) => (
        <details key={k} open={nested.length <= 3}>
          <summary className='cursor-pointer text-[11px] uppercase tracking-wider text-muted'>
            {humanize(k)}
          </summary>
          <div className='mt-1 border-l border-line pl-3'>
            <DataView data={v} />
          </div>
        </details>
      ))}
    </div>
  )
}
