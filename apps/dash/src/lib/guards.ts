/** Runtime type guards for untyped API payloads. */

export function isObject(v: unknown): v is object {
  return typeof v === 'object' && v !== null
}

/** A plain JSON object (not null, not an array). */
export function isRecord(v: unknown): v is Record<string, unknown> {
  return isObject(v) && !Array.isArray(v)
}

export function isRecordArray(v: unknown): v is Record<string, unknown>[] {
  return Array.isArray(v) && v.every(isRecord)
}

export function isStringArray(v: unknown): v is string[] {
  return Array.isArray(v) && v.every((x) => typeof x === 'string')
}

/** Renders any JSON value as text without "[object Object]". */
export function toText(v: unknown): string {
  if (v == null) return ''
  if (typeof v === 'string') return v
  if (typeof v === 'number' || typeof v === 'boolean' || typeof v === 'bigint')
    return String(v)
  return JSON.stringify(v) ?? ''
}
