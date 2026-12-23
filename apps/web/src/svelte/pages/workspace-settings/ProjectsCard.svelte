<script lang="ts">
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { Project } from "@/lib/api";
  import { useCanEdit, useWorkspace } from "@/svelte/lib/workspace.svelte";
  import ProjectDot from "@/svelte/components/project/ProjectDot.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import ProjectDialog from "./ProjectDialog.svelte";

  const client = useQueryClient();
  const { projects } = $derived(useWorkspace());
  const canEdit = $derived(useCanEdit());
  let editing = $state<Project | null>(null);

  let creating = $state(false);

  const remove = createMutation(() => ({
    mutationFn: (id: string) => api(`/api/projects/${id}`, { method: "DELETE" }),
    onSuccess: () => client.invalidateQueries({ queryKey: ["projects"] }),
  }));
</script>

<div>
  {#snippet cardActions()}
    <Button variant="primary" onclick={() => (creating = true)}>New project</Button>
  {/snippet}
  <LayerCard
    title="Projects"
    info="Monitors, pages, incidents, apps, sites, and links each belong to one project. Notification channels and link domains are shared by the whole workspace."
    actions={canEdit ? cardActions : undefined}
    flush
  >
    <ul class="divide-y divide-[var(--ui-divider)]">
      {#each projects as project (project.id)}
        <li class="flex items-center gap-3 px-4 py-2.5">
          <ProjectDot color={project.color} /><span class="min-w-0 flex-1 truncate text-[13px] text-[var(--ui-fg)]">
            {project.name}
          </span>{#if canEdit}<span class="flex shrink-0 gap-2">
              <Button size="sm" onclick={() => (editing = project)}>Edit</Button><Button
                size="sm"
                variant="danger"
                title={projects.length === 1 ? "A workspace keeps at least one project" : undefined}
                disabled={projects.length === 1 || (remove.isPending && remove.variables === project.id)}
                onclick={() => remove.mutate(project.id)}
              >
                Delete
              </Button>
            </span>{/if}
        </li>
      {/each}
    </ul>
    {#if remove.error}
      <div class="px-4 pb-3"><ErrorText error={remove.error} /></div>
    {/if}
  </LayerCard>
  {#if creating}
    <ProjectDialog onClose={() => (creating = false)} />
  {/if}
  {#if editing}
    <ProjectDialog project={editing} onClose={() => (editing = null)} />
  {/if}
</div>
