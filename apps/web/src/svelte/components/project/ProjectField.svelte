<script lang="ts">
  import { useWorkspace } from "@/svelte/lib/workspace.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  let { value, onChange, error }: { value: string; onChange: (id: string) => void; error?: string } = $props();
  const { projects } = $derived(useWorkspace());
</script>

{#if projects.length < 2}{:else}
  <Field label="Project" {error}>
    <Select
      aria-label="Project"
      {value}
      options={projects.map((project) => ({ value: project.id, label: project.name }))}
      {onChange}
    />
  </Field>
{/if}
