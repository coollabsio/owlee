import type { InsightSite } from "@/lib/api";
import { oneOf } from "@/lib/utils";
export const ranges = [
  { id: "24h", label: "24 hours", seconds: 86_400 },
  { id: "7d", label: "7 days", seconds: 7 * 86_400 },
  { id: "30d", label: "30 days", seconds: 30 * 86_400 },
  { id: "90d", label: "90 days", seconds: 90 * 86_400 },
] as const;
export type RangeId = (typeof ranges)[number]["id"];
export const defaultRange: RangeId = "30d";
export const tabs = [
  { id: "overview", label: "Overview", ranged: true },
  { id: "setup", label: "Setup", ranged: false },
  { id: "realtime", label: "Realtime", ranged: false },
  { id: "events", label: "Events", ranged: true },
  { id: "visitors", label: "Visitors", ranged: true },
  { id: "settings", label: "Settings", ranged: false },
] as const;
export type Tab = (typeof tabs)[number]["id"];
export type SiteView = { tab: Tab | null; range: RangeId };
export function parseView(params: URLSearchParams): SiteView {
  const tab = params.get("tab");
  return {
    tab: tabs.some((item) => item.id === tab) ? (tab as Tab) : null,
    range: oneOf(
      params.get("range"),
      ranges.map((range) => range.id),
      defaultRange,
    ),
  };
}
export function viewSearch(view: SiteView, landing: Tab) {
  const search = new URLSearchParams();
  if (view.tab && view.tab !== landing) search.set("tab", view.tab);
  if (view.range !== defaultRange) search.set("range", view.range);
  return search;
}
export function rangeQuery(range: RangeId) {
  const seconds = ranges.find((item) => item.id === range)!.seconds;
  const to = Math.floor(Date.now() / 1000);
  return `from=${to - seconds}&to=${to}`;
}
export type RealtimeItem = {
  timestamp: number;
  type: string;
  path: string | null;
  country: string | null;
  browser: string | null;
};
export const BREAKDOWN_ROWS = 8;
export type EventRow = { name: string; count: number; visitors: number };
export type VisitorRow = {
  id: string;
  views: number;
  events: number;
  last_seen: number;
};
export type VisitorActivity = {
  timestamp: number;
  type: string;
  path: string | null;
  title: string | null;
};
export const verifyLink = (host: string) =>
  `/domains?add=${encodeURIComponent(host)}`;
export const trackerVariants = [
  {
    id: "html",
    label: "HTML",
    file: "index.html",
    hint: "Paste the tag into the <head> of every page.",
    code: (tag: string) => tag,
  },
  {
    id: "next",
    label: "Next.js",
    file: "app/layout.tsx",
    hint: "Add the Script to the root layout, inside <body>. Client-side navigation counts as page views.",
    code: (_tag: string, site: InsightSite) =>
      `import Script from "next/script";\n\n<Script src="${site.tracker_url}" data-site="${site.public_id}" strategy="afterInteractive" />`,
  },
  {
    id: "other",
    label: "Other frameworks",
    file: undefined,
    hint: "Put the tag in the layout or template that renders <head> on every page, such as a base layout or app.html.",
    code: (tag: string) => tag,
  },
] as const;
export type TrackerVariant = (typeof trackerVariants)[number]["id"];
export function resetWhen(iso: string) {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "00:00 UTC";
  return `${date.toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", timeZone: "UTC" })} UTC`;
}
