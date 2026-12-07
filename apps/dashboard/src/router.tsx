import { createRootRoute, createRoute, createRouter, lazyRouteComponent } from "@tanstack/react-router";
import { Layout } from "./components/Layout";
import { sections } from "./lib/sections";

const rootRoute = createRootRoute({ component: Layout, notFoundComponent: () => <p className="text-xs text-muted">Page not found.</p> });

const page = (path: string, loader: () => Promise<Record<string, unknown>>, name: string) =>
  createRoute({ getParentRoute: () => rootRoute, path, component: lazyRouteComponent(loader as never, name as never) });

const dedicated = new Set(["/", "/processes", "/services", "/audio", "/activity", "/actions", "/settings", "/agent"]);

const routes = [
  page("/", () => import("./routes/Overview"), "Overview"),
  page("/processes", () => import("./routes/Processes"), "Processes"),
  page("/services", () => import("./routes/Services"), "Services"),
  page("/audio", () => import("./routes/Audio"), "Audio"),
  page("/activity", () => import("./routes/Activity"), "ActivityPage"),
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/actions",
    validateSearch: (s: Record<string, unknown>): { id?: string } => (typeof s.id === "string" ? { id: s.id } : {}),
    component: lazyRouteComponent(() => import("./routes/Actions"), "ActionsPage"),
  }),
  page("/settings", () => import("./routes/Settings"), "SettingsPage"),
  page("/agent", () => import("./routes/Agent"), "AgentPage"),
  ...sections
    .filter((s) => !dedicated.has(s.path))
    .map((s) => page(s.path, () => import("./routes/Category"), "CategoryPage")),
];

export const router = createRouter({ routeTree: rootRoute.addChildren(routes), defaultPreload: "intent" });
