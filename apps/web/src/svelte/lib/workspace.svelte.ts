import { createQuery } from "@tanstack/svelte-query";
import { api, type User } from "@/lib/api";
import { withProject, type WorkspaceScope } from "@/lib/selection";
export * from "@/lib/selection";

export const session = $state<{ scope: WorkspaceScope | null; user?: User }>({ scope: null });
export function useWorkspace() {
  if (!session.scope) throw new Error("Missing workspace");
  return session.scope;
}
export function useListScope({ allProjects = false } = {}) {
  const { workspace, project } = useWorkspace();
  const filter = allProjects ? "all" : project;
  return {
    key: (name: string, ...rest: unknown[]) => [name, workspace.id, filter, ...rest],
    path: (path: string) => withProject(path, filter),
  };
}
export function useCanEdit() {
  const { role } = useWorkspace().workspace;
  return role === "owner" || role === "admin";
}
export function useAccess() {
  const root = session.user?.root === true;
  return {
    root,
    admin: root || session.user?.installation_admin === true,
    editor: useCanEdit(),
    owner: useWorkspace().workspace.role === "owner",
  };
}
export function useMe() {
  return createQuery(() => ({ queryKey: ["me"], queryFn: () => api<User>("/api/auth/me") }));
}
type UpdateStatus = {
  current_version: string;
  latest_version: string | null;
  release_url: string | null;
};

/** A newer Owlee release, when the server found one. Call it only for installation admins. */
export function useUpdateStatus() {
  return createQuery(() => ({
    queryKey: ["admin-update"],
    queryFn: () => api<UpdateStatus>("/api/admin/update"),
    // The server asks the CDN at most once a day, so an hour here keeps the requests few.
    staleTime: 60 * 60 * 1000,
    retry: false,
  }));
}

export function defaultProject() {
  const { project, projects } = useWorkspace();
  return project === "all" ? (projects[0]?.id ?? "") : project;
}
