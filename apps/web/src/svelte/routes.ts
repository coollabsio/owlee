type Route = {
  path: string;
  public: boolean;
  load: () => Promise<{ default: import("svelte").Component }>;
  // Paths with the same instance keep one mounted page, as one React element did.
  instance?: (params: Record<string, string>) => string;
};
const issueDetail = () => import("./pages/issue-detail/IssueDetailPage.svelte");
const issueInstance = (params: Record<string, string>) => "/errors/" + params.id;

export const routes: Route[] = [
  { path: "/login", public: true, load: () => import("./pages/auth/LoginPage.svelte") },
  { path: "/register", public: true, load: () => import("./pages/auth/RegisterPage.svelte") },
  { path: "/register/complete", public: true, load: () => import("./pages/auth/RegisterCompletePage.svelte") },
  { path: "/forgot-password", public: true, load: () => import("./pages/auth/ForgotPasswordPage.svelte") },
  { path: "/reset-password", public: true, load: () => import("./pages/auth/ResetPasswordPage.svelte") },
  { path: "/setup", public: true, load: () => import("./pages/auth/SetupPage.svelte") },
  { path: "/onboarding", public: false, load: () => import("./pages/onboarding/OnboardingPage.svelte") },
  { path: "/", public: false, load: () => import("./pages/home/HomePage.svelte") },
  { path: "/status", public: false, load: () => import("./pages/dashboard/DashboardPage.svelte") },
  { path: "/monitors", public: false, load: () => import("./pages/monitors/MonitorsPage.svelte") },
  { path: "/pages", public: false, load: () => import("./pages/pages/PagesPage.svelte") },
  { path: "/incidents", public: false, load: () => import("./pages/incidents/IncidentsPage.svelte") },
  { path: "/maintenance", public: false, load: () => import("./pages/maintenance/MaintenancePage.svelte") },
  { path: "/notifications", public: false, load: () => import("./pages/notifications/NotificationsPage.svelte") },
  { path: "/agents", public: false, load: () => import("./pages/agents/AgentsPage.svelte") },
  { path: "/analytics", public: false, load: () => import("./pages/sites/SiteList.svelte") },
  { path: "/links", public: false, load: () => import("./pages/links/LinksPage.svelte") },
  { path: "/domains", public: false, load: () => import("./pages/domains/DomainsPage.svelte") },
  { path: "/errors", public: false, load: () => import("./pages/issues/IssuesPage.svelte") },
  { path: "/errors/apps", public: false, load: () => import("./pages/error-apps/ErrorAppsPage.svelte") },
  { path: "/errors/replays", public: false, load: () => import("./pages/replays/ReplaysPage.svelte") },
  { path: "/logs", public: false, load: () => import("./pages/logs/LogsPage.svelte") },
  { path: "/traces", public: false, load: () => import("./pages/traces/TracesPage.svelte") },
  { path: "/traces/services", public: false, load: () => import("./pages/traces/ServicesPage.svelte") },
  { path: "/sources", public: false, load: () => import("./pages/telemetry-sources/SourcesPage.svelte") },
  { path: "/profile", public: false, load: () => import("./pages/profile/ProfilePage.svelte") },
  { path: "/profile/security", public: false, load: () => import("./pages/profile/SecurityPage.svelte") },
  { path: "/profile/sessions", public: false, load: () => import("./pages/profile/SessionsPage.svelte") },
  { path: "/profile/appearance", public: false, load: () => import("./pages/appearance/AppearancePage.svelte") },
  { path: "/settings", public: false, load: () => import("./pages/workspace-settings/WorkspaceGeneralPage.svelte") },
  {
    path: "/settings/projects",
    public: false,
    load: () => import("./pages/workspace-settings/WorkspaceProjectsPage.svelte"),
  },
  {
    path: "/settings/members",
    public: false,
    load: () => import("./pages/workspace-settings/WorkspaceMembersPage.svelte"),
  },
  {
    path: "/settings/privacy",
    public: false,
    load: () => import("./pages/workspace-settings/WorkspacePrivacyPage.svelte"),
  },
  { path: "/settings/api", public: false, load: () => import("./pages/api-tokens/ApiTokensPage.svelte") },
  {
    path: "/settings/danger-zone",
    public: false,
    load: () => import("./pages/workspace-settings/WorkspaceDangerZonePage.svelte"),
  },
  { path: "/admin", public: false, load: () => import("./pages/admin/AdminGeneralPage.svelte") },
  { path: "/admin/users", public: false, load: () => import("./pages/admin/AdminUsersPage.svelte") },
  { path: "/admin/email", public: false, load: () => import("./pages/admin/AdminEmailPage.svelte") },
  { path: "/admin/quotas", public: false, load: () => import("./pages/admin/AdminQuotasPage.svelte") },
  { path: "/admin/storage", public: false, load: () => import("./pages/admin-storage/AdminStoragePage.svelte") },
  { path: "/status/:slug", public: true, load: () => import("./pages/public/PublicStatusPage.svelte") },
  { path: "/invite/:token", public: true, load: () => import("./pages/invite/InvitePage.svelte") },
  { path: "/monitors/:id", public: false, load: () => import("./pages/monitors/MonitorDetailPage.svelte") },
  { path: "/pages/:id", public: false, load: () => import("./pages/pages/PageEditor.svelte") },
  { path: "/incidents/:id", public: false, load: () => import("./pages/incidents/IncidentDetailPage.svelte") },
  { path: "/analytics/:siteId", public: false, load: () => import("./pages/sites/SiteDetail.svelte") },
  { path: "/links/:linkId", public: false, load: () => import("./pages/links/LinkDetailPage.svelte") },
  { path: "/errors/:id", public: false, load: issueDetail, instance: issueInstance },
  { path: "/errors/apps/:id", public: false, load: () => import("./pages/error-apps/ErrorAppDetailPage.svelte") },
  { path: "/traces/services/:service", public: false, load: () => import("./pages/traces/ServicePage.svelte") },
  { path: "/sources/:id", public: false, load: () => import("./pages/telemetry-sources/SourceDetailPage.svelte") },
  { path: "/traces/:traceId", public: false, load: () => import("./pages/traces/TracePage.svelte") },
  { path: "/share/:kind/:slug", public: true, load: () => import("./pages/share/SharePage.svelte") },
  {
    path: "/analytics/:siteId/visitors/:visitorId",
    public: false,
    load: () => import("./pages/sites/VisitorPage.svelte"),
  },
  { path: "/errors/:id/events/:eventId", public: false, load: issueDetail, instance: issueInstance },
  { path: "/errors/replays/:appId/:replayId", public: false, load: () => import("./pages/replays/ReplayPage.svelte") },
];

export function match(pathname: string) {
  const parts = pathname.replace(/\/+$/, "").split("/");
  for (const route of routes) {
    const pattern = route.path === "/" ? [""] : route.path.split("/");
    if (pattern.length !== parts.length) continue;
    const params: Record<string, string> = {};
    if (
      pattern.every((part, i) => {
        if (!part.startsWith(":")) return part === parts[i].toLowerCase();
        try {
          params[part.slice(1)] = decodeURIComponent(parts[i]);
        } catch {
          return false;
        }
        const value = params[part.slice(1)];
        if (part === ":service") return !!value;
        return value !== "." && value !== ".." && !/[/\\?#]/.test(value) && !!value;
      })
    )
      return { ...route, params };
  }
}
