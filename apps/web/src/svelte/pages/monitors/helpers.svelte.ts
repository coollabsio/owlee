import { createQuery } from "@tanstack/svelte-query";
import type { SortState } from "@/svelte/components/data-table/helpers.svelte";
import type { Agent } from "@/lib/api";
import { api } from "@/lib/api";
import type { Assertion } from "@/lib/api";
import type { Monitor } from "@/lib/api";
import type { Check } from "@/lib/api";
import type { MonitorDetail } from "@/lib/api";
import { checkNumbers, hostOf } from "@/lib/monitor-target";
import { inferType } from "@/lib/monitor-target";
import type { JobType } from "@/lib/monitor-target";
import { normalizeTarget } from "@/lib/monitor-target";
import { heartbeatKey } from "@/lib/heartbeat";
import { useListScope } from "@/svelte/lib/workspace.svelte";
import { oneOf } from "@/lib/utils";
export type Draft = {
  name: string;
  /** Until the user types a name, it follows the host. */
  name_edited: boolean;
  description: string;
  job_type: JobType;
  /** Until the user picks a type, it follows the URL. */
  type_edited: boolean;
  url: string;
  method: string;
  interval_seconds: string;
  timeout_seconds: string;
  expected_status: string;
  degraded_after_ms: string;
  failure_threshold: string;
  grace_seconds: string;
  slug: string;
  environment: string;
  schedule: "interval" | "crontab";
  crontab: string;
  timezone: string;
  max_runtime_seconds: string;
  body_contains: string;
  /** Days before the TLS certificate expires at which the check fails. Blank = no check. */
  certificate_days: string;
  /** `saved` rows have a value on the server. A blank value keeps it. */
  headers: { name: string; value: string; saved: boolean }[];
  /** Blank keeps the saved body unless `clear_body` is set. */
  body: string;
  clear_body: boolean;
  active: boolean;
};
export const emptyDraft: Draft = {
  name: "",
  name_edited: false,
  description: "",
  job_type: "http",
  type_edited: false,
  url: "",
  method: "GET",
  interval_seconds: "60",
  timeout_seconds: "30",
  expected_status: "",
  degraded_after_ms: "",
  failure_threshold: "3",
  grace_seconds: "300",
  slug: "",
  environment: "production",
  schedule: "interval",
  crontab: "",
  timezone: "UTC",
  max_runtime_seconds: "1800",
  body_contains: "",
  certificate_days: "",
  headers: [],
  body: "",
  clear_body: false,
  active: true,
};
export function draftFrom(monitor: Monitor): Draft {
  const body = monitor.assertions.find(
    (assertion) =>
      assertion.type === "body" && assertion.compare === "contains",
  );
  const certificate = monitor.assertions.find(
    (assertion) =>
      assertion.type === "certificate" && assertion.compare === "gte",
  );
  return {
    name: monitor.name,
    name_edited: true,
    description: monitor.description,
    job_type: monitor.job_type,
    type_edited: true,
    url: monitor.url,
    method: monitor.method,
    interval_seconds: String(monitor.interval_seconds),
    timeout_seconds: String(Math.round(monitor.timeout_ms / 1000)),
    expected_status:
      monitor.expected_status == null ? "" : String(monitor.expected_status),
    degraded_after_ms:
      monitor.degraded_after_ms == null
        ? ""
        : String(monitor.degraded_after_ms),
    failure_threshold: String(monitor.failure_threshold),
    grace_seconds: String(monitor.grace_seconds ?? 300),
    slug: monitor.slug ?? "",
    environment: monitor.environment ?? "production",
    schedule: monitor.crontab ? "crontab" : "interval",
    crontab: monitor.crontab ?? "",
    timezone: monitor.timezone || "UTC",
    max_runtime_seconds: String(monitor.max_runtime_seconds ?? 1800),
    body_contains: typeof body?.target === "string" ? body.target : "",
    certificate_days:
      typeof certificate?.target === "number" ? String(certificate.target) : "",
    headers: monitor.headers.map((header) => ({
      name: header.name,
      value: "",
      saved: header.has_value,
    })),
    body: "",
    clear_body: false,
    active: monitor.active,
  };
}
export function resolved(draft: Draft) {
  const job_type = draft.type_edited || draft.job_type === "heartbeat" ? draft.job_type : inferType(draft.url);
  const url = normalizeTarget(job_type, draft.url);
  return {
    job_type,
    url,
    name: draft.name_edited || job_type === "heartbeat" ? draft.name : hostOf(job_type, url),
  };
}
function heartbeatPayload(draft: Draft) {
  const numbers = {
    grace_seconds: Number(draft.grace_seconds),
    max_runtime_seconds: Number(draft.max_runtime_seconds),
  };
  checkNumbers({ ...numbers, failure_threshold: Number(draft.failure_threshold) });
  return {
    ...numbers,
    slug: draft.slug,
    environment: draft.environment,
    crontab: draft.schedule === "crontab" ? draft.crontab : "",
    timezone: draft.timezone,
  };
}
export function payload(draft: Draft) {
  const { job_type, url, name } = resolved(draft);
  const http = job_type === "http";
  const certificate_days =
    http && url.startsWith("https://") && draft.certificate_days.trim()
      ? Number(draft.certificate_days)
      : null;
  const numbers = {
    timeout_ms: Number(draft.timeout_seconds) * 1000,
    expected_status: draft.expected_status
      ? Number(draft.expected_status)
      : null,
    degraded_after_ms: draft.degraded_after_ms
      ? Number(draft.degraded_after_ms)
      : null,
    failure_threshold: Number(draft.failure_threshold),
  };
  // The form hides the expected status of a TCP monitor.
  checkNumbers({
    ...numbers,
    expected_status: http ? numbers.expected_status : null,
    certificate_days,
  });
  const assertions: Assertion[] = [];
  if (http && draft.body_contains.trim()) {
    assertions.push({
      type: "body",
      compare: "contains",
      target: draft.body_contains.trim(),
    });
  }
  if (certificate_days !== null) {
    assertions.push({
      type: "certificate",
      compare: "gte",
      target: certificate_days,
    });
  }
  return {
    name,
    description: draft.description,
    job_type,
    url,
    method: draft.method,
    interval_seconds: Number(draft.interval_seconds),
    ...numbers,
    assertions,
    follow_redirects: true,
    active: draft.active,
    headers: draft.headers
      .filter((header) => header.name.trim())
      .map(({ name, value }) => ({ name, value })),
    body: draft.body,
    clear_body: draft.clear_body,
    ...(job_type === "heartbeat" ? heartbeatPayload(draft) : {}),
  };
}
export type ShownState = Monitor["state"] | "paused";
export type Tone = "neutral" | "success" | "warning" | "error";
export function shownState(monitor: Monitor): ShownState {
  return monitor.active ? monitor.state : "paused";
}
export const stateRank: Record<ShownState, number> = {
  down: 0,
  degraded: 1,
  pending: 2,
  up: 3,
  paused: 4,
};
export const stateTone: Record<ShownState, Tone> = {
  down: "error",
  degraded: "warning",
  pending: "neutral",
  up: "success",
  paused: "neutral",
};
export const checkTone: Record<string, Tone | "info"> = {
  success: "success",
  failure: "error",
  degraded: "warning",
};
export function epoch(value: string | null) {
  return value ? Date.parse(value) : null;
}
export const tabs = [
  { id: "all", label: "All" },
  { id: "down", label: "Down" },
  { id: "degraded", label: "Degraded" },
  { id: "up", label: "Up" },
  { id: "paused", label: "Paused" },
] as const;
export type Tab = (typeof tabs)[number]["id"];
export const sortKeys = ["name", "state", "today", "month", "checked"] as const;
export type SortKey = (typeof sortKeys)[number];
export const defaultSort = { key: "state", direction: "asc" } as const;
export function parseSort(
  value: string | null,
): NonNullable<SortState<SortKey>> {
  const desc = value?.startsWith("-") ?? false;
  const key = oneOf(desc ? value!.slice(1) : value, sortKeys, defaultSort.key);
  return { key, direction: desc ? "desc" : "asc" };
}
export type ListView = {
  q: string;
  state: Tab;
  sort: NonNullable<SortState<SortKey>>;
};
export function parseView(params: URLSearchParams): ListView {
  return {
    q: params.get("q") ?? "",
    state: oneOf(
      params.get("state"),
      tabs.map((tab) => tab.id),
      "all",
    ),
    sort: parseSort(params.get("sort")),
  };
}
export function listSearch(view: ListView) {
  const search = new URLSearchParams();
  if (view.q) search.set("q", view.q);
  if (view.state !== "all") search.set("state", view.state);
  if (
    view.sort.key !== defaultSort.key ||
    view.sort.direction !== defaultSort.direction
  ) {
    search.set(
      "sort",
      `${view.sort.direction === "desc" ? "-" : ""}${view.sort.key}`,
    );
  }
  return search;
}
export const checksPerPage = 20;
export function regionLabel(check: Check) {
  return check.region === "local" ? "This server" : check.region;
}
export type MonitorIncident = MonitorDetail["incidents"][number];
export const statePhrase: Record<ShownState, string> = {
  up: "Up",
  down: "Down",
  degraded: "Degraded",
  pending: "Pending",
  paused: "Paused",
};
export function isProblem(status: string) {
  return status === "failure" || status === "degraded";
}
export function ms(value: number | undefined) {
  return value == null ? "-" : `${value} ms`;
}
export const linkClass =
  "font-medium text-[var(--ui-fg)] underline-offset-2 hover:underline";
