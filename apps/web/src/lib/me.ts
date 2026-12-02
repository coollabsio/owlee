import { useQuery } from "@tanstack/react-query";
import { useMemo } from "react";
import { api, type User } from "@/lib/api";
import type { Access } from "@/app/nav";
import { useWorkspace } from "@/lib/workspace";

type UpdateStatus = {
  current_version: string;
  latest_version: string | null;
  release_url: string | null;
};

/** A newer Owlee release, when the server found one. Call it only for installation admins. */
export function useUpdateStatus() {
  return useQuery({
    queryKey: ["admin-update"],
    queryFn: () => api<UpdateStatus>("/api/admin/update"),
    // The server asks the CDN at most once a day, so an hour here keeps the requests few.
    staleTime: 60 * 60 * 1000,
    retry: false,
  });
}

export function useMe() {
  return useQuery({ queryKey: ["me"], queryFn: () => api<User>("/api/auth/me") });
}

// Members are read-only; the server enforces it, this only hides controls that would 403.
export function useCanEdit() {
  const { role } = useWorkspace().workspace;
  return role === "owner" || role === "admin";
}

export function useAccess(): Access {
  const me = useMe().data;
  const editor = useCanEdit();
  const owner = useWorkspace().workspace.role === "owner";
  const root = me?.root === true;
  const admin = root || me?.installation_admin === true;
  return useMemo(() => ({ editor, owner, admin, root }), [editor, owner, admin, root]);
}
