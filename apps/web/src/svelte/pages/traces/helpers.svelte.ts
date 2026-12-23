import type { RangeOptions } from "@/lib/logs";
import type { RangeSpec } from "@/lib/logs";
import { writeRange } from "@/lib/logs";
import type { SpanStatus } from "@/lib/traces";
import { setParams } from "@/svelte/lib/router.svelte";
export const STATUS_TONE: Record<SpanStatus, "neutral" | "success" | "error"> =
  {
    unset: "neutral",
    ok: "success",
    error: "error",
  };
export const HELP: [string, string][] = [
  ["checkout", "the span name contains this text"],
  ['"GET /checkout"', "the span name contains this phrase"],
  ["service:api", "a column: service, env, host, trace"],
  ["http.route:/checkout", "an attribute"],
  ["duration:>500ms", "also >=, <, <=; units us, ms, s"],
  ["status:error", "error, ok, or unset"],
  ["kind:server", "server, client, producer, consumer, internal"],
  ["-env:dev", "not"],
  ["a b", "both must match"],
];
export function useUpdateParams() {
  return (change: (next: URLSearchParams) => void, replace = false) => {
    const next = new URLSearchParams(window.location.search);
    change(next);
    setParams(next, { replace });
  };
}
export function withRange(
  path: string,
  range: RangeSpec,
  options: RangeOptions,
) {
  const [base, query = ""] = path.split("?");
  const params = new URLSearchParams(query);
  writeRange(params, range, options);
  const search = params.toString();
  return search ? `${base}?${search}` : base;
}
export const LATENCY_COLORS = {
  p50: "var(--ui-accent)",
  p95: "var(--ui-warning)",
  p99: "var(--ui-error)",
};
