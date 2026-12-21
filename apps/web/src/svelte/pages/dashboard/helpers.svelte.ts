import type { Overview } from "@/lib/api";
export function tone(
  state: string,
): "success" | "warning" | "error" | "neutral" | "info" {
  if (state === "up" || state === "resolved" || state === "success")
    return "success";
  if (state === "degraded" || state === "minor" || state === "partial_outage")
    return "warning";
  if (
    state === "down" ||
    state === "failure" ||
    state === "major" ||
    state === "critical"
  )
    return "error";
  if (
    state === "identified" ||
    state === "monitoring" ||
    state === "investigating"
  )
    return "info";
  return "neutral";
}
export type OverviewMonitor = Overview["monitors"][number];
