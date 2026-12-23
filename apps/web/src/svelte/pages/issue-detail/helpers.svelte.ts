import type { ExceptionInfo } from "@/lib/api";
import type { Issue } from "@/lib/api";
import type { NormalizedEvent } from "@/lib/api";
import { TRACE_ID } from "@/lib/logs";
import { oneOf } from "@/lib/utils";
export type IssueLocationState = { listSearch: string };
export const ranges = ["24h", "7d", "14d", "30d"] as const;
export const tabs = [
  { id: "event", label: "Event" },
  { id: "events", label: "Events" },
] as const;
export type View = {
  range: (typeof ranges)[number];
  environment: string;
  q: string;
  tab: (typeof tabs)[number]["id"];
};
export const defaults: View = {
  range: "14d",
  environment: "",
  q: "",
  tab: "event",
};
export function parseView(params: URLSearchParams): View {
  return {
    range: oneOf(params.get("range"), ranges, defaults.range),
    environment: params.get("environment") ?? defaults.environment,
    q: params.get("q") ?? defaults.q,
    tab: oneOf(
      params.get("tab"),
      tabs.map((item) => item.id),
      defaults.tab,
    ),
  };
}
export function viewSearch(view: View) {
  const search = new URLSearchParams();
  for (const key of Object.keys(defaults) as (keyof View)[]) {
    if (view[key] !== defaults[key]) search.set(key, view[key]);
  }
  return search;
}
export type StatusAction = {
  status: Issue["status"];
  label: string;
  pending: string;
  highlighted?: boolean;
};
export const resolve: StatusAction = {
  status: "resolved",
  label: "Resolve",
  pending: "Resolving…",
  highlighted: true,
};
export const archive: StatusAction = {
  status: "ignored",
  label: "Archive",
  pending: "Archiving…",
};
export const statusActions: Record<Issue["status"], StatusAction[]> = {
  unresolved: [resolve, archive],
  resolved: [
    { status: "unresolved", label: "Reopen", pending: "Reopening…" },
    archive,
  ],
  ignored: [
    resolve,
    { status: "unresolved", label: "Unarchive", pending: "Unarchiving…" },
  ],
};
export const sections = [
  { key: "stack", label: "Stack trace" },
  { key: "highlights", label: "Highlights" },
  { key: "breadcrumbs", label: "Breadcrumbs" },
  { key: "tags", label: "Tags" },
  { key: "context", label: "Context" },
  { key: "raw", label: "Raw JSON" },
] as const;
export type SectionKey = (typeof sections)[number]["key"];

export function stackText(exceptions: ExceptionInfo[]) {
  return exceptions
    .map((exception) => {
      const head = `${exception.type || "Error"}: ${exception.value || ""}`;
      const frames = [...exception.frames].reverse().map((frame) => {
        const where =
          frame.filename || frame.absPath || frame.module || "unknown";
        return `    at ${frame.function || "<anonymous>"} (${where}:${frame.lineno ?? "?"})`;
      });
      return [head, ...frames].join("\n");
    })
    .join("\n\n");
}
export function traceIdOf(event: NormalizedEvent) {
  const id = record(event.contexts.trace).trace_id;
  return id && TRACE_ID.test(id) ? id.toLowerCase() : null;
}
export function record(value: unknown): Record<string, string> {
  if (!value || typeof value !== "object" || Array.isArray(value)) return {};
  return Object.fromEntries(
    Object.entries(value as Record<string, unknown>)
      .filter(([, item]) => item != null && typeof item !== "object")
      .map(([key, item]) => [key, String(item)]),
  );
}
export function stringField(
  value: Record<string, unknown> | undefined,
  key: string,
) {
  const item = value?.[key];
  return typeof item === "string" ? item : "";
}
