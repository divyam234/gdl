import {
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  redirect,
} from "@tanstack/react-router";
import { AppShell } from "./components/AppShell";
import { ActivePage } from "./pages/ActivePage";
import { CategoryPage } from "./pages/CategoryPage";
import { DownloadDetailPage } from "./pages/DownloadDetailPage";
import { HistoryPage } from "./pages/HistoryPage";
import { LinkGrabberPage } from "./pages/LinkGrabberPage";
import {
  isSettingsCategory,
  SettingsPage,
  SettingsSectionPage,
} from "./pages/SettingsPage";
import { TelemetryPage } from "./pages/TelemetryPage";
import { WaitingPage } from "./pages/WaitingPage";

const rootRoute = createRootRoute({
  component: () => (
    <AppShell>
      <Outlet />
    </AppShell>
  ),
});

const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/",
  component: ActivePage,
});

const waitingRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/waiting",
  component: WaitingPage,
});

const historyRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/history",
  component: HistoryPage,
});

const linkGrabberRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/linkgrabber",
  component: LinkGrabberPage,
});

const categoryRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/categories/$name",
  component: CategoryPage,
});

const telemetryRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/telemetry",
  component: TelemetryPage,
});

const settingsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/settings",
  component: SettingsPage,
});

const settingsIndexRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/",
  beforeLoad: () => {
    throw redirect({
      to: "/settings/$section",
      params: { section: "appearance" },
    });
  },
});

const settingsSectionRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/$section",
  beforeLoad: ({ params }) => {
    if (!isSettingsCategory(params.section)) {
      throw redirect({
        to: "/settings/$section",
        params: { section: "appearance" },
      });
    }
  },
  component: SettingsSectionPage,
});

const downloadDetailRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/downloads/$gid",
  component: DownloadDetailPage,
});

const routeTree = rootRoute.addChildren([
  indexRoute,
  waitingRoute,
  historyRoute,
  linkGrabberRoute,
  categoryRoute,
  telemetryRoute,
  settingsRoute.addChildren([settingsIndexRoute, settingsSectionRoute]),
  downloadDetailRoute,
]);

export const router = createRouter({
  routeTree,
  defaultPreload: "intent",
});

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}
