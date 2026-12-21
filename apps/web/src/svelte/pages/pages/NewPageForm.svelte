<script lang="ts">
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { ApiError, api } from "@/lib/api";
  import type { StatusPage } from "@/lib/api";
  import { navigate } from "@/svelte/lib/router.svelte";
  import { defaultProject } from "@/svelte/lib/workspace.svelte";
  import { useAllMonitors } from "./helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import ProjectField from "@/svelte/components/project/ProjectField.svelte";
  import MonitorPicker from "./MonitorPicker.svelte";

  const client = useQueryClient();
  const monitors = useAllMonitors();
  let pickedProject = $state<string | null>(null);
  const projectId = $derived(pickedProject ?? defaultProject());
  let title = $state("");

  let slug = $state("");

  let selected = $state<string[]>([]);
  function setSelected(next: typeof selected) {
    selected = next;
  }
  let fields = $state<Record<string, string>>({});

  const create = createMutation(() => ({
    mutationFn: () =>
      api<StatusPage>("/api/pages", {
        method: "POST",
        body: JSON.stringify({
          title,
          description: "",
          slug,
          homepage_url: "",
          published: true,
          monitor_ids: selected,
          project_id: projectId,
        }),
      }),
    onSuccess: async (page) => {
      await client.invalidateQueries({ queryKey: ["pages"] });
      navigate(`/pages/${page.id}`);
    },
    onError: (error) => (fields = error instanceof ApiError ? (error.fields ?? {}) : {}),
  }));
</script>

<form
  class="flex flex-col gap-4"
  onsubmit={(event) => {
    event.preventDefault();
    fields = {};
    create.mutate();
  }}
>
  <Field label="Title" error={fields.title}>
    <Input value={title} oninput={(event) => (title = event.currentTarget.value)} required />
  </Field><Field label="Slug" hint="public URL" error={fields.slug}>
    <Input value={slug} oninput={(event) => (slug = event.currentTarget.value)} placeholder="coollabs" required />
  </Field><ProjectField
    value={projectId}
    onChange={(id) => {
      pickedProject = id;
    }}
    error={fields.project_id}
  />
  <div role="group" aria-label="Monitors">
    <span class="field-label">Monitors</span><MonitorPicker
      monitors={monitors.data ?? []}
      {selected}
      onChange={setSelected}
    />
    {#if fields.monitor_ids}<p class="field-error">{fields.monitor_ids}</p>
    {/if}
  </div>
  <ErrorText error={create.error} />
  <div class="flex justify-end">
    <Button type="submit" variant="highlighted" disabled={create.isPending}>
      {#if create.isPending}
        <Spinner />Creating…{:else}{"Create page"}{/if}
    </Button>
  </div>
</form>