export const smallButton = "button h-7 px-2 text-xs";
export function useMonitorLabel() {
  const scope = $derived(useListScope({ allProjects: true }));
  const agents = createQuery(() => ({
    queryKey: scope.key("agents"),
    queryFn: () => api<Agent[]>(scope.path("/api/agents")),
  }));
  return (monitor: Monitor) => {
    const base =
      monitor.job_type === "heartbeat"
        ? `HEARTBEAT · ${heartbeatKey(monitor)}`
        : `${monitor.check_type.toUpperCase()} · ${monitor.url}`;
    if (!monitor.agent_id) return base;
    const agent =
      agents.data?.find((agent) => agent.id === monitor.agent_id)?.name ??
      "unknown";
    return `${base} · agent ${agent}`;
  };
}
export const probeTypes: { value: JobType; label: string }[] = [
  { value: "http", label: "HTTP" },
  { value: "tcp", label: "TCP" },
];
export const schedules: { value: Draft["schedule"]; label: string }[] = [
  { value: "interval", label: "Interval" },
  { value: "crontab", label: "Crontab" },
];
export const methods = ["GET", "POST", "HEAD", "PUT", "PATCH", "DELETE"].map(
  (method) => ({
    value: method,
    label: method,
  }),
);
export const advancedFields = [
  "method",
  "headers",
  "body",
  "expected_status",
  "timeout_ms",
  "degraded_after_ms",
  "failure_threshold",
  "slug",
  "environment",
  "max_runtime_seconds",
  "assertions",
  "certificate_days",
  "description",
];
