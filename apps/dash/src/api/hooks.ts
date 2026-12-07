import {
  useMutation,
  useQuery,
  useQueryClient,
  type UseQueryOptions,
} from '@tanstack/react-query'
import { useCallback } from 'react'
import { useConfirm } from '../components/confirm'
import { api, ApiError, setCSRFToken } from './client'
import type {
  Action,
  ActionList,
  Approval,
  ApprovalList,
  AuditList,
  Capabilities,
  ExecuteRequest,
  ExecuteResponse,
  Health,
  Info,
  PermissionList,
  SessionInfo,
  TaskList,
} from './types.gen'

export const keys = {
  session: ['session'] as const,
  health: ['health'] as const,
  info: ['info'] as const,
  capabilities: ['capabilities'] as const,
  actions: ['actions'] as const,
  action: (id: string, input?: unknown) => ['action', id, input ?? {}] as const,
  approvals: (pending: boolean) => ['approvals', pending] as const,
  tasks: ['tasks'] as const,
  audit: (q: string) => ['audit', q] as const,
  permissions: ['permissions'] as const,
}

export function useSession() {
  return useQuery({
    queryKey: keys.session,
    queryFn: async () => {
      const s = await api<SessionInfo>('/api/session')
      setCSRFToken(s.csrf_token)
      return s
    },
    retry: false,
    staleTime: 5 * 60_000,
  })
}

export const useHealth = () =>
  useQuery({
    queryKey: keys.health,
    queryFn: () => api<Health>('/api/health'),
    refetchInterval: 30_000,
  })
export const useInfo = () =>
  useQuery({
    queryKey: keys.info,
    queryFn: () => api<Info>('/api/info'),
    staleTime: 60_000,
  })
export const useCapabilities = () =>
  useQuery({
    queryKey: keys.capabilities,
    queryFn: () => api<Capabilities>('/api/capabilities'),
    staleTime: 60_000,
  })
export const useActions = () =>
  useQuery({
    queryKey: keys.actions,
    queryFn: () => api<ActionList>('/api/actions'),
    staleTime: 60_000,
    select: (d) => d.actions ?? [],
  })
export const usePermissions = () =>
  useQuery({
    queryKey: keys.permissions,
    queryFn: () => api<PermissionList>('/api/permissions'),
  })
export const useApprovals = (pending: boolean) =>
  useQuery({
    queryKey: keys.approvals(pending),
    queryFn: () =>
      api<ApprovalList>(`/api/approvals${pending ? '?status=pending' : ''}`),
    select: (d) => d.approvals ?? [],
  })
export const useTasks = () =>
  useQuery({
    queryKey: keys.tasks,
    queryFn: () => api<TaskList>('/api/tasks?limit=50'),
  })
export const useAudit = (q = 'limit=50') =>
  useQuery({
    queryKey: keys.audit(q),
    queryFn: () => api<AuditList>(`/api/audit?${q}`),
  })

/** Returns the action descriptor if registered (undefined when missing). */
export function useActionInfo(id: string): {
  action: Action | undefined
  loading: boolean
} {
  const { data, isLoading } = useActions()
  return { action: data?.find((a) => a.id === id), loading: isLoading }
}

export function isUsable(a: Action | undefined): a is Action {
  return !!a && a.allowed && a.availability.status !== 'unavailable'
}

async function execute(
  id: string,
  req: ExecuteRequest
): Promise<ExecuteResponse> {
  return api<ExecuteResponse>(
    `/api/actions/${encodeURIComponent(id)}/execute`,
    { method: 'POST', body: req }
  )
}

/** ExecuteResponse whose output is known to be T (the action's output schema). */
type ExecuteResult<T> = Omit<ExecuteResponse, 'output'> & { output: T }

/**
 * Runs a read-only action as a query. Disabled automatically when the action
 * is missing, not allowed or unavailable.
 */
export function useActionQuery<T>(
  id: string,
  input?: Record<string, unknown>,
  opts: Partial<UseQueryOptions<T, Error, T>> = {}
) {
  const { action } = useActionInfo(id)
  const usable = isUsable(action)
  const q = useQuery<T, Error, T>({
    queryKey: keys.action(id, input),
    queryFn: async ({ signal }) => {
      const r = await api<ExecuteResult<T>>(
        `/api/actions/${encodeURIComponent(id)}/execute`,
        {
          method: 'POST',
          body: { input: input ?? {} },
          signal,
        }
      )
      if (r.error) throw new ApiError(0, r.error)
      return r.output
    },
    ...opts,
    enabled: usable && (opts.enabled ?? true),
  })
  return { ...q, action, usable }
}

/**
 * Executes an action, handling the daemon approval flow: when the daemon
 * answers approval_required, the user confirms in a dialog, the approval is
 * resolved through /api/approvals and the action re-executed with its ID.
 */
export function useExecute() {
  const confirm = useConfirm()
  const qc = useQueryClient()
  const run = useCallback(
    async (
      id: string,
      input: Record<string, unknown> = {},
      opts: { dryRun?: boolean; background?: boolean } = {}
    ) => {
      const req: ExecuteRequest = {
        input,
        dry_run: opts.dryRun,
        background: opts.background,
      }
      let r = await execute(id, req)
      if (r.status === 'approval_required' && r.approval) {
        const a: Approval = r.approval
        const ok = await confirm({
          title: 'Confirmation required',
          body: a.summary || id,
          detail: `${id} · risk ${a.risk}`,
          confirmLabel: 'Approve and run',
          danger: a.risk === 'dangerous',
        })
        await api<Approval>(
          `/api/approvals/${a.id}/${ok ? 'approve' : 'reject'}`,
          { method: 'POST' }
        )
        void qc.invalidateQueries({ queryKey: ['approvals'] })
        if (!ok)
          throw new ApiError(0, {
            code: 'APPROVAL_REJECTED',
            message: 'Cancelled',
          })
        r = await execute(id, { ...req, approval_id: a.id })
      }
      void qc.invalidateQueries({ queryKey: ['audit'] })
      if (r.task_id) void qc.invalidateQueries({ queryKey: keys.tasks })
      if (r.error) throw new ApiError(0, r.error)
      return r
    },
    [confirm, qc]
  )
  return run
}

export function useResolveApproval() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, approve }: { id: string; approve: boolean }) =>
      api<Approval>(`/api/approvals/${id}/${approve ? 'approve' : 'reject'}`, {
        method: 'POST',
      }),
    onSettled: () => qc.invalidateQueries({ queryKey: ['approvals'] }),
  })
}

export function useCancelTask() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: string) =>
      api(`/api/tasks/${id}/cancel`, { method: 'POST' }),
    onSettled: () => qc.invalidateQueries({ queryKey: keys.tasks }),
  })
}
