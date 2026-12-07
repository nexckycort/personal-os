export function formatBytes(n: number | null | undefined, digits = 1): string {
  if (n == null || !Number.isFinite(n)) return '—'
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB']
  let v = Math.abs(n)
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${n < 0 ? '-' : ''}${i === 0 ? v.toFixed(0) : v.toFixed(digits)} ${units[i]}`
}

export function formatRate(bps: number | null | undefined): string {
  if (bps == null) return '—'
  return `${formatBytes(bps)}/s`
}

export function formatPercent(
  p: number | null | undefined,
  digits = 0
): string {
  if (p == null || !Number.isFinite(p)) return '—'
  return `${p.toFixed(digits)}%`
}

export function formatDuration(seconds: number | null | undefined): string {
  if (seconds == null || !Number.isFinite(seconds)) return '—'
  const s = Math.floor(seconds)
  const d = Math.floor(s / 86400)
  const h = Math.floor((s % 86400) / 3600)
  const m = Math.floor((s % 3600) / 60)
  if (d > 0) return `${d}d ${h}h ${m}m`
  if (h > 0) return `${h}h ${m}m`
  if (m > 0) return `${m}m`
  return `${s}s`
}

export function relativeTime(
  iso: string | Date | null | undefined,
  now: number = Date.now()
): string {
  if (!iso) return '—'
  const t = typeof iso === 'string' ? Date.parse(iso) : iso.getTime()
  if (Number.isNaN(t)) return '—'
  const diff = Math.round((now - t) / 1000)
  const abs = Math.abs(diff)
  const suffix = diff >= 0 ? 'ago' : 'from now'
  if (abs < 5) return 'just now'
  if (abs < 60) return `${abs}s ${suffix}`
  if (abs < 3600) return `${Math.floor(abs / 60)}m ${suffix}`
  if (abs < 86400) return `${Math.floor(abs / 3600)}h ${suffix}`
  return `${Math.floor(abs / 86400)}d ${suffix}`
}

/** Turns "audio.volume.set" or "cpu_percent" into a readable label. */
export function humanize(key: string): string {
  const s = key.replace(/[._]/g, ' ').trim()
  return s.charAt(0).toUpperCase() + s.slice(1)
}

/** Best-effort rendering of an arbitrary JSON scalar for tables. */
export function formatCell(key: string, v: unknown): string {
  if (v == null) return '—'
  if (typeof v === 'boolean') return v ? 'yes' : 'no'
  if (typeof v === 'number') {
    if (/bytes/.test(key)) return formatBytes(v)
    if (/percent/.test(key)) return formatPercent(v, 1)
    if (/per_sec|bps/.test(key)) return formatRate(v)
    return Number.isInteger(v) ? String(v) : v.toFixed(2)
  }
  if (typeof v === 'string') {
    if (
      /(_at|time)$/.test(key) &&
      !Number.isNaN(Date.parse(v)) &&
      v.includes('T')
    )
      return relativeTime(v)
    return v
  }
  if (Array.isArray(v))
    return v.every((x) => typeof x !== 'object')
      ? v.join(', ')
      : `${v.length} items`
  return JSON.stringify(v)
}
