import { RouterProvider } from '@tanstack/react-router'
import { ApiError } from './api/client'
import { useSession } from './api/hooks'
import { ConfirmProvider } from './components/confirm'
import { ErrorNote, Spinner } from './components/ui'
import { EventsProvider } from './lib/events'
import { router } from './router'

function SignIn() {
  return (
    <div className='grid h-full place-items-center p-6'>
      <div className='panel max-w-sm p-5'>
        <img src='/icon.svg' alt='' className='mb-3 h-8 w-8' />
        <h1 className='text-sm font-semibold'>Sign in to Personal OS</h1>
        <p className='mt-2 text-xs text-muted'>
          On the computer, run{' '}
          <code className='rounded bg-panel-2 px-1 font-mono text-fg'>
            pc dash open
          </code>
          . It opens a single-use login link (valid 60 seconds) in your browser.
        </p>
        <p className='mt-2 text-xs text-muted'>
          Other devices must be paired first:{' '}
          <code className='rounded bg-panel-2 px-1 font-mono text-fg'>
            pc dash pair
          </code>{' '}
          (remote mode only).
        </p>
      </div>
    </div>
  )
}

export function App() {
  const session = useSession()
  if (session.isLoading)
    return (
      <div className='p-6'>
        <Spinner label='Connecting' />
      </div>
    )
  if (session.error) {
    if (session.error instanceof ApiError && session.error.status === 401)
      return <SignIn />
    return (
      <div className='p-6'>
        <ErrorNote error={session.error} />
      </div>
    )
  }
  return (
    <ConfirmProvider>
      <EventsProvider enabled>
        <RouterProvider router={router} />
      </EventsProvider>
    </ConfirmProvider>
  )
}
