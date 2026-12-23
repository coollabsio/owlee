import { ApiError } from "@/lib/api";
import type { PublicPage } from "@/lib/api";
export type Tone = "neutral" | "success" | "warning" | "error" | "info";
export const bannerCopy: Record<
  PublicPage["banner"],
  { title: string; label: string; tone: Tone }
> = {
  operational: {
    title: "All systems operational",
    label: "Operational",
    tone: "success",
  },
  degraded: {
    title: "Degraded performance",
    label: "Degraded",
    tone: "warning",
  },
  partial_outage: {
    title: "Partial system outage",
    label: "Partial outage",
    tone: "warning",
  },
  major_outage: { title: "Major outage", label: "Major outage", tone: "error" },
};
export function tone(state: string): Tone {
  if (
    state === "up" ||
    state === "success" ||
    state === "resolved" ||
    state === "operational"
  )
    return "success";
  if (state === "degraded" || state === "minor" || state === "partial_outage")
    return "warning";
  if (
    state === "down" ||
    state === "failure" ||
    state === "major" ||
    state === "critical" ||
    state === "major_outage"
  )
    return "error";
  if (
    state === "maintenance" ||
    state === "monitoring" ||
    state === "identified"
  )
    return "info";
  return "neutral";
}
export const notFound = (error: unknown) =>
  error instanceof ApiError && error.status === 404;
