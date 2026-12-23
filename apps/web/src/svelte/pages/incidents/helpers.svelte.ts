import { createMutation } from "@tanstack/svelte-query";
import { useQueryClient } from "@tanstack/svelte-query";
import { ApiError } from "@/lib/api";
import { api } from "@/lib/api";
import type { Incident } from "@/lib/api";
import { stateLabel } from "@/lib/utils";
export const statuses = [
  "investigating",
  "identified",
  "monitoring",
  "resolved",
].map((item) => ({
  value: item,
  label: stateLabel[item],
}));
export const impacts = ["none", "minor", "major", "critical"].map((item) => ({
  value: item,
  label: stateLabel[item],
}));
export function impactTone(impact: string) {
  return impact === "critical" || impact === "major"
    ? "error"
    : impact === "minor"
      ? "warning"
      : "neutral";
}
export function statusTone(status: string) {
  return status === "resolved"
    ? "success"
    : status === "investigating"
      ? "warning"
      : "info";
}
export function useSaveIncident(path: () => string, onDone: () => void) {
  const client = useQueryClient();
  let fields = $state<Record<string, string>>({});
  const save = createMutation(() => ({
    mutationFn: (body: object) =>
      api<Incident>(path(), { method: "PUT", body: JSON.stringify(body) }),
    onSuccess: async (incident) => {
      client.setQueryData(["incident", incident.id], incident);
      await client.invalidateQueries({ queryKey: ["incidents"] });
      onDone();
    },
    onError: (error) =>
      (fields = error instanceof ApiError ? (error.fields ?? {}) : {}),
  }));
  return {
    save,
    get fields() {
      return fields;
    },
  };
}
