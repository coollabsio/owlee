import { createContext, useContext, useState, useSyncExternalStore } from "react";
import { selectionVersion, subscribeSelection, withProject, type WorkspaceScope } from "@/lib/selection";
export * from "@/lib/selection";

export function useSelectionVersion() {
  return useSyncExternalStore(subscribeSelection, selectionVersion);
}

export const WorkspaceContext = createContext<WorkspaceScope | null>(null);

/** Only inside the signed-in shell, where `RequireWorkspace` provides it. */
export function useWorkspace(): WorkspaceScope {
  const scope = useContext(WorkspaceContext);
  if (!scope) throw new Error("useWorkspace outside RequireWorkspace");
  return scope;
}

/**
 * Query key and URL for a list of project-owned records. The key starts with
 * `name`, so `invalidateQueries({ queryKey: [name] })` still matches it.
 * `allProjects` lists the whole workspace, for pickers that may cross projects.
 */
export function useListScope({ allProjects = false } = {}) {
  const { workspace, project: current } = useWorkspace();
  const project = allProjects ? "all" : current;
  return {
    key: (name: string, ...rest: unknown[]) => [name, workspace.id, project, ...rest],
    path: (path: string) => withProject(path, project),
  };
}

/**
 * The project a create form submits: the user's pick, else the current project, else the first.
 * Derived on each render, so it follows a project switch and a late projects load.
 */
export function useProjectChoice() {
  const { projects, project } = useWorkspace();
  const [picked, setPicked] = useState<string | null>(null);
  const fallback = project === "all" ? (projects[0]?.id ?? "") : project;
  return [picked ?? fallback, setPicked] as const;
}
