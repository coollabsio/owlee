import { useQuery } from "@tanstack/react-query";
import { type ComponentType, Fragment, lazy, Suspense } from "react";
import { Link, Navigate, Outlet, Route, Routes, useLocation } from "react-router";
import { ErrorBoundary } from "@/components/error-boundary";
import { Empty } from "@/components/ui";
import { ApiError, api, loginPath, type Project } from "@/lib/api";
import { useMe } from "@/app/me";
import { savedProject, useSelectionVersion, WorkspaceContext, workspaceFor } from "@/app/workspace";

/** A route module loads on first visit, so a status page visitor never downloads the dashboard. */
function lazyPage<M extends Record<string, unknown>>(load: () => Promise<M>, name: keyof M) {
  return lazy(async () => ({ default: (await load())[name] as ComponentType }));
}

const Shell = lazyPage(() => import("@/app/Shell"), "Shell");
const ForgotPasswordPage = lazyPage(() => import("@/pages/auth"), "ForgotPasswordPage");
const LoginPage = lazyPage(() => import("@/pages/auth"), "LoginPage");
const RegisterCompletePage = lazyPage(() => import("@/pages/auth"), "RegisterCompletePage");
const RegisterPage = lazyPage(() => import("@/pages/auth"), "RegisterPage");
const ResetPasswordPage = lazyPage(() => import("@/pages/auth"), "ResetPasswordPage");
const SetupPage = lazyPage(() => import("@/pages/auth"), "SetupPage");
const AgentsPage = lazyPage(() => import("@/pages/agents"), "AgentsPage");
const ApiTokensPage = lazyPage(() => import("@/pages/api-tokens"), "ApiTokensPage");
const AnalyticsPage = lazyPage(() => import("@/pages/analytics"), "AnalyticsPage");
const VisitorPage = lazyPage(() => import("@/pages/analytics"), "VisitorPage");
const DashboardPage = lazyPage(() => import("@/pages/dashboard"), "DashboardPage");
const HomePage = lazyPage(() => import("@/pages/home"), "HomePage");
const DomainsPage = lazyPage(() => import("@/pages/domains"), "DomainsPage");
const LinkDetailPage = lazyPage(() => import("@/pages/links"), "LinkDetailPage");
const LinksPage = lazyPage(() => import("@/pages/links"), "LinksPage");
const LogsPage = lazyPage(() => import("@/pages/logs"), "LogsPage");
const SourceDetailPage = lazyPage(() => import("@/pages/telemetry-sources"), "SourceDetailPage");
const SourcesPage = lazyPage(() => import("@/pages/telemetry-sources"), "SourcesPage");
const ServicePage = lazyPage(() => import("@/pages/traces"), "ServicePage");
const ServicesPage = lazyPage(() => import("@/pages/traces"), "ServicesPage");
const TracePage = lazyPage(() => import("@/pages/traces"), "TracePage");
const TracesPage = lazyPage(() => import("@/pages/traces"), "TracesPage");
const ErrorAppDetailPage = lazyPage(() => import("@/pages/error-apps"), "ErrorAppDetailPage");
const ErrorAppsPage = lazyPage(() => import("@/pages/error-apps"), "ErrorAppsPage");
const IncidentDetailPage = lazyPage(() => import("@/pages/incidents"), "IncidentDetailPage");
const IncidentsPage = lazyPage(() => import("@/pages/incidents"), "IncidentsPage");
const IssueDetailPage = lazyPage(() => import("@/pages/issue-detail"), "IssueDetailPage");
const IssuesPage = lazyPage(() => import("@/pages/issues"), "IssuesPage");
const ReplayPage = lazyPage(() => import("@/pages/replays"), "ReplayPage");
const ReplaysPage = lazyPage(() => import("@/pages/replays"), "ReplaysPage");
const MaintenancePage = lazyPage(() => import("@/pages/maintenance"), "MaintenancePage");
const MonitorDetailPage = lazyPage(() => import("@/pages/monitors"), "MonitorDetailPage");
const MonitorsPage = lazyPage(() => import("@/pages/monitors"), "MonitorsPage");
const NotificationsPage = lazyPage(() => import("@/pages/notifications"), "NotificationsPage");
const PageEditor = lazyPage(() => import("@/pages/pages"), "PageEditor");
const PagesPage = lazyPage(() => import("@/pages/pages"), "PagesPage");
const PublicStatusPage = lazy(async () => ({ default: (await import("@/pages/public")).PublicStatusPage }));
const SharePage = lazyPage(() => import("@/pages/share"), "SharePage");
const ProfilePage = lazyPage(() => import("@/pages/profile"), "ProfilePage");
const SecurityPage = lazyPage(() => import("@/pages/profile"), "SecurityPage");
const SessionsPage = lazyPage(() => import("@/pages/profile"), "SessionsPage");
const AppearancePage = lazyPage(() => import("@/pages/appearance"), "AppearancePage");
const InvitePage = lazyPage(() => import("@/pages/invite"), "InvitePage");
const OnboardingPage = lazyPage(() => import("@/pages/onboarding"), "OnboardingPage");
const AdminEmailPage = lazyPage(() => import("@/pages/admin"), "AdminEmailPage");
const AdminGeneralPage = lazyPage(() => import("@/pages/admin"), "AdminGeneralPage");
const AdminQuotasPage = lazyPage(() => import("@/pages/admin"), "AdminQuotasPage");
const AdminUsersPage = lazyPage(() => import("@/pages/admin"), "AdminUsersPage");
const AdminStoragePage = lazyPage(() => import("@/pages/admin-storage"), "AdminStoragePage");
const WorkspaceDangerZonePage = lazyPage(() => import("@/pages/workspace-settings"), "WorkspaceDangerZonePage");
const WorkspaceGeneralPage = lazyPage(() => import("@/pages/workspace-settings"), "WorkspaceGeneralPage");
const WorkspaceMembersPage = lazyPage(() => import("@/pages/workspace-settings"), "WorkspaceMembersPage");
const WorkspacePrivacyPage = lazyPage(() => import("@/pages/workspace-settings"), "WorkspacePrivacyPage");
const WorkspaceProjectsPage = lazyPage(() => import("@/pages/workspace-settings"), "WorkspaceProjectsPage");

