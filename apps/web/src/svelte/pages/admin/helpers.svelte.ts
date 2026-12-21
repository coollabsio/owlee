import { createQuery } from "@tanstack/svelte-query";
import { api } from "@/lib/api";
import type { AdminUser } from "@/lib/api";
import type { InstanceSettings } from "@/lib/api";
export function useInstanceSettings(enabled: () => boolean) {
  return createQuery(() => ({
    queryKey: ["instance-settings"],
    queryFn: () => api<InstanceSettings>("/api/admin/settings"),
    enabled: enabled(),
  }));
}
export const DAY = 24 * 60 * 60 * 1000;
export type UserAction = {
  kind: "demote" | "disable" | "delete" | "password";
  user: AdminUser;
};
