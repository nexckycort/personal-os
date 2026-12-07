import { useMemo, useState } from "react";
import { formatCell, humanize } from "../lib/format";
import { Empty } from "./ui";

type Row = Record<string, unknown>;

function isRowArray(v: unknown): v is Row[] {
  return Array.isArray(v) && v.length > 0 && v.every((x) => x && typeof x === "object" && !Array.isArray(x));
}

/** Finds the main list inside an action output (e.g. {processes:[...]}). */
export function findRows(v: unknown): { key: string; rows: Row[] } | null {
  if (isRowArray(v)) return { key: "", rows: v };
  if (v && typeof v === "object") {
    for (const [k, x] of Object.entries(v as Row)) if (isRowArray(x)) return { key: k, rows: x };
    for (const [k, x] of Object.entries(v as Row)) if (Array.isArray(x) && x.length === 0) return { key: k, rows: [] };
  }
  return null;
}

export function Table({
  rows,
  columns,
  rowKey,
  actions,
  initialSort,
  searchable = true,
}: {
  rows: Row[];
  columns?: string[];
  rowKey?: (r: Row, i: number) => string;
  actions?: (r: Row) => React.ReactNode;
  initialSort?: { key: string; desc: boolean };
  searchable?: boolean;
}) {
  const cols = useMemo(() => {
    if (columns) return columns;
    const set = new Set<string>();
    for (const r of rows.slice(0, 50)) for (const [k, v] of Object.entries(r)) if (v === null || typeof v !== "object" || Array.isArray(v)) set.add(k);
    return [...set].slice(0, 8);
  }, [rows, columns]);
  const [q, setQ] = useState("");
  const [sort, setSort] = useState(initialSort ?? null);
  const view = useMemo(() => {
    const needle = q.trim().toLowerCase();
    let out = needle ? rows.filter((r) => cols.some((c) => String(r[c] ?? "").toLowerCase().includes(needle))) : rows;
    if (sort) {
      out = [...out].sort((a, b) => {
        const x = a[sort.key];
        const y = b[sort.key];
        const c = typeof x === "number" && typeof y === "number" ? x - y : String(x ?? "").localeCompare(String(y ?? ""));
        return sort.desc ? -c : c;
      });
    }
    return out;
  }, [rows, q, sort, cols]);
  if (rows.length === 0) return <Empty>No entries</Empty>;
  return (
    <div className="min-w-0">
      {searchable && (
        <input className="input mb-2 max-w-xs" placeholder="Filter…" aria-label="Filter rows" value={q} onChange={(e) => setQ(e.target.value)} />
      )}
      <div className="overflow-x-auto">
        <table className="w-full border-collapse text-xs">
          <thead>
            <tr className="border-b border-line text-left text-[11px] uppercase tracking-wider text-muted">
              {cols.map((c) => (
                <th key={c} className="whitespace-nowrap px-2 py-1.5 font-medium">
                  <button
                    className="hover:text-fg"
                    onClick={() => setSort((s) => ({ key: c, desc: s?.key === c ? !s.desc : typeof rows[0]?.[c] === "number" }))}
                    aria-sort={sort?.key === c ? (sort.desc ? "descending" : "ascending") : "none"}
                  >
                    {humanize(c)}
                    {sort?.key === c ? (sort.desc ? " ↓" : " ↑") : ""}
                  </button>
                </th>
              ))}
              {actions && <th className="px-2 py-1.5" />}
            </tr>
          </thead>
          <tbody>
            {view.map((r, i) => (
              <tr key={rowKey ? rowKey(r, i) : i} className="border-b border-line/60 hover:bg-panel-2">
                {cols.map((c) => (
                  <td key={c} className="tabular max-w-[28ch] truncate whitespace-nowrap px-2 py-1 font-mono" title={String(r[c] ?? "")}>
                    {formatCell(c, r[c])}
                  </td>
                ))}
                {actions && <td className="whitespace-nowrap px-2 py-1 text-right">{actions(r)}</td>}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <div className="mt-1 text-[11px] text-muted">
        {view.length} of {rows.length}
      </div>
    </div>
  );
}

/** Generic renderer for any action output. */
export function DataView({ data }: { data: unknown }) {
  if (data == null) return <Empty>No output</Empty>;
  const found = findRows(data);
  if (found) return <Table rows={found.rows} />;
  if (typeof data !== "object") return <pre className="font-mono text-xs">{String(data)}</pre>;
  const entries = Object.entries(data as Row);
  const scalars = entries.filter(([, v]) => v === null || typeof v !== "object" || (Array.isArray(v) && v.every((x) => typeof x !== "object")));
  const nested = entries.filter(([, v]) => !(v === null || typeof v !== "object" || (Array.isArray(v) && v.every((x) => typeof x !== "object"))));
  return (
    <div className="space-y-3">
      {scalars.length > 0 && (
        <dl className="grid grid-cols-[minmax(8rem,max-content)_1fr] gap-x-4 gap-y-1 text-xs">
          {scalars.map(([k, v]) => (
            <div key={k} className="contents">
              <dt className="text-muted">{humanize(k)}</dt>
              <dd className="tabular truncate font-mono">{formatCell(k, v)}</dd>
            </div>
          ))}
        </dl>
      )}
      {nested.map(([k, v]) => (
        <details key={k} open={nested.length <= 3}>
          <summary className="cursor-pointer text-[11px] uppercase tracking-wider text-muted">{humanize(k)}</summary>
          <div className="mt-1 border-l border-line pl-3">
            <DataView data={v} />
          </div>
        </details>
      ))}
    </div>
  );
}
