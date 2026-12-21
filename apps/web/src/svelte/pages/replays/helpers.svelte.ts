import { createQueries } from "@tanstack/svelte-query";
import { api } from "@/lib/api";
import type { RrwebEvent } from "@/lib/replay";
import type { TimelineItem } from "@/lib/replay";
export const iso = (ms: number) => new Date(ms).toISOString();
export const replayPath = (row: { appId: string; id: string }) =>
  `/errors/replays/${row.appId}/${row.id}`;
export const filterKeys = ["app", "url", "release", "environment"] as const;
export function useSegments(base: () => string, segments: () => number[]) {
  return createQueries(() => ({
    queries: segments().map((segment) => ({
      queryKey: ["replay-segment", base(), segment],
      queryFn: () => api<RrwebEvent[]>(`${base()}/segments/${segment}`),
      staleTime: Infinity,
    })),
    combine: readySegments,
  }));
}
export function readySegments(
  results: { data?: RrwebEvent[]; error: unknown }[],
) {
  const firstMissing = results.findIndex((result) => !result.data);
  const ready = (
    firstMissing === -1 ? results : results.slice(0, firstMissing)
  ).map((result) => result.data!);
  return {
    ready,
    error: results.find((result) => result.error)?.error ?? null,
    loading: firstMissing !== -1,
  };
}
export type Seek = { timeMs: number; key: number };
export const kindLabel: Record<TimelineItem["kind"], string> = {
  error: "Error",
  breadcrumb: "Event",
  navigation: "Page",
};
