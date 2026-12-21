<script lang="ts">
  import { createMutation, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { ApiError, api } from "@/lib/api";
  import type { Incident, Monitor, StatusPage } from "@/lib/api";
  import { useListScope, defaultProject } from "@/svelte/lib/workspace.svelte";
  import { navigate } from "@/svelte/lib/router.svelte";
  import { statuses, impacts } from "./helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import Textarea from "@/svelte/components/ui/Textarea.svelte";
  import ProjectField from "@/svelte/components/project/ProjectField.svelte";
  let { open, onClose }: { open: boolean; onClose: () => void } = $props();

  const client = useQueryClient();
  const workspaceWide = $derived(useListScope({ allProjects: true }));
  const pages = createQuery(() => ({
    queryKey: workspaceWide.key("pages"),
    queryFn: () => api<StatusPage[]>(workspaceWide.path("/api/pages")),
    enabled: open,
  }));
  const monitors = createQuery(() => ({
    queryKey: workspaceWide.key("monitors"),
    queryFn: () => api<Monitor[]>(workspaceWide.path("/api/monitors")),
    enabled: open,
  }));
  let pickedProject = $state<string | null>(null);
  const projectId = $derived(pickedProject ?? defaultProject());
  let title = $state("");

  let message = $state("");

  let status = $state("investigating");
  function setStatus(next: typeof status) {
    status = next;
  }
  let impact = $state("major");
  function setImpact(next: typeof impact) {
    impact = next;
  }
  let pageId = $state("");
  function setPageId(next: typeof pageId) {
    pageId = next;
  }
  let monitorId = $state("");
  function setMonitorId(next: typeof monitorId) {
    monitorId = next;
  }
  let fields = $state<Record<string, string>>({});

  const save = createMutation(() => ({
    mutationFn: () =>
      api<Incident>("/api/incidents", {
        method: "POST",
        body: JSON.stringify({
          title,
          message,
          status,
          impact,
          page_id: pageId || null,
          monitor_id: monitorId || null,
          project_id: projectId,
        }),
      }),
    onSuccess: async (incident) => {
      await client.invalidateQueries({ queryKey: ["incidents"] });
      onClose();
      title = "";
      message = "";
      navigate(`/incidents/${incident.id}`);
    },
    onError: (error) => (fields = error instanceof ApiError ? (error.fields ?? {}) : {}),
  }));
  function submit(event: Event) {
    event.preventDefault();
    save.mutate();
  }
</script>

<Dialog
  {open}
  {onClose}
  title="Report an incident"
  description="The first message becomes the start of the public timeline."
>
  <form class="space-y-3" onsubmit={submit}>
    <Field label="Title" error={fields.title}>
      <Input value={title} oninput={(event) => (title = event.currentTarget.value)} required />
    </Field><ProjectField
      value={projectId}
      onChange={(id) => {
        pickedProject = id;
      }}
      error={fields.project_id}
    />
    <div class="grid gap-3 sm:grid-cols-2">
      <Field label="Status">
        <Select value={status} options={statuses} onChange={setStatus} aria-label="Status" />
      </Field><Field label="Impact">
        <Select value={impact} options={impacts} onChange={setImpact} aria-label="Impact" />
      </Field>
    </div>
    <Field label="Status page">
      <Select
        value={pageId}
        options={[
          { value: "", label: "None" },
          ...(pages.data ?? []).map((page) => ({ value: page.id, label: page.title })),
        ]}
        onChange={setPageId}
        aria-label="Status page"
      />
    </Field><Field label="Monitor">
      <Select
        value={monitorId}
        options={[
          { value: "", label: "None" },
          ...(monitors.data ?? []).map((monitor) => ({ value: monitor.id, label: monitor.name })),
        ]}
        onChange={setMonitorId}
        aria-label="Monitor"
      />
    </Field><Field label="Message" error={fields.message}>
      <Textarea value={message} oninput={(event) => (message = event.currentTarget.value)} required />
    </Field><ErrorText error={save.error} />
    <div class="flex justify-end gap-2 pt-2">
      <Button type="button" onclick={onClose}>Cancel</Button><Button
        type="submit"
        variant="primary"
        disabled={save.isPending}
      >
        {#if save.isPending}
          <Spinner />Saving…{:else}{"Create incident"}{/if}
      </Button>
    </div>
  </form>
</Dialog>