function RequireAuth() {
  // A workspace switch clears the cache; re-rendering here refetches `me` and remounts the app.
  useSelectionVersion();
  const location = useLocation();
  const me = useMe();
  if (me.isLoading) {
    return <div className="grid min-h-svh place-items-center text-sm text-muted-foreground">Opening Owlee…</div>;
  }
  if (me.error instanceof ApiError && me.error.status === 401) {
    return <Navigate to={loginPath(`${location.pathname}${location.search}`)} replace />;
  }
  if (me.error) {
    return <div className="grid min-h-svh place-items-center px-6 text-sm text-destructive">{me.error.message}</div>;
  }
  return <Outlet />;
}

/** Picks the current workspace and project for everything below it. Users without a workspace go to onboarding. */
function RequireWorkspace() {
  useSelectionVersion();
  const me = useMe();
  const workspace = workspaceFor(me.data);
  const projects = useQuery({
    queryKey: ["projects", workspace?.id],
    queryFn: () => api<Project[]>("/api/projects"),
    enabled: workspace != null,
  });
  if (!me.data) return null;
  if (!workspace) return <Navigate to="/onboarding" replace />;
  const saved = savedProject(workspace.id);
  // A deleted project falls back to "all" once the list proves it is gone.
  const project = saved === "all" || !projects.data || projects.data.some((item) => item.id === saved) ? saved : "all";
  return (
    <WorkspaceContext.Provider value={{ workspace, projects: projects.data ?? [], project }}>
      <Outlet />
    </WorkspaceContext.Provider>
  );
}

/** Mounts a page again for each record, so a form never keeps the values of the record before it. */
function PerRecord() {
  const { pathname } = useLocation();
  return <Fragment key={pathname}><Outlet /></Fragment>;
}

function NotFoundPage() {
  return (
    <Empty
      title="Page not found"
      body="No page lives at this address. The link may be old, or the item was deleted."
      action={<Link className="button" to="/">Go to Home</Link>}
    />
  );
}

// The server marks the HTML of a status page's own hostname, which shows that page alone.
const hostedStatusPage = document.querySelector('meta[name="owlee-status-page"]')?.getAttribute("content");

