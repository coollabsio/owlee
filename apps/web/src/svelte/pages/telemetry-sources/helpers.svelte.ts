import { createQuery } from "@tanstack/svelte-query";
import { api } from "@/lib/api";
import type { IntakeCounts } from "@/lib/api";
import type { TelemetrySource } from "@/lib/logs";
import { useListScope } from "@/svelte/lib/workspace.svelte";
export type Issued = { id: string; name: string; token: string };
export const sourcePath = (id: string) => `/sources/${id}`;
export function useSources(allProjects: () => boolean) {
  const scope = $derived(useListScope({ allProjects: allProjects() }));
  return createQuery(() => ({
    queryKey: scope.key("telemetry-sources"),
    queryFn: () => api<TelemetrySource[]>(scope.path("/api/telemetry-sources")),
  }));
}
export const patchSource = (
  id: string,
  body: { name?: string; dailyQuota?: number | null },
) =>
  api<TelemetrySource>(`/api/telemetry-sources/${id}`, {
    method: "PATCH",
    body: JSON.stringify(body),
  });
export const quotaLabel = (source: TelemetrySource) =>
  source.dailyQuota === null
    ? "Instance default"
    : `${source.dailyQuota.toLocaleString()} / day`;
export function intakeLine(intake: IntakeCounts) {
  if (intake.stored === 0 && intake.dropped === 0) return "none";
  return intake.dropped
    ? `${intake.stored.toLocaleString()} stored, ${intake.dropped.toLocaleString()} dropped`
    : `${intake.stored.toLocaleString()} stored`;
}
