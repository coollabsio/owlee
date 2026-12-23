<script lang="ts">
  import { untrack } from "svelte";
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { ApiError, api } from "@/lib/api";
  import type { Project } from "@/lib/api";
  import { useWorkspace } from "@/svelte/lib/workspace.svelte";
  import { projectColors } from "./helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  let { project, onClose }: { project?: Project; onClose: () => void } = $props();
  const client = useQueryClient();
  const { projects } = $derived(useWorkspace());
  let name = $state(untrack(() => project?.name ?? ""));

  let color = $state(untrack(() => project?.color ?? projectColors[projects.length % projectColors.length]));

  const save = createMutation(() => ({
    mutationFn: () =>
      api<Project>(project ? `/api/projects/${project.id}` : "/api/projects", {
        method: project ? "PUT" : "POST",
        body: JSON.stringify({ name: name.trim(), color }),
      }),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["projects"] });
      onClose();
    },
  }));
  const fields = $derived(save.error instanceof ApiError ? (save.error.fields ?? {}) : {});
  function submit(event: Event) {
    event.preventDefault();
    save.mutate();
  }
</script>

<Dialog open title={project ? "Edit project" : "New project"} {onClose}>
  <form class="space-y-4" onsubmit={submit}>
    <Field label="Name" error={fields.name}>
      <Input
        required
        autofocus
        value={name}
        oninput={(event) => (name = event.currentTarget.value)}
        placeholder="Production"
      />
    </Field><Field label="Color" error={fields.color}>
      <div role="radiogroup" aria-label="Color" class="flex flex-wrap gap-2">
        {#each projectColors as swatch}
          <button
            type="button"
            role="radio"
            aria-checked={color === swatch}
            aria-label={swatch}
            onclick={() => (color = swatch)}
            class="size-6 rounded-full border-2 transition-transform hover:scale-110"
            style:background={swatch}
            style:border-color={color === swatch ? "var(--ui-fg)" : "transparent"}
          ></button>
        {/each}
      </div>
    </Field><ErrorText error={Object.keys(fields).length ? null : save.error} />
    <div class="flex justify-end gap-2">
      <Button type="button" onclick={onClose}>Cancel</Button><Button
        type="submit"
        variant="primary"
        disabled={save.isPending || !name.trim()}
      >
        {save.isPending ? "Saving…" : project ? "Save project" : "Create project"}
      </Button>
    </div>
  </form>
</Dialog>