export function App() {
  if (hostedStatusPage) {
    return (
      <ErrorBoundary>
        <Suspense fallback={null}>
          <PublicStatusPage slug={hostedStatusPage} />
        </Suspense>
      </ErrorBoundary>
    );
  }
  return (
    <ErrorBoundary>
    <Suspense fallback={null}>
    <Routes>
      <Route path="/login" element={<LoginPage />} />
      <Route path="/register" element={<RegisterPage />} />
      <Route path="/register/complete" element={<RegisterCompletePage />} />
      <Route path="/forgot-password" element={<ForgotPasswordPage />} />
      <Route path="/reset-password" element={<ResetPasswordPage />} />
      <Route path="/setup" element={<SetupPage />} />
      <Route path="/status/:slug" element={<PublicStatusPage />} />
      <Route path="/share/:kind/:slug" element={<SharePage />} />
      <Route path="/invite/:token" element={<InvitePage />} />
      <Route element={<RequireAuth />}>
        <Route path="onboarding" element={<OnboardingPage />} />
        <Route element={<RequireWorkspace />}>
        <Route element={<Shell />}>
          <Route index element={<HomePage />} />
          <Route path="status" element={<DashboardPage />} />
          <Route path="monitors" element={<MonitorsPage />} />
          <Route path="pages" element={<PagesPage />} />
          <Route path="incidents" element={<IncidentsPage />} />
          <Route path="maintenance" element={<MaintenancePage />} />
          <Route path="notifications" element={<NotificationsPage />} />
          <Route path="agents" element={<AgentsPage />} />
          <Route path="analytics" element={<AnalyticsPage />} />
          <Route path="links" element={<LinksPage />} />
          <Route path="domains" element={<DomainsPage />} />
          <Route path="errors" element={<IssuesPage />} />
          <Route path="errors/:id" element={<IssueDetailPage />} />
          <Route path="errors/:id/events/:eventId" element={<IssueDetailPage />} />
          <Route path="errors/apps" element={<ErrorAppsPage />} />
          <Route path="errors/replays" element={<ReplaysPage />} />
          <Route path="logs" element={<LogsPage />} />
          <Route path="traces" element={<TracesPage />} />
          <Route path="traces/services" element={<ServicesPage />} />
          <Route path="sources" element={<SourcesPage />} />
          <Route path="profile" element={<ProfilePage />} />
          <Route path="profile/security" element={<SecurityPage />} />
          <Route path="profile/sessions" element={<SessionsPage />} />
          <Route path="profile/appearance" element={<AppearancePage />} />
          <Route path="settings" element={<WorkspaceGeneralPage />} />
          <Route path="settings/projects" element={<WorkspaceProjectsPage />} />
          <Route path="settings/members" element={<WorkspaceMembersPage />} />
          <Route path="settings/privacy" element={<WorkspacePrivacyPage />} />
          <Route path="settings/api" element={<ApiTokensPage />} />
          <Route path="settings/danger-zone" element={<WorkspaceDangerZonePage />} />
          <Route path="admin" element={<AdminGeneralPage />} />
          <Route path="admin/users" element={<AdminUsersPage />} />
          <Route path="admin/email" element={<AdminEmailPage />} />
          <Route path="admin/quotas" element={<AdminQuotasPage />} />
          <Route path="admin/storage" element={<AdminStoragePage />} />
          <Route element={<PerRecord />}>
            <Route path="monitors/:id" element={<MonitorDetailPage />} />
            <Route path="pages/:id" element={<PageEditor />} />
            <Route path="incidents/:id" element={<IncidentDetailPage />} />
            <Route path="analytics/:siteId" element={<AnalyticsPage />} />
            <Route path="analytics/:siteId/visitors/:visitorId" element={<VisitorPage />} />
            <Route path="links/:linkId" element={<LinkDetailPage />} />
            <Route path="errors/apps/:id" element={<ErrorAppDetailPage />} />
            <Route path="errors/replays/:appId/:replayId" element={<ReplayPage />} />
            <Route path="traces/services/:service" element={<ServicePage />} />
            <Route path="sources/:id" element={<SourceDetailPage />} />
            <Route path="traces/:traceId" element={<TracePage />} />
          </Route>
          <Route path="*" element={<NotFoundPage />} />
        </Route>
        </Route>
      </Route>
    </Routes>
    </Suspense>
    </ErrorBoundary>
  );
}
