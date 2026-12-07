import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from 'react'

export interface ConfirmOptions {
  title: string
  body: string
  detail?: string
  confirmLabel?: string
  danger?: boolean
}

type ConfirmFn = (o: ConfirmOptions) => Promise<boolean>
const Ctx = createContext<ConfirmFn>(async () => false)

/** Modal confirmation used for approvals and destructive actions. */
export function ConfirmProvider({ children }: { children: ReactNode }) {
  const [req, setReq] = useState<
    (ConfirmOptions & { resolve: (v: boolean) => void }) | null
  >(null)
  const confirm = useCallback<ConfirmFn>(
    (o) => new Promise((resolve) => setReq({ ...o, resolve })),
    []
  )
  const cancelRef = useRef<HTMLButtonElement>(null)
  const close = (v: boolean) => {
    req?.resolve(v)
    setReq(null)
  }
  useEffect(() => {
    if (!req) return undefined
    cancelRef.current?.focus()
    const onKey = (e: KeyboardEvent) => e.key === 'Escape' && close(false)
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  })
  return (
    <Ctx.Provider value={confirm}>
      {children}
      {req && (
        <div
          className='fixed inset-0 z-50 grid place-items-center bg-black/60 p-4'
          onClick={() => close(false)}
        >
          <div
            role='alertdialog'
            aria-modal='true'
            aria-labelledby='confirm-title'
            className='w-full max-w-md rounded-lg border border-line bg-panel p-4 shadow-2xl'
            onClick={(e) => e.stopPropagation()}
          >
            <h2
              id='confirm-title'
              className={`text-sm font-semibold ${req.danger ? 'text-bad' : ''}`}
            >
              {req.title}
            </h2>
            <p className='mt-2 text-fg'>{req.body}</p>
            {req.detail && (
              <p className='mt-1 font-mono text-xs text-muted'>{req.detail}</p>
            )}
            <div className='mt-4 flex justify-end gap-2'>
              <button
                ref={cancelRef}
                className='btn'
                onClick={() => close(false)}
              >
                Cancel
              </button>
              <button
                className={req.danger ? 'btn btn-danger' : 'btn btn-primary'}
                onClick={() => close(true)}
              >
                {req.confirmLabel ?? 'Confirm'}
              </button>
            </div>
          </div>
        </div>
      )}
    </Ctx.Provider>
  )
}

export const useConfirm = () => useContext(Ctx)
