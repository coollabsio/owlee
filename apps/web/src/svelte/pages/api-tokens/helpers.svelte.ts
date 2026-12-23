import { createQuery } from "@tanstack/svelte-query";
import type { ApiToken } from "@/lib/api";
import { api } from "@/lib/api";
import type { ErrorApp } from "@/lib/api";
import type { TokenExpiry } from "@/lib/api";
import type { TokenResources } from "@/lib/api";
import { useListScope } from "@/svelte/lib/workspace.svelte";
import { useWorkspace } from "@/svelte/lib/workspace.svelte";
export const EXPIRY_OPTIONS: {
  value: string;
  label: string;
  days: TokenExpiry;
}[] = [
  { value: "7", label: "7 days", days: 7 },
  { value: "30", label: "30 days", days: 30 },
  { value: "90", label: "90 days", days: 90 },
  { value: "365", label: "1 year", days: 365 },
  { value: "never", label: "Never", days: null },
];
export function formatDate(iso: string) {
  return new Intl.DateTimeFormat(undefined, { dateStyle: "medium" }).format(
    new Date(iso),
  );
}
export type Issued = { name: string; token: string };
export const isExpired = (token: ApiToken) =>
  token.expires_at !== null && Date.parse(token.expires_at) <= Date.now();
export function useWorkspaceResources() {
  const { projects } = $derived(useWorkspace());
  const scope = $derived(useListScope({ allProjects: true }));
  const apps = createQuery(() => ({
    queryKey: scope.key("apps"),
    queryFn: () => api<ErrorApp[]>(scope.path("/api/error-apps")),
  }));
  return {
    get projects() {
      return projects;
    },
    get apps() {
      return apps.data ?? [];
    },
    get loading() {
      return apps.isPending;
    },
  };
}
export function resourceSummary(
  resources: TokenResources,
  projectNames: Map<string, string>,
  appNames: Map<string, string>,
) {
  if (resources === null) return "All resources";
  const names = [
    ...resources.projects.map(
      (id) => projectNames.get(id) ?? "Deleted project",
    ),
    ...resources.error_apps.map((id) => appNames.get(id) ?? "Deleted app"),
  ];
  return names.join(", ");
}
export const CONFIRM = {
  rotate: {
    label: "Rotate",
    description:
      "The current secret stops working at once. Integrations that use it must get the new token.",
  },
  revoke: {
    label: "Revoke",
    description:
      "Integrations that use this token lose access at once. You cannot undo this.",
  },
} as const;
