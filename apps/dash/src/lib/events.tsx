import { useQueryClient } from '@tanstack/react-query'
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react'
import type { Event as PcEvent } from '../api/types.gen'
import { isRecord } from './guards'

export type ConnectionState = 'connecting' | 'open' | 'closed'

interface EventsCtx {
  state: ConnectionState
  lastEventAt: number | null
  subscribe: (prefix: string, fn: (e: PcEvent) => void) => () => void
}

function isPcEvent(v: unknown): v is PcEvent {
  return (
    isRecord(v) &&
    typeof v.id === 'string' &&
    typeof v.type === 'string' &&
    typeof v.time === 'string'
  )
}

// Named events (the server sets "event: <type>").
const eventTypes = [
  'system.metrics.updated',
  'system.health.changed',
  'action.started',
  'action.completed',
  'action.failed',
  'task.started',
  'task.progress',
  'task.completed',
  'task.failed',
  'task.cancelled',
  'task.interrupted',
  'approval.requested',
  'approval.resolved',
  'audio.volume.changed',
  'audio.device.changed',
  'network.connected',
  'network.disconnected',
  'workspace.started',
  'workspace.stopped',
  'automation.started',
  'automation.completed',
  'automation.failed',
]

const Ctx = createContext<EventsCtx>({
  state: 'closed',
  lastEventAt: null,
  subscribe: () => () => {},
})

/**
 * One EventSource for the whole app (cookie-authenticated, same origin).
 * EventSource reconnects automatically; we expose the connection state so
 * views can mark data as stale. Known events invalidate cached queries, so
 * the UI refreshes on change instead of polling.
 */
export function EventsProvider({
  children,
  enabled,
}: {
  children: ReactNode
  enabled: boolean
}) {
  const qc = useQueryClient()
  // Only event callbacks update the socket state; while disabled the
  // connection is reported as closed.
  const [socketState, setSocketState] = useState<ConnectionState>('connecting')
  const state: ConnectionState = enabled ? socketState : 'closed'
  const [lastEventAt, setLast] = useState<number | null>(null)
  const subs = useRef(
    new Map<number, { prefix: string; fn: (e: PcEvent) => void }>()
  )
  const nextId = useRef(0)

  useEffect(() => {
    if (!enabled) return undefined
    const es = new EventSource('/api/events')
    const onMessage = (m: Event) => {
      if (!(m instanceof MessageEvent) || typeof m.data !== 'string') return
      let ev: unknown
      try {
        ev = JSON.parse(m.data)
      } catch {
        return
      }
      if (!isPcEvent(ev)) return
      setLast(Date.now())
      const t = ev.type
      if (t.startsWith('approval.'))
        void qc.invalidateQueries({ queryKey: ['approvals'] })
      if (t.startsWith('task.'))
        void qc.invalidateQueries({ queryKey: ['tasks'] })
      if (t.startsWith('action.'))
        void qc.invalidateQueries({ queryKey: ['audit'] })
      if (t.startsWith('audio.'))
        void qc.invalidateQueries({
          predicate: (q) =>
            q.queryKey[0] === 'action' &&
            String(q.queryKey[1]).startsWith('audio.'),
        })
      for (const s of subs.current.values())
        if (t === s.prefix || t.startsWith(s.prefix)) s.fn(ev)
    }
    es.addEventListener('open', () => setSocketState('open'))
    es.addEventListener('error', () =>
      setSocketState(
        es.readyState === EventSource.CLOSED ? 'closed' : 'connecting'
      )
    )
    es.addEventListener('message', onMessage)
    for (const t of eventTypes) es.addEventListener(t, onMessage)
    return () => {
      es.close()
      // Next connection starts as "connecting".
      setSocketState('connecting')
    }
  }, [enabled, qc])

  const subscribe = useCallback((prefix: string, fn: (e: PcEvent) => void) => {
    const id = nextId.current++
    subs.current.set(id, { prefix, fn })
    return () => {
      subs.current.delete(id)
    }
  }, [])

  const value = useMemo(
    () => ({ state, lastEventAt, subscribe }),
    [state, lastEventAt, subscribe]
  )
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>
}

export const useEvents = () => useContext(Ctx)

/**
 * Latest payload of an event type (e.g. live metrics). Payloads rejected by
 * the guard are ignored.
 */
export function useLatestEvent<T>(
  type: string,
  guard: (v: unknown) => v is T
): {
  data: T | undefined
  at: number | null
} {
  const { subscribe } = useEvents()
  const [v, setV] = useState<{ data: T | undefined; at: number | null }>({
    data: undefined,
    at: null,
  })
  useEffect(
    () =>
      subscribe(type, (e) => {
        if (guard(e.data)) setV({ data: e.data, at: Date.now() })
      }),
    [subscribe, type, guard]
  )
  return v
}

/** Current time in ms, refreshed every intervalMs (render-safe Date.now). */
export function useNow(intervalMs: number): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const id = setInterval(() => setNow(Date.now()), intervalMs)
    return () => clearInterval(id)
  }, [intervalMs])
  return now
}
