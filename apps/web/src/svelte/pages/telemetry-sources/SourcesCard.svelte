<script lang="ts">
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { api } from "@/lib/api";
  import type { TelemetrySource } from "@/lib/logs";
  import { useCanEdit, useWorkspace } from "@/svelte/lib/workspace.svelte";
  import type { Issued } from "./helpers.svelte";
  import { sourcePath, useSources, quotaLabel, intakeLine } from "./helpers.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import ProjectTag from "@/svelte/components/project/ProjectTag.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import RowActions from "@/svelte/components/ui/RowActions.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import CreateSourceForm from "./CreateSourceForm.svelte";
  import IssuedTokenDialog from "./IssuedTokenDialog.svelte";
  import EditSourceDialog from "./EditSourceDialog.svelte";
  let { allProjects = false }: { allProjects?: boolean } = $props();
  const canEdit = $derived(useCanEdit());
  const sources = useSources(() => allProjects);
  const { projects } = $derived(useWorkspace());
  let creating = $state(false);

  let issued = $state<Issued | null>(null);

  let editing = $state<{ kind: "rename" | "quota"; source: TelemetrySource } | null>(null);

  let confirming = $state<{ kind: "rotate" | "delete"; source: TelemetrySource } | null>(null);

  const client = useQueryClient();
  const act = createMutation(() => ({
    mutationFn: async ({ kind, source }: { kind: "rotate" | "delete"; source: TelemetrySource }) => {
      if (kind === "delete") return api<void>(`/api/telemetry-sources/${source.id}`, { method: "DELETE" });
      const { token } = await api<{ token: string }>(`/api/telemetry-sources/${source.id}/rotate`, { method: "POST" });
      issued = { id: source.id, name: source.name, token };
    },
    onSuccess: async () => {
      confirming = null;
      await client.invalidateQueries({ queryKey: ["telemetry-sources"] });
    },
  }));
  const projectName = (id: string) => projects.find((project) => project.id === id)?.name ?? "";
  const columns: Column<TelemetrySource>[] = $derived([
    {
      key: "name",
      header: "Name",
      sort: (source) => source.name,
      cell: nameCell,
    },
    { key: "token", header: "Token", cellClassName: "font-mono text-[0.75rem]", cell: tokenCell },
    {
      key: "quota",
      header: "Daily quota",
      sort: (source) => source.dailyQuota,
      cellClassName: "whitespace-nowrap",
      cell: showQuota,
    },
    {
      key: "intake",
      header: "Intake since restart",
      cellClassName: "text-[0.75rem] text-[var(--ui-fg-dim)]",
      cell: intakeCell,
    },
    {
      key: "actions",
      header: "",
      stopRowClick: true,
      className: "w-10",
      cell: actionsCell,
    },
  ]);
  const rows = $derived(sources.data ?? []);
</script>

{#snippet showQuota(source: TelemetrySource)}{quotaLabel(source)}{/snippet}
{#snippet nameCell(source: TelemetrySource)}<a data-route class="row-link" href={sourcePath(source.id)}>
    {source.name}
  </a>{#if allProjects && projects.length > 1}<span class="ml-2 text-[0.75rem] text-[var(--ui-fg-faint)]">
      {projectName(source.projectId)}
    </span>{:else}
    <ProjectTag id={source.projectId} />
  {/if}
{/snippet}
{#snippet tokenCell(source: TelemetrySource)}{`…${source.tokenHint}`}{/snippet}
{#snippet intakeCell(source: TelemetrySource)}{#if source.firstLogAt === null && source.intake.logs.stored === 0}
    <StatusBadge>Waiting for the first data</StatusBadge>
  {:else}<span>
      Logs {intakeLine(source.intake.logs)} · Traces {intakeLine(source.intake.traces)} · Metrics {intakeLine(
        source.intake.metrics,
      )}
    </span>{/if}
{/snippet}
{#snippet actionsCell(source: TelemetrySource)}{#if canEdit}
    <RowActions
      label={source.name}
      actions={[
        { label: "Rename", onSelect: () => (editing = { kind: "rename", source }) },
        { label: "Daily quota", onSelect: () => (editing = { kind: "quota", source }) },
        { label: "Rotate token", onSelect: () => (confirming = { kind: "rotate", source }) },
        { label: "Delete", danger: true, onSelect: () => (confirming = { kind: "delete", source }) },
      ]}
    />
  {/if}
{/snippet}
{#snippet cardActions()}
  <Button variant="highlighted" onclick={() => (creating = true)}>New source</Button>
{/snippet}
<LayerCard
  title="Sources"
  info="A source is one OTLP token. Send logs, traces, and metrics with it from an OpenTelemetry SDK or Collector."
  actions={canEdit ? cardActions : undefined}
  flush
>
  {#if sources.isError}
    <div class="p-4">
      <ErrorText error={sources.error} />
    </div>
  {/if}
  {#if sources.isSuccess && rows.length === 0}<p
      class="px-4 py-6 text-center text-[0.8125rem] text-[var(--ui-fg-faint)]"
    >
      {canEdit
        ? "No sources yet. Create one to get an OTLP endpoint and token."
        : "No sources yet. An editor has to create one."}
    </p>
  {:else}
    <DataTable
      {columns}
      {rows}
      rowKey={(source) => source.id}
      rowLink={(source) => sourcePath(source.id)}
      loading={sources.isLoading}
    />
  {/if}
  <Dialog
    open={canEdit && creating}
    title="New source"
    description="Name the app or Collector that sends data. Owlee shows the token once."
    onClose={() => (creating = false)}
  >
    {#if creating}
      <CreateSourceForm
        onCreated={(source) => {
          creating = false;
          issued = { id: source.id, name: source.name, token: source.token };
        }}
      />
    {/if}
  </Dialog><IssuedTokenDialog {issued} onClose={() => (issued = null)} />
  {#if editing}
    <EditSourceDialog kind={editing.kind} source={editing.source} onClose={() => (editing = null)} />
  {/if}
  <ConfirmDialog
    open={confirming !== null}
    title={confirming?.kind === "delete"
      ? `Delete ${confirming.source.name}?`
      : `Rotate the token of ${confirming?.source.name ?? ""}?`}
    description={confirming?.kind === "delete"
      ? "Its logs, traces, and metrics are deleted, and senders using its token are rejected. This cannot be undone."
      : "The current token stops working at once. Senders must get the new one."}
    confirmLabel={confirming?.kind === "delete" ? "Delete source" : "Rotate token"}
    pending={act.isPending}
    error={act.error}
    onConfirm={() => confirming && act.mutate(confirming)}
    onClose={() => {
      confirming = null;
      act.reset();
    }}
  />
</LayerCard>
