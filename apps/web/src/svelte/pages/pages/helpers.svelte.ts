import { createQuery } from "@tanstack/svelte-query";
import { api } from "@/lib/api";
import type { Monitor } from "@/lib/api";
import { useListScope } from "@/svelte/lib/workspace.svelte";
export function useAllMonitors() {
  const workspaceWide = $derived(useListScope({ allProjects: true }));
  return createQuery(() => ({
    queryKey: workspaceWide.key("monitors"),
    queryFn: () => api<Monitor[]>(workspaceWide.path("/api/monitors")),
  }));
}
