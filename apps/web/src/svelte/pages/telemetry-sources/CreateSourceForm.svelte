<script lang="ts">
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { ApiError, api } from "@/lib/api";
  import type { CreatedTelemetrySource } from "@/lib/logs";
  import { defaultProject } from "@/svelte/lib/workspace.svelte";
  import ProjectField from "@/svelte/components/project/ProjectField.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  let { onCreated }: { onCreated: (source: CreatedTelemetrySource) => void } = $props();
  const client = useQueryClient();
  let name = $state("");

  let pickedProject = $state<string | null>(null);
  const projectId = $derived(pickedProject ?? defaultProject());
  const create = createMutation(() => ({
    mutationFn: () =>
      api<CreatedTelemetrySource>("/api/telemetry-sources", {
        method: "POST",
        body: JSON.stringify({ project_id: projectId, name }),
      }),
    onSuccess: async (source) => {
      onCreated(source);
      await client.invalidateQueries({ queryKey: ["telemetry-sources"] });
    },
  }));
  const fields = $derived(create.error instanceof ApiError ? (create.error.fields ?? {}) : {});
</script>

<form
  class="flex flex-col gap-4"
  onsubmit={(event) => {
    event.preventDefault();
    create.mutate();
  }}
>
  <Field label="Name" error={fields.name}>
    <Input value={name} required placeholder="checkout-api" oninput={(event) => (name = event.currentTarget.value)} />
  </Field><ProjectField
    value={projectId}
    onChange={(id) => {
      pickedProject = id;
    }}
    error={fields.project_id}
  />
  {#if fields.name || fields.project_id}{:else}
    <ErrorText error={create.error} />
  {/if}
  <div class="flex justify-end">
    <Button variant="highlighted" type="submit" disabled={create.isPending}>
      {#if create.isPending}
        <Spinner />Creating…{:else}{"Create source"}{/if}
    </Button>
  </div>
</form>
