// Inline SVG icons used by the dashboard.
//
// Path data copied from Lucide (https://lucide.dev), ISC License,
// Copyright (c) Lucide Contributors. Inlined to avoid a runtime dependency
// for the ~30 icons we use.
import type { ReactNode, SVGProps } from 'react'

export type IconProps = SVGProps<SVGSVGElement>
export type Icon = (props: IconProps) => ReactNode

function icon(name: string, children: ReactNode): Icon {
  const Component = (props: IconProps) => (
    <svg
      xmlns='http://www.w3.org/2000/svg'
      width={24}
      height={24}
      viewBox='0 0 24 24'
      fill='none'
      stroke='currentColor'
      strokeWidth={2}
      strokeLinecap='round'
      strokeLinejoin='round'
      aria-hidden={props['aria-label'] ? undefined : true}
      focusable='false'
      {...props}
    >
      {children}
    </svg>
  )
  Component.displayName = name
  return Component
}

export const Activity = icon(
  'Activity',
  <>
    <path d='M22 12h-2.48a2 2 0 0 0-1.93 1.46l-2.35 8.36a.25.25 0 0 1-.48 0L9.24 2.18a.25.25 0 0 0-.48 0l-2.35 8.36A2 2 0 0 1 4.49 12H2' />
  </>
)
export const AlertTriangle = icon(
  'AlertTriangle',
  <>
    <path d='m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3' />
    <path d='M12 9v4' />
    <path d='M12 17h.01' />
  </>
)
export const AppWindow = icon(
  'AppWindow',
  <>
    <rect x='2' y='4' width='20' height='16' rx='2' />
    <path d='M14 4v4' />
    <path d='M18 4v4' />
    <path d='M2 8h20' />
  </>
)
export const Bot = icon(
  'Bot',
  <>
    <path d='M12 8V4H8' />
    <rect width='16' height='12' x='4' y='8' rx='2' />
    <path d='M2 14h2' />
    <path d='M20 14h2' />
    <path d='M15 13v2' />
    <path d='M9 13v2' />
  </>
)
export const Boxes = icon(
  'Boxes',
  <>
    <path d='M2.97 12.92A2 2 0 0 0 2 14.63v3.24a2 2 0 0 0 .97 1.71l3 1.8a2 2 0 0 0 2.06 0L12 19v-5.5l-5-3z' />
    <path d='m7 16.5-4.74-2.85' />
    <path d='m7 16.5 5-3' />
    <path d='M7 16.5v5.17' />
    <path d='M12 13.5V19l3.97 2.38a2 2 0 0 0 2.06 0l3-1.8a2 2 0 0 0 .97-1.71v-3.24a2 2 0 0 0-.97-1.71L17 10.5z' />
    <path d='m17 16.5-5-3' />
    <path d='m17 16.5 4.74-2.85' />
    <path d='M17 16.5v5.17' />
    <path d='M7.97 4.42A2 2 0 0 0 7 6.13v4.37l5 3 5-3V6.13a2 2 0 0 0-.97-1.71l-3-1.8a2 2 0 0 0-2.06 0z' />
    <path d='M12 8 7.26 5.15' />
    <path d='m12 8 4.74-2.85' />
    <path d='M12 13.5V8' />
  </>
)
export const Command = icon(
  'Command',
  <>
    <path d='M15 6v12a3 3 0 1 0 3-3H6a3 3 0 1 0 3 3V6a3 3 0 1 0-3 3h12a3 3 0 1 0-3-3' />
  </>
)
export const Cpu = icon(
  'Cpu',
  <>
    <path d='M12 20v2' />
    <path d='M12 2v2' />
    <path d='M17 20v2' />
    <path d='M17 2v2' />
    <path d='M2 12h2' />
    <path d='M2 17h2' />
    <path d='M2 7h2' />
    <path d='M20 12h2' />
    <path d='M20 17h2' />
    <path d='M20 7h2' />
    <path d='M7 20v2' />
    <path d='M7 2v2' />
    <rect x='4' y='4' width='16' height='16' rx='2' />
    <rect x='8' y='8' width='8' height='8' rx='1' />
  </>
)
export const FolderOpen = icon(
  'FolderOpen',
  <>
    <path d='m6 14 1.5-2.9A2 2 0 0 1 9.24 10H20a2 2 0 0 1 1.94 2.5l-1.54 6a2 2 0 0 1-1.95 1.5H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h3.9a2 2 0 0 1 1.69.9l.81 1.2a2 2 0 0 0 1.67.9H18a2 2 0 0 1 2 2v2' />
  </>
)
export const Gauge = icon(
  'Gauge',
  <>
    <path d='m12 14 4-4' />
    <path d='M3.34 19a10 10 0 1 1 17.32 0' />
  </>
)
export const Inbox = icon(
  'Inbox',
  <>
    <polyline points='22 12 16 12 14 15 10 15 8 12 2 12' />
    <path d='M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11' />
  </>
)
export const LayoutGrid = icon(
  'LayoutGrid',
  <>
    <rect width='7' height='7' x='3' y='3' rx='1' />
    <rect width='7' height='7' x='14' y='3' rx='1' />
    <rect width='7' height='7' x='14' y='14' rx='1' />
    <rect width='7' height='7' x='3' y='14' rx='1' />
  </>
)
export const ListChecks = icon(
  'ListChecks',
  <>
    <path d='M13 5h8' />
    <path d='M13 12h8' />
    <path d='M13 19h8' />
    <path d='m3 17 2 2 4-4' />
    <path d='m3 7 2 2 4-4' />
  </>
)
export const Loader2 = icon(
  'Loader2',
  <>
    <path d='M21 12a9 9 0 1 1-6.219-8.56' />
  </>
)
export const Lock = icon(
  'Lock',
  <>
    <rect width='18' height='11' x='3' y='11' rx='2' ry='2' />
    <path d='M7 11V7a5 5 0 0 1 10 0v4' />
  </>
)
export const LogOut = icon(
  'LogOut',
  <>
    <path d='m16 17 5-5-5-5' />
    <path d='M21 12H9' />
    <path d='M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4' />
  </>
)
export const Menu = icon(
  'Menu',
  <>
    <path d='M4 5h16' />
    <path d='M4 12h16' />
    <path d='M4 19h16' />
  </>
)
export const Monitor = icon(
  'Monitor',
  <>
    <rect width='20' height='14' x='2' y='3' rx='2' />
    <line x1='8' x2='16' y1='21' y2='21' />
    <line x1='12' x2='12' y1='17' y2='21' />
  </>
)
export const Moon = icon(
  'Moon',
  <>
    <path d='M20.985 12.486a9 9 0 1 1-9.473-9.472c.405-.022.617.46.402.803a6 6 0 0 0 8.268 8.268c.344-.215.825-.004.803.401' />
  </>
)
export const Network = icon(
  'Network',
  <>
    <rect x='16' y='16' width='6' height='6' rx='1' />
    <rect x='2' y='16' width='6' height='6' rx='1' />
    <rect x='9' y='2' width='6' height='6' rx='1' />
    <path d='M5 16v-3a1 1 0 0 1 1-1h12a1 1 0 0 1 1 1v3' />
    <path d='M12 12V8' />
  </>
)
export const Package = icon(
  'Package',
  <>
    <path d='M11 21.73a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73z' />
    <path d='M12 22V12' />
    <polyline points='3.29 7 12 12 20.71 7' />
    <path d='m7.5 4.27 9 5.15' />
  </>
)
export const Puzzle = icon(
  'Puzzle',
  <>
    <path d='M15.39 4.39a1 1 0 0 0 1.68-.474 2.5 2.5 0 1 1 3.014 3.015 1 1 0 0 0-.474 1.68l1.683 1.682a2.414 2.414 0 0 1 0 3.414L19.61 15.39a1 1 0 0 1-1.68-.474 2.5 2.5 0 1 0-3.014 3.015 1 1 0 0 1 .474 1.68l-1.683 1.682a2.414 2.414 0 0 1-3.414 0L8.61 19.61a1 1 0 0 0-1.68.474 2.5 2.5 0 1 1-3.014-3.015 1 1 0 0 0 .474-1.68l-1.683-1.682a2.414 2.414 0 0 1 0-3.414L4.39 8.61a1 1 0 0 1 1.68.474 2.5 2.5 0 1 0 3.014-3.015 1 1 0 0 1-.474-1.68l1.683-1.682a2.414 2.414 0 0 1 3.414 0z' />
  </>
)
export const Search = icon(
  'Search',
  <>
    <path d='m21 21-4.34-4.34' />
    <circle cx='11' cy='11' r='8' />
  </>
)
export const Server = icon(
  'Server',
  <>
    <rect width='20' height='8' x='2' y='2' rx='2' ry='2' />
    <rect width='20' height='8' x='2' y='14' rx='2' ry='2' />
    <line x1='6' x2='6.01' y1='6' y2='6' />
    <line x1='6' x2='6.01' y1='18' y2='18' />
  </>
)
export const Settings = icon(
  'Settings',
  <>
    <path d='M9.671 4.136a2.34 2.34 0 0 1 4.659 0 2.34 2.34 0 0 0 3.319 1.915 2.34 2.34 0 0 1 2.33 4.033 2.34 2.34 0 0 0 0 3.831 2.34 2.34 0 0 1-2.33 4.033 2.34 2.34 0 0 0-3.319 1.915 2.34 2.34 0 0 1-4.659 0 2.34 2.34 0 0 0-3.32-1.915 2.34 2.34 0 0 1-2.33-4.033 2.34 2.34 0 0 0 0-3.831A2.34 2.34 0 0 1 6.35 6.051a2.34 2.34 0 0 0 3.319-1.915' />
    <circle cx='12' cy='12' r='3' />
  </>
)
export const SquareTerminal = icon(
  'SquareTerminal',
  <>
    <path d='m7 11 2-2-2-2' />
    <path d='M11 13h4' />
    <rect width='18' height='18' x='3' y='3' rx='2' ry='2' />
  </>
)
export const Volume2 = icon(
  'Volume2',
  <>
    <path d='M11 4.702a.705.705 0 0 0-1.203-.498L6.413 7.587A1.4 1.4 0 0 1 5.416 8H3a1 1 0 0 0-1 1v6a1 1 0 0 0 1 1h2.416a1.4 1.4 0 0 1 .997.413l3.383 3.384A.705.705 0 0 0 11 19.298z' />
    <path d='M16 9a5 5 0 0 1 0 6' />
    <path d='M19.364 18.364a9 9 0 0 0 0-12.728' />
  </>
)
export const Workflow = icon(
  'Workflow',
  <>
    <rect width='8' height='8' x='3' y='3' rx='2' />
    <path d='M7 11v4a2 2 0 0 0 2 2h4' />
    <rect width='8' height='8' x='13' y='13' rx='2' />
  </>
)
export const X = icon(
  'X',
  <>
    <path d='M18 6 6 18' />
    <path d='m6 6 12 12' />
  </>
)
