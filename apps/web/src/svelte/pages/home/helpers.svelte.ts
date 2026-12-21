import type { Dashboard } from "@/lib/api";
import type { TelemetrySource } from "@/lib/logs";
export function tone(
  state: string,
): "success" | "warning" | "error" | "neutral" | "info" {
  if (state === "up" || state === "operational" || state === "resolved")
    return "success";
  if (state === "degraded" || state === "partial_outage" || state === "minor")
    return "warning";
  if (
    state === "down" ||
    state === "major_outage" ||
    state === "major" ||
    state === "critical" ||
    state === "fatal"
  )
    return "error";
  if (
    state === "investigating" ||
    state === "identified" ||
    state === "monitoring"
  )
    return "info";
  return "neutral";
}
export type ProductId = "status" | "errors" | "observability" | "analytics";
export const setup: Record<
  ProductId,
  { title: string; text: string; actions: { to: string; label: string }[] }
> = {
  status: {
    title: "Uptime monitoring",
    text: "Get an alert when a site or service goes down, and publish a status page.",
    actions: [{ to: "/monitors", label: "Create a monitor" }],
  },
  errors: {
    title: "Error tracking",
    text: "Collect exceptions from your apps, grouped into issues.",
    actions: [{ to: "/errors/apps", label: "Connect an app" }],
  },
  observability: {
    title: "Logs and traces",
    text: "Search logs and follow traces sent from OpenTelemetry SDKs and Collectors.",
    actions: [{ to: "/sources", label: "Create a source" }],
  },
  analytics: {
    title: "Web analytics",
    text: "Cookieless visitor stats and short links for your sites.",
    actions: [
      { to: "/analytics", label: "Add a site" },
      { to: "/links", label: "Create a short link" },
    ],
  },
};
export function inUse(
  data: Dashboard,
  sources: TelemetrySource[],
): Record<ProductId, boolean> {
  const { up, down, degraded, pending, paused } = data.monitors;
  return {
    status:
      up + down + degraded + pending + paused > 0 ||
      data.pages.length > 0 ||
      data.incidents.open > 0,
    errors: data.errors.apps > 0,
    observability: sources.length > 0,
    analytics: data.analytics.sites > 0 || data.analytics.links > 0,
  };
}
export function resetWhen(iso: string) {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "00:00 UTC";
  return `${date.toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", timeZone: "UTC" })} UTC`;
}
export function summary(data: Dashboard) {
  const { up, down, degraded, pending, paused } = data.monitors;
  const active = up + down + degraded + pending;
  if (active === 0 && paused === 0)
    return { tone: "neutral" as const, title: "No monitors" };
  if (down > 0 && down === active)
    return { tone: "error" as const, title: "Major outage" };
  if (down > 0) return { tone: "warning" as const, title: "Partial outage" };
  if (degraded > 0) return { tone: "warning" as const, title: "Degraded" };
  if (pending > 0 && up === 0)
    return { tone: "neutral" as const, title: "Waiting for checks" };
  return { tone: "success" as const, title: "All up" };
}
