import { isObject, isRecord } from '../lib/guards'
import type { ApiError as WireError } from './types.gen'

/** Error raised for any non-2xx API response. */
export class ApiError extends Error {
  readonly code: string
  readonly status: number
  readonly details: Record<string, unknown> | undefined
  constructor(status: number, err: WireError) {
    super(err.message)
    this.code = err.code
    this.status = status
    this.details = err.details
  }
}

// The CSRF token lives only in memory (never localStorage). It is obtained
// from GET /api/session after the cookie-based login.
let csrfToken = ''
export function setCSRFToken(t: string) {
  csrfToken = t
}

export async function api<T>(
  path: string,
  init: { method?: string; body?: unknown; signal?: AbortSignal } = {}
): Promise<T> {
  const method = init.method ?? 'GET'
  const headers: Record<string, string> = { Accept: 'application/json' }
  if (method !== 'GET') headers['X-CSRF-Token'] = csrfToken
  if (init.body !== undefined) headers['Content-Type'] = 'application/json'
  let res: Response
  try {
    res = await fetch(path, {
      method,
      headers,
      credentials: 'same-origin',
      body: init.body === undefined ? undefined : JSON.stringify(init.body),
      signal: init.signal,
    })
  } catch (e) {
    if (e instanceof DOMException && e.name === 'AbortError') throw e
    throw new ApiError(0, {
      code: 'NETWORK',
      message: 'Dashboard server unreachable',
    })
  }
  // 204 has no body; it decodes as null.
  const text = res.status === 204 ? '' : await res.text()
  let data: T
  try {
    data = JSON.parse(text || 'null')
  } catch {
    throw new ApiError(res.status, {
      code: 'BAD_RESPONSE',
      message: `Unexpected response (${res.status})`,
    })
  }
  if (!res.ok) {
    // Execute returns an ExecuteResponse even on failure; let callers see it.
    if (isObject(data) && 'execution_id' in data) return data
    throw new ApiError(
      res.status,
      wireError(data) ?? { code: 'HTTP_' + res.status, message: res.statusText }
    )
  }
  return data
}

/** Extracts the {error:{code,message}} envelope of a failed response. */
function wireError(v: unknown): WireError | undefined {
  if (!isObject(v) || !('error' in v)) return undefined
  const e = v.error
  if (!isObject(e) || !('code' in e) || !('message' in e)) return undefined
  const { code, message } = e
  if (typeof code !== 'string' || typeof message !== 'string') return undefined
  const details = 'details' in e && isRecord(e.details) ? e.details : undefined
  return { code, message, details }
}
