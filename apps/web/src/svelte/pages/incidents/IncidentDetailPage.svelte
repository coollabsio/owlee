<script lang="ts">
  import { createMutation, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { ApiError, api } from "@/lib/api";
  import type { Incident } from "@/lib/api";
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import { formatTime, stateLabel } from "@/lib/utils";
  import { route, navigate } from "@/svelte/lib/router.svelte";
  import { statuses, impactTone, statusTone } from "./helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import NotFound from "@/svelte/components/ui/NotFound.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  import Skeleton from "@/svelte/components/ui/Skeleton.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import Textarea from "@/svelte/components/ui/Textarea.svelte";
  import EditIncidentForm from "./EditIncidentForm.svelte";
  import EditUpdateForm from "./EditUpdateForm.svelte";

  const { id = "" } = $derived(route.params);

  const canEdit = $derived(useCanEdit());
  const client = useQueryClient();
  const query = createQuery(() => ({
    queryKey: ["incident", id],
    queryFn: () => api<Incident>(`/api/incidents/${id}`),
  }));
  let status = $state("monitoring");
  function setStatus(next: typeof status) {
    status = next;
  }
  let message = $state("");

  let fields = $state<Record<string, string>>({});

  let deleting = $state(false);

  let editing = $state(false);

  let editingUpdate = $state<Incident["updates"][number] | null>(null);

  const update = createMutation(() => ({
    mutationFn: () =>
      api<Incident>(`/api/incidents/${id}/updates`, {
        method: "POST",
        body: JSON.stringify({ status, message }),
      }),
    onSuccess: async (incident) => {
      client.setQueryData(["incident", id], incident);
      message = "";
      await client.invalidateQueries({ queryKey: ["incidents"] });
      await client.invalidateQueries({ queryKey: ["overview"] });
    },
    onError: (error) => (fields = error instanceof ApiError ? (error.fields ?? {}) : {}),
  }));
  const remove = createMutation(() => ({
    mutationFn: () => api(`/api/incidents/${id}`, { method: "DELETE" }),
    onSuccess: () => navigate("/incidents"),
  }));
  const incident = $derived(query.data);
</script>

{#if query.isLoading}
  <div class="flex flex-col gap-6" aria-busy="true">
    <div class="space-y-2"><Skeleton className="h-6 w-56" /><Skeleton className="h-3 w-40" /></div>
    <LayerCard><Skeleton className="h-40 w-full" /></LayerCard>
  </div>
{:else}{#if !incident}
    <NotFound
      error={query.error}
      title="Incident not found"
      body="This incident was deleted, or it belongs to a workspace you are not in."
      back={{ to: "/incidents", label: "All incidents" }}
    />
  {:else}
    <div class="flex flex-col gap-6">
      {#snippet pageActions()}
        <Button onclick={() => (editing = true)}>Edit</Button><Button
          variant="danger"
          onclick={() => (deleting = true)}
        >
          Delete
        </Button>
      {/snippet}
      <PageHeader
        title={incident.title}
        keepTitle
        description={`Opened ${formatTime(incident.started_at)}${incident.auto ? " by the scheduler" : ""}`}
        actions={canEdit ? pageActions : undefined}
      /><Dialog
        open={editing}
        title="Edit incident"
        description="Fixes the wording. Nobody is alerted."
        onClose={() => (editing = false)}
      >
        {#if editing}
          <EditIncidentForm {incident} onDone={() => (editing = false)} />
        {/if}
      </Dialog><Dialog
        open={editingUpdate !== null}
        title="Edit update"
        description="Fixes the wording. The status and time stay the same."
        onClose={() => (editingUpdate = null)}
      >
        {#if editingUpdate}{#key editingUpdate.id}<EditUpdateForm
              incidentId={incident.id}
              update={editingUpdate}
              onDone={() => (editingUpdate = null)}
            />{/key}{/if}
      </Dialog><ConfirmDialog
        open={deleting}
        title="Delete incident?"
        description={`${incident.title} and its timeline will be deleted, including from the status page.`}
        pending={remove.isPending}
        error={remove.error}
        onConfirm={() => remove.mutate()}
        onClose={() => (deleting = false)}
      />
      <div class={canEdit ? "grid items-start gap-6 lg:grid-cols-[1fr_360px]" : "grid items-start gap-6"}>
        <LayerCard title="Timeline">
          <ol class="space-y-4 border-l border-[var(--ui-divider)] pl-5">
            {#each incident.updates as item}
              <li class="relative">
                <span class="absolute -left-[1.4rem] top-1.5 size-2.5 rounded-full bg-[var(--ui-accent)]"></span>
                <div class="flex items-center gap-2 text-[0.6875rem] text-[var(--ui-fg-faint)]">
                  {formatTime(item.created_at)} · {stateLabel[item.status]}{#if canEdit}
                    <button
                      type="button"
                      class="text-[var(--ui-fg-faint)] underline-offset-2 hover:text-[var(--ui-fg)] hover:underline"
                      onclick={() => (editingUpdate = item)}
                    >
                      Edit
                    </button>
                  {/if}
                </div>
                <p class="mt-1 text-[0.8125rem] text-[var(--ui-fg-dim)]">{item.message}</p>
              </li>
            {/each}
          </ol>
          {#snippet actions()}
            <StatusBadge tone={impactTone(incident.impact)}>
              {stateLabel[incident.impact]}
            </StatusBadge><StatusBadge tone={statusTone(incident.status)}>
              {stateLabel[incident.status]}
            </StatusBadge>
          {/snippet}
        </LayerCard>
        {#if canEdit}
          <LayerCard title="Post an update" info="Updates are added to the public timeline.">
            <div class="space-y-3">
              <Field label="Status">
                <Select value={status} options={statuses} onChange={setStatus} aria-label="Status" />
              </Field><Field label="Message" error={fields.message}>
                <Textarea value={message} oninput={(event) => (message = event.currentTarget.value)} />
              </Field><ErrorText error={update.error} />
              <div class="flex justify-end">
                <Button
                  variant="primary"
                  onclick={() => update.mutate()}
                  disabled={update.isPending || message.trim().length === 0}
                >
                  {#if update.isPending}
                    <Spinner />Posting…{:else}{"Post update"}{/if}
                </Button>
              </div>
            </div>
          </LayerCard>
        {/if}
      </div>
    </div>
  {/if}
{/if}
