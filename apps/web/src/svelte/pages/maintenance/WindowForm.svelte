<script lang="ts">
  import { untrack } from "svelte";
  import { createMutation, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { ApiError, api } from "@/lib/api";
  import type { Maintenance, MaintenanceRepeat, Monitor, StatusPage } from "@/lib/api";
  import { useListScope, defaultProject } from "@/svelte/lib/workspace.svelte";
  import { fromLocalInput, repeatOptions, toLocalInput } from "@/lib/utils";
  import { keepMonitors } from "./helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import Textarea from "@/svelte/components/ui/Textarea.svelte";
  import ProjectField from "@/svelte/components/project/ProjectField.svelte";
  let { item, onDone }: { item?: Maintenance; onDone: () => void } = $props();
  const client = useQueryClient();
  const workspaceWide = $derived(useListScope({ allProjects: true }));
  const pages = createQuery(() => ({
    queryKey: workspaceWide.key("pages"),
    queryFn: () => api<StatusPage[]>(workspaceWide.path("/api/pages")),
  }));
  const monitors = createQuery(() => ({
    queryKey: workspaceWide.key("monitors"),
    queryFn: () => api<Monitor[]>(workspaceWide.path("/api/monitors")),
  }));
  let pickedProject = $state<string | null>(null);
  const projectId = $derived(pickedProject ?? defaultProject());
  let title = $state(untrack(() => item?.title ?? ""));

  let message = $state(untrack(() => item?.message ?? ""));

  let pageId = $state(untrack(() => item?.page_id ?? ""));
  function setPageId(next: typeof pageId) {
    pageId = next;
  }
  const initialMonitors = $derived(item?.monitor_ids ?? []);
  let monitorId = $state(untrack(() => (initialMonitors.length > 1 ? keepMonitors : (initialMonitors[0] ?? ""))));
  function setMonitorId(next: typeof monitorId) {
    monitorId = next;
  }
  let starts = $state(untrack(() => toLocalInput(item?.starts_at)));

  let ends = $state((() => toLocalInput(item?.ends_at ?? new Date(Date.now() + 2 * 60 * 60 * 1000).toISOString()))());

  let repeat = $state<MaintenanceRepeat>(untrack(() => item?.repeat ?? "none"));
  function setRepeat(next: MaintenanceRepeat) {
    repeat = next;
  }

  let fields = $state<Record<string, string>>({});

  const save = createMutation(() => ({
    mutationFn: () =>
      api<Maintenance>(item ? `/api/maintenances/${item.id}` : "/api/maintenances", {
        method: item ? "PUT" : "POST",
        body: JSON.stringify({
          title,
          message,
          page_id: pageId,
          monitor_ids: monitorId === keepMonitors ? initialMonitors : monitorId ? [monitorId] : [],
          starts_at: fromLocalInput(starts),
          ends_at: fromLocalInput(ends),
          repeat,
          project_id: projectId,
        }),
      }),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["maintenances"] });
      onDone();
    },
    onError: (error) => (fields = error instanceof ApiError ? (error.fields ?? {}) : {}),
  }));
  function submit(event: Event) {
    event.preventDefault();
    fields = {};
    save.mutate();
  }
</script>

<form class="space-y-3" onsubmit={submit}>
  <Field label="Title" error={fields.title}>
    <Input value={title} oninput={(event) => (title = event.currentTarget.value)} required />
  </Field><Field label="Message" error={fields.message}>
    <Textarea value={message} oninput={(event) => (message = event.currentTarget.value)} required />
  </Field>
  {#if !item}
    <ProjectField
      value={projectId}
      onChange={(id) => {
        pickedProject = id;
      }}
      error={fields.project_id}
    />
  {/if}
  <Field label="Status page" error={fields.page_id}>
    <Select
      value={pageId}
      options={(pages.data ?? []).map((page) => ({ value: page.id, label: page.title }))}
      onChange={setPageId}
      aria-label="Status page"
    />
  </Field><Field label="Monitor">
    <Select
      value={monitorId}
      options={[
        { value: "", label: "Every monitor on the page" },
        ...(initialMonitors.length > 1
          ? [{ value: keepMonitors, label: `Keep current ${initialMonitors.length} monitors` }]
          : []),
        ...(monitors.data ?? []).map((monitor) => ({ value: monitor.id, label: monitor.name })),
      ]}
      onChange={setMonitorId}
      aria-label="Monitor"
    />
  </Field><Field label="Starts" error={fields.starts_at}>
    <Input type="datetime-local" value={starts} oninput={(event) => (starts = event.currentTarget.value)} required />
  </Field><Field label="Ends" error={fields.ends_at}>
    <Input type="datetime-local" value={ends} oninput={(event) => (ends = event.currentTarget.value)} required />
  </Field><Field label="Repeat" error={fields.repeat}>
    <Select value={repeat} options={repeatOptions} onChange={setRepeat} aria-label="Repeat" />
  </Field><ErrorText error={save.error} />
  <div class="flex justify-end pt-1">
    <Button type="submit" variant="primary" disabled={save.isPending || !pageId}>
      {#if save.isPending}
        <Spinner />Saving…{:else}{item ? "Save" : "Schedule"}{/if}
    </Button>
  </div>
</form>
