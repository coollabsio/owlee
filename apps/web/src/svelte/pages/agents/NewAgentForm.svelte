<script lang="ts">
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { ApiError, createAgent } from "@/lib/api";
  import type { CreatedAgent } from "@/lib/api";
  import { defaultProject } from "@/svelte/lib/workspace.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import ProjectField from "@/svelte/components/project/ProjectField.svelte";
  let { onCreated }: { onCreated: (agent: CreatedAgent) => void } = $props();
  const client = useQueryClient();
  let name = $state("");

  let pickedProject = $state<string | null>(null);
  const projectId = $derived(pickedProject ?? defaultProject());
  let fields = $state<Record<string, string>>({});

  const save = createMutation(() => ({
    mutationFn: () => createAgent({ name, project_id: projectId }),
    onSuccess: async (agent) => {
      onCreated(agent);
      await client.invalidateQueries({ queryKey: ["agents"] });
    },
    onError: (error) => (fields = error instanceof ApiError ? (error.fields ?? {}) : {}),
  }));
  function submit(event: Event) {
    event.preventDefault();
    fields = {};
    save.mutate();
  }
</script>

<form class="flex flex-col gap-4" onsubmit={submit}>
  <Field label="Name" error={fields.name}>
    <Input value={name} oninput={(event) => (name = event.currentTarget.value)} placeholder="office-vpc" required />
  </Field><ProjectField
    value={projectId}
    onChange={(id) => {
      pickedProject = id;
    }}
    error={fields.project_id}
  /><ErrorText error={fields.name ? null : save.error} />
  <div class="flex justify-end">
    <Button type="submit" variant="highlighted" disabled={save.isPending}>
      {#if save.isPending}
        <Spinner />Saving…{:else}{"Add agent"}{/if}
    </Button>
  </div>
</form>
