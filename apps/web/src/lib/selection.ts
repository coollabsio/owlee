import type { Project, User, UserWorkspace, WorkspaceRole } from "@/lib/api";
import { queryClient } from "@/lib/query-client";

const workspaceKey = "owlee:workspace";
const projectKey = (workspaceId: string) => `owlee:project:${workspaceId}`;

/** `all`, or the id of one project in the current workspace. */
export type ProjectFilter = "all" | (string & {});

// A `?workspace=` link picks the workspace once; after that it is the saved choice,
// so switching later is not overridden by a stale query string.
const linked = new URLSearchParams(window.location.search).get("workspace");
if (linked) {
  localStorage.setItem(workspaceKey, linked);
  const url = new URL(window.location.href);
  url.searchParams.delete("workspace");
  window.history.replaceState(window.history.state, "", url);
}

// Per tab: localStorage is shared, so another tab's switch must not move this tab's requests.
// localStorage only seeds a new tab.
let tabWorkspace = localStorage.getItem(workspaceKey);

const listeners = new Set<() => void>();
let version = 0;
let workspaceGeneration = 0;

function changed() {
  version += 1;
  for (const listener of listeners) listener();
}

export function subscribeSelection(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

export const selectionVersion = () => version;
/** Changes only when the workspace changes; a project pick keeps the mounted pages. */
export const workspaceVersion = () => workspaceGeneration;

/** The saved workspace when the user is still a member, else their first one. */
export function workspaceFor(me: User | undefined): UserWorkspace | null {
  const workspaces = me?.workspaces ?? [];
  return workspaces.find((workspace) => workspace.id === tabWorkspace) ?? workspaces[0] ?? null;
}

/** For the `X-Owlee-Workspace` header; reads the cached `me`. */
export function currentWorkspaceId() {
  return workspaceFor(queryClient.getQueryData<User>(["me"]))?.id ?? null;
}

/** Every cached record belongs to the old workspace, so the cache is dropped. */
export function switchWorkspace(id: string) {
  tabWorkspace = id;
  localStorage.setItem(workspaceKey, id);
  resetWorkspace();
}

/** After leaving or deleting the current workspace: refetch `me` and fall back to another one. */
export function resetWorkspace() {
  queryClient.clear();
  workspaceGeneration += 1;
  changed();
}

export function savedProject(workspaceId: string): ProjectFilter {
  return localStorage.getItem(projectKey(workspaceId)) ?? "all";
}

export function selectProject(workspaceId: string, project: ProjectFilter) {
  localStorage.setItem(projectKey(workspaceId), project);
  changed();
}

export const workspaceRoleLabel: Record<WorkspaceRole, string> = { owner: "Owner", admin: "Admin", member: "Member" };

export type WorkspaceScope = {
  workspace: UserWorkspace;
  projects: Project[];
  project: ProjectFilter;
};

export function withProject(path: string, project: ProjectFilter) {
  if (project === "all") return path;
  return `${path}${path.includes("?") ? "&" : "?"}project=${encodeURIComponent(project)}`;
}
