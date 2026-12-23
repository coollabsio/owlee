<script lang="ts">
  import { useWorkspace } from "@/svelte/lib/workspace.svelte";
  import ProjectDot from "./ProjectDot.svelte";
  let { id }: { id: string } = $props();
  const { projects, project } = $derived(useWorkspace());
  const owner = $derived(projects.find((candidate) => candidate.id === id));
</script>

{#if project !== "all" || projects.length < 2 || !owner}{:else}<span
    class="project-tag"
    title={`Project ${owner.name}`}
  >
    <ProjectDot color={owner.color} /><span class="truncate">{owner.name}</span>
  </span>{/if}
