<script lang="ts">
  import type { Snippet } from "svelte";
  import { createSubscriber } from "svelte/reactivity";
  import { selectionVersion, subscribeSelection } from "@/lib/selection";
  import { createQuery } from "@tanstack/svelte-query";
  import { api, ApiError, loginPath, type Project } from "@/lib/api";
  import { useMe, workspaceFor, savedProject, session } from "./lib/workspace.svelte";
  import Shell from "./app/Shell/Shell.svelte";
  import Navigate from "./Navigate.svelte";
  let { children, onboarding }: { children: Snippet; onboarding: boolean } = $props();
  const subscribe = createSubscriber(subscribeSelection);
  const me = useMe();
  const workspace = $derived(workspaceFor(me.data));
  const projects = createQuery(() => ({
    queryKey: ["projects", workspace?.id],
    queryFn: () => api<Project[]>("/api/projects"),
    enabled: !!workspace && !onboarding,
  }));
  $effect.pre(() => {
    subscribe();
    selectionVersion();
    session.user = me.data;
    if (!workspace) {
      session.scope = null;
      return;
    }
    const saved = savedProject(workspace.id);
    const project = saved === "all" || !projects.data || projects.data.some((p) => p.id === saved) ? saved : "all";
    session.scope = { workspace, projects: projects.data ?? [], project };
  });
</script>

{#if me.isLoading}
  <div class="grid min-h-svh place-items-center text-sm text-muted-foreground">Opening Owlee…</div>
{:else if me.error instanceof ApiError && me.error.status === 401}
  <Navigate to={loginPath(location.pathname + location.search)} replace />
{:else if me.error}
  <div class="grid min-h-svh place-items-center px-6 text-sm text-destructive">{me.error.message}</div>
{:else if onboarding}
  {@render children()}
{:else if !workspace}
  <Navigate to="/onboarding" replace />
{:else if session.scope?.workspace.id === workspace.id}
  <Shell>{@render children()}</Shell>
{/if}
