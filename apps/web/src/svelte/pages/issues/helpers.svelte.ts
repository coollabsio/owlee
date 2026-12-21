import type { SortDirection } from "@/svelte/components/data-table/helpers.svelte";
import type { Issue } from "@/lib/api";
import { oneOf } from "@/lib/utils";
export const statuses = [
  { id: "unresolved", label: "Unresolved" },
  { id: "resolved", label: "Resolved" },
  { id: "ignored", label: "Archived" },
  { id: "all", label: "All" },
] as const;
export const ranges = ["24h", "7d", "14d", "30d"] as const;
export const sorts = [
  "last_seen",
  "age",
  "title",
  "events",
  "users",
  "priority",
] as const;
export type IssueSortKey = (typeof sorts)[number];
export const defaultOrder = (sort: IssueSortKey): SortDirection =>
  sort === "age" || sort === "title" ? "asc" : "desc";
export type Status = (typeof statuses)[number]["id"];
export type Filters = {
  status: Status;
  app: string;
  environment: string;
  since: (typeof ranges)[number];
  q: string;
  sort: IssueSortKey;
  order: "" | SortDirection;
};
export const defaults: Filters = {
  status: "unresolved",
  app: "",
  environment: "",
  since: "14d",
  q: "",
  sort: "last_seen",
  order: "",
};
export function parseFilters(params: URLSearchParams): Filters {
  return {
    status: oneOf(
      params.get("status"),
      statuses.map((item) => item.id),
      defaults.status,
    ),
    app: params.get("app") ?? defaults.app,
    environment: params.get("environment") ?? defaults.environment,
    since: oneOf(params.get("since"), ranges, defaults.since),
    q: params.get("q") ?? defaults.q,
    sort: oneOf(params.get("sort"), sorts, defaults.sort),
    order: oneOf(params.get("order"), ["asc", "desc"] as const, defaults.order),
  };
}
export function filterSearch(filters: Filters) {
  const search = new URLSearchParams();
  for (const key of Object.keys(defaults) as (keyof Filters)[]) {
    if (filters[key] !== defaults[key]) search.set(key, filters[key]);
  }
  return search;
}
export function feedSearch(filters: Filters) {
  const search = new URLSearchParams({
    since: filters.since,
    sort: filters.sort,
  });
  if (filters.order) search.set("order", filters.order);
  if (filters.status !== "all") search.set("status", filters.status);
  if (filters.app) search.set("app_id", filters.app);
  if (filters.environment) search.set("environment", filters.environment);
  if (filters.q) search.set("q", filters.q);
  return search.toString();
}
export type BulkAction = {
  status: Issue["status"];
  label: string;
  highlighted?: boolean;
};
export const resolve: BulkAction = {
  status: "resolved",
  label: "Resolve",
  highlighted: true,
};
export const archive: BulkAction = { status: "ignored", label: "Archive" };
export const reopen: BulkAction = { status: "unresolved", label: "Reopen" };
export const bulkActions: Record<Status, BulkAction[]> = {
  unresolved: [resolve, archive],
  resolved: [reopen],
  ignored: [reopen],
  all: [resolve, archive, reopen],
};
export const DAY_MS = 24 * 60 * 60 * 1000;
export const VIEWS_KEY = "owlee-error-views";
