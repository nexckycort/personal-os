import { useState } from 'react'
import {
  useActionQuery,
  useActions,
  useExecute,
  useActionInfo,
  isUsable,
} from '../api/hooks'
import { DataView } from '../components/DataView'
import {
  ErrorNote,
  PageHeader,
  Panel,
  Spinner,
  Unavailable,
  Badge,
} from '../components/ui'

interface Device {
  id: number
  name: string
  description: string
  kind: string
  default: boolean
  volume: number
  mute: boolean
}

function VolumeControl({ dev, input }: { dev: Device; input: boolean }) {
  const run = useExecute()
  const [v, setV] = useState(dev.volume)
  const [err, setErr] = useState<unknown>(null)
  // Follow external volume changes (adjusting state on prop change, without
  // an effect: https://react.dev/learn/you-might-not-need-an-effect).
  const [seenVolume, setSeenVolume] = useState(dev.volume)
  if (dev.volume !== seenVolume) {
    setSeenVolume(dev.volume)
    setV(dev.volume)
  }
  const commit = async (value: number) => {
    setErr(null)
    try {
      await run('audio.volume.set', {
        volume: value,
        device: String(dev.id),
        input,
      })
    } catch (e) {
      setErr(e)
    }
  }
  const toggleMute = async () => {
    setErr(null)
    try {
      await run(dev.mute ? 'audio.unmute' : 'audio.mute', {
        device: String(dev.id),
        input,
      })
    } catch (e) {
      setErr(e)
    }
  }
  return (
    <div className='space-y-2'>
      <div className='flex items-center gap-3'>
        <button
          className={dev.mute ? 'btn btn-danger' : 'btn'}
          onClick={toggleMute}
          aria-pressed={dev.mute}
        >
          {dev.mute ? 'Muted' : 'Mute'}
        </button>
        <input
          type='range'
          min={0}
          max={150}
          step={1}
          value={v}
          className='flex-1'
          aria-label={`${dev.description} volume`}
          onChange={(e) => setV(Number(e.target.value))}
          onPointerUp={() => commit(v)}
          onKeyUp={(e) =>
            [
              'ArrowLeft',
              'ArrowRight',
              'ArrowUp',
              'ArrowDown',
              'Home',
              'End',
              'PageUp',
              'PageDown',
            ].includes(e.key) && commit(v)
          }
        />
        <span className='tabular w-12 text-right font-mono text-sm'>{v}%</span>
      </div>
      {err != null && <ErrorNote error={err} />}
    </div>
  )
}

function DeviceList({ devices, input }: { devices: Device[]; input: boolean }) {
  const run = useExecute()
  const set = useActionInfo(
    input ? 'audio.inputs.set' : 'audio.outputs.set'
  ).action
  const [err, setErr] = useState<unknown>(null)
  if (devices.length === 0)
    return <p className='text-xs text-muted'>No devices.</p>
  return (
    <ul className='space-y-1'>
      {devices.map((d) => (
        <li key={d.id} className='flex items-center gap-2 text-xs'>
          <span className='flex-1 truncate'>{d.description || d.name}</span>
          <span className='tabular font-mono text-muted'>
            {d.mute ? 'muted' : `${d.volume}%`}
          </span>
          {d.default ? (
            <Badge t='ok'>default</Badge>
          ) : (
            isUsable(set) && (
              <button
                className='btn'
                onClick={() =>
                  run(set.id, { device: String(d.id) }).catch((e) => setErr(e))
                }
              >
                Use
              </button>
            )
          )}
        </li>
      ))}
      {err != null && <ErrorNote error={err} />}
    </ul>
  )
}

export function Audio() {
  const status = useActionQuery<{
    server: string
    output?: Device
    input?: Device
  }>('audio.status')
  const devices = useActionQuery<{ outputs?: Device[]; inputs?: Device[] }>(
    'audio.devices'
  )
  const media = useActionQuery<unknown>('media.status')
  const run = useExecute()
  const all = useActions().data ?? []
  const mediaVerbs = ['previous', 'play', 'pause', 'next'].filter((v) =>
    isUsable(all.find((a) => a.id === `media.${v}`))
  )
  return (
    <div>
      <PageHeader title='Audio' subtitle={status.data?.server} />
      <div className='grid gap-3 lg:grid-cols-2'>
        <Panel title='Output'>
          {status.isLoading && <Spinner />}
          {status.error && <ErrorNote error={status.error} />}
          {!status.usable && !status.isLoading && (
            <Unavailable
              id='audio.status'
              reason={status.action?.availability.reason}
            />
          )}
          {status.data?.output && (
            <>
              <p className='mb-2 text-xs'>{status.data.output.description}</p>
              <VolumeControl dev={status.data.output} input={false} />
            </>
          )}
        </Panel>
        <Panel title='Input'>
          {status.data?.input ? (
            <>
              <p className='mb-2 text-xs'>{status.data.input.description}</p>
              <VolumeControl dev={status.data.input} input />
            </>
          ) : (
            status.data && (
              <p className='text-xs text-muted'>No default input.</p>
            )
          )}
        </Panel>
        <Panel title='Output devices'>
          {devices.isLoading && <Spinner />}
          {devices.error && <ErrorNote error={devices.error} />}
          {devices.data && (
            <DeviceList devices={devices.data.outputs ?? []} input={false} />
          )}
        </Panel>
        <Panel title='Input devices'>
          {devices.data && (
            <DeviceList devices={devices.data.inputs ?? []} input />
          )}
        </Panel>
        <Panel
          className='lg:col-span-2'
          title='Media'
          actions={
            media.usable && (
              <span className='flex gap-1'>
                {mediaVerbs.map((v) => (
                  <button
                    key={v}
                    className='btn'
                    onClick={() =>
                      run(`media.${v}`)
                        .then(() => media.refetch())
                        .catch(() => {})
                    }
                  >
                    {v}
                  </button>
                ))}
              </span>
            )
          }
        >
          {media.isLoading && <Spinner />}
          {media.error && <ErrorNote error={media.error} />}
          {!media.usable && !media.isLoading && (
            <Unavailable
              id='media.status'
              reason={media.action?.availability.reason}
            />
          )}
          {media.data != null && <DataView data={media.data} />}
        </Panel>
      </div>
    </div>
  )
}
