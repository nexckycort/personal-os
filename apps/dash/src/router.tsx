import {
  createRootRoute,
  createRoute,
  createRouter,
  lazyRouteComponent,
  type RouteComponent,
} from '@tanstack/react-router'
import { Layout } from './components/Layout'
import { sections } from './lib/sections'

const rootRoute = createRootRoute({
  component: Layout,
  notFoundComponent: () => (
    <p className='text-xs text-muted'>Page not found.</p>
  ),
})

const page = (path: string, component: RouteComponent) =>
  createRoute({ getParentRoute: () => rootRoute, path, component })

const dedicated = new Set([
  '/',
  '/processes',
  '/services',
  '/audio',
  '/activity',
  '/actions',
  '/settings',
  '/agent',
])

const routes = [
  page(
    '/',
    lazyRouteComponent(() => import('./routes/Overview'), 'Overview')
  ),
  page(
    '/processes',
    lazyRouteComponent(() => import('./routes/Processes'), 'Processes')
  ),
  page(
    '/services',
    lazyRouteComponent(() => import('./routes/Services'), 'Services')
  ),
  page(
    '/audio',
    lazyRouteComponent(() => import('./routes/Audio'), 'Audio')
  ),
  page(
    '/activity',
    lazyRouteComponent(() => import('./routes/Activity'), 'ActivityPage')
  ),
  createRoute({
    getParentRoute: () => rootRoute,
    path: '/actions',
    validateSearch: (s: Record<string, unknown>): { id?: string } =>
      typeof s.id === 'string' ? { id: s.id } : {},
    component: lazyRouteComponent(
      () => import('./routes/Actions'),
      'ActionsPage'
    ),
  }),
  page(
    '/settings',
    lazyRouteComponent(() => import('./routes/Settings'), 'SettingsPage')
  ),
  page(
    '/agent',
    lazyRouteComponent(() => import('./routes/Agent'), 'AgentPage')
  ),
  ...sections
    .filter((s) => !dedicated.has(s.path))
    .map((s) =>
      page(
        s.path,
        lazyRouteComponent(() => import('./routes/Category'), 'CategoryPage')
      )
    ),
]

export const router = createRouter({
  routeTree: rootRoute.addChildren(routes),
  defaultPreload: 'intent',
})
