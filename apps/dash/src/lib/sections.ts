import {
  Activity,
  AppWindow,
  Bot,
  Boxes,
  Cpu,
  FolderOpen,
  Gauge,
  LayoutGrid,
  ListChecks,
  Monitor,
  Network,
  Package,
  Puzzle,
  Server,
  Settings,
  SquareTerminal,
  Volume2,
  Workflow,
  type Icon,
} from '../components/icons'

export interface Section {
  path: string
  title: string
  icon: Icon
  /** Action categories shown on generic pages. */
  categories?: string[]
  /** Read-only actions without required input that load automatically. */
  primary?: string[]
  mobile?: boolean
  description?: string
}

export const sections: Section[] = [
  { path: '/', title: 'Overview', icon: Gauge, mobile: true },
  { path: '/processes', title: 'Processes', icon: Cpu, mobile: true },
  { path: '/services', title: 'Services', icon: Server },
  {
    path: '/audio',
    title: 'Audio',
    icon: Volume2,
    mobile: true,
    categories: ['audio', 'media'],
  },
  {
    path: '/apps',
    title: 'Applications',
    icon: AppWindow,
    categories: ['applications'],
    primary: ['applications.running'],
  },
  {
    path: '/desktop',
    title: 'Desktop',
    icon: Monitor,
    categories: ['desktop', 'windows', 'display', 'clipboard', 'notifications'],
    primary: ['desktop.info', 'windows.list', 'display.list'],
  },
  {
    path: '/network',
    title: 'Network',
    icon: Network,
    categories: ['network', 'bluetooth'],
    primary: ['network.status', 'network.interfaces'],
  },
  {
    path: '/packages',
    title: 'Packages',
    icon: Package,
    categories: ['packages'],
  },
  {
    path: '/containers',
    title: 'Containers',
    icon: Boxes,
    categories: ['containers'],
    primary: ['containers.list'],
  },
  {
    path: '/files',
    title: 'Files',
    icon: FolderOpen,
    categories: ['files', 'storage'],
    primary: ['storage.usage'],
  },
  {
    path: '/workspaces',
    title: 'Workspaces',
    icon: LayoutGrid,
    categories: ['workspace'],
    primary: ['workspace.list'],
  },
  {
    path: '/automations',
    title: 'Automations',
    icon: Workflow,
    categories: ['automation', 'scheduler'],
    primary: ['automation.list'],
  },
  { path: '/activity', title: 'Activity', icon: Activity, mobile: true },
  { path: '/actions', title: 'Actions', icon: SquareTerminal },
  { path: '/agent', title: 'Agent', icon: Bot },
  { path: '/skills', title: 'Skills', icon: Puzzle, categories: ['skills'] },
  { path: '/settings', title: 'Settings', icon: Settings },
]

export const mobileSections = sections.filter((s) => s.mobile)
export const tasksIcon = ListChecks
