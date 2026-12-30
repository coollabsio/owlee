<script lang="ts">
  import type { ErrorApp, Project } from "@/lib/api";
  import type { ResourceSelection } from "./helpers.svelte";
  import { toggle } from "./helpers.svelte";
  import Check from "./Check.svelte";
  let {
    projects,
    apps,
    value,
    onChange,
    loading,
  }: {
    projects: Project[];
    apps: ErrorApp[];
    value: ResourceSelection;
    onChange: (value: ResourceSelection) => void;
    loading?: boolean;
  } = $props();
  function setProject(project: string, on: boolean) {
    // The project now covers its apps, so their own entries would only linger as hidden picks.
    const ownApps = new Set(apps.filter((app) => app.projectId === project).map((app) => app.id));
    onChange({
      ...value,
      projects: toggle(value.projects, project, on),
      error_apps: on ? value.error_apps.filter((id) => !ownApps.has(id)) : value.error_apps,
    });
  }
</script>

<div role="group" aria-label="Resources" class="flex flex-col gap-3">
  <Check checked={value.all} onChange={(all) => onChange({ ...value, all })}>
    All projects and apps, including future ones
  </Check>
  {#if !value.all}{#if loading}<p class="text-[0.75rem] text-[var(--ui-fg-faint)]">Loading projects…</p>
    {:else}
      <div class="-mx-1 flex max-h-72 flex-col gap-3 overflow-y-auto px-1">
        {#each projects as project}{const covered = $derived(value.projects.includes(project.id))}{const projectApps =
            $derived(apps.filter((app) => app.projectId === project.id))}
          <div class="flex flex-col gap-2">
            <Check checked={covered} onChange={(on) => setProject(project.id, on)}>
              {project.name}
            </Check>
            {#if projectApps.length}
              <div class="flex flex-col gap-2 pl-6">
                {#each projectApps as app}{#key app.id}<Check
                      checked={covered || value.error_apps.includes(app.id)}
                      disabled={covered}
                      onChange={(on) => onChange({ ...value, error_apps: toggle(value.error_apps, app.id, on) })}
                    >
                      {app.name}
                    </Check>{/key}{/each}
              </div>
            {/if}
          </div>
        {/each}
      </div>
    {/if}
  {/if}
</div>
