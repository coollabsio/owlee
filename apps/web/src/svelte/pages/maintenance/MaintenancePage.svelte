<script lang="ts">
  import { createMutation, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { api } from "@/lib/api";
  import type { Maintenance } from "@/lib/api";
  import { useCanEdit, useListScope } from "@/svelte/lib/workspace.svelte";
  import { formatTime } from "@/lib/utils";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import FilterChips from "@/svelte/components/ui/FilterChips.svelte";
  import FilterValue from "@/svelte/components/ui/FilterValue.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import RowActions from "@/svelte/components/ui/RowActions.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import ProjectTag from "@/svelte/components/project/ProjectTag.svelte";
  import WindowForm from "./WindowForm.svelte";
  import CardText from "./CardText.svelte";

  const client = useQueryClient();
  const canEdit = $derived(useCanEdit());
  const scope = $derived(useListScope());
  const query = createQuery(() => ({
    queryKey: scope.key("maintenances"),
    queryFn: () => api<Maintenance[]>(scope.path("/api/maintenances")),
  }));
  let open = $state(false);

  let editing = $state<Maintenance | null>(null);

  let deleting = $state<Maintenance | null>(null);

  let activeFilter = $state<boolean | null>(null);

  const remove = createMutation(() => ({
    mutationFn: (id: string) => api(`/api/maintenances/${id}`, { method: "DELETE" }),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["maintenances"] });
      deleting = null;
    },
  }));
  const all = $derived(query.data ?? []);
  const windows = $derived(all.filter((item) => activeFilter === null || item.active === activeFilter));
  const statusLabel = (item: Maintenance) => (item.active ? "In progress" : "Scheduled");
  const columns: Column<Maintenance>[] = $derived([
    {
      key: "title",
      header: "Window",
      sort: (item) => item.title,
      cellClassName: "max-w-[24rem]",
      cell: titleCell,
    },
    {
      key: "when",
      header: "When",
      className: "hidden md:table-cell",
      cellClassName: "whitespace-nowrap",
      sort: (item) => Date.parse(item.starts_at),
      cell: whenCell,
    },
    {
      key: "status",
      header: "Status",
      sort: statusLabel,
      cell: statusCell,
    },
    ...(canEdit
      ? [
          {
            key: "actions",
            header: "Actions",
            className: "text-right",
            cell: actionsCell,
          },
        ]
      : []),
  ]);
</script>

{#snippet titleCell(item: Maintenance)}
  <div class="font-medium text-[var(--ui-fg)]">
    {item.title}<ProjectTag id={item.project_id} />
  </div>
  <div class="truncate text-[0.6875rem] text-[var(--ui-fg-faint)]">{item.message || "-"}</div>
  <div class="text-[0.6875rem] text-[var(--ui-fg-faint)] md:hidden">
    {formatTime(item.starts_at)} - {formatTime(item.ends_at)}
  </div>
{/snippet}
{#snippet whenCell(item: Maintenance)}{formatTime(item.starts_at)} - {formatTime(item.ends_at)}{/snippet}
{#snippet statusCell(item: Maintenance)}
  <FilterValue
    active={activeFilter === item.active}
    label={statusLabel(item)}
    onToggle={() => (activeFilter = activeFilter === item.active ? null : item.active)}
  >
    <StatusBadge tone={item.active ? "info" : "neutral"}>{statusLabel(item)}</StatusBadge>
  </FilterValue>
{/snippet}
{#snippet actionsCell(item: Maintenance)}
  <RowActions
    label={item.title}
    actions={[
      { label: "Edit", onSelect: () => (editing = item) },
      { label: "Delete", danger: true, onSelect: () => (deleting = item) },
    ]}
  />
{/snippet}
<div class="flex flex-col gap-6">
  <PageHeader
    title="Maintenance"
    info="Checks inside a window are recorded, not counted as downtime, and do not page anyone."
  />
  {#snippet cardActions()}
    <Button variant="primary" onclick={() => (open = true)}>New window</Button>
  {/snippet}
  <LayerCard
    title="Windows"
    description={query.data ? `${all.length} scheduled` : undefined}
    actions={canEdit ? cardActions : undefined}
    flush
  >
    {#if activeFilter !== null}
      <div class="border-b border-[var(--ui-divider)] p-2">
        <FilterChips
          filters={[
            {
              key: "status",
              label: `Status: ${activeFilter ? "In progress" : "Scheduled"}`,
              onRemove: () => (activeFilter = null),
            },
          ]}
          onClear={() => (activeFilter = null)}
        />
      </div>
    {/if}
    {#if !query.isLoading && all.length === 0}
      <CardText title="No windows" body="Schedule one before a failover or a deploy so the status page stays calm." />
    {:else}{#if !query.isLoading && windows.length === 0}
        <CardText title="No matching windows" body="Remove the status filter to see every window." />
      {:else}
        <DataTable {columns} rows={windows} rowKey={(item) => item.id} loading={query.isLoading} />
      {/if}
    {/if}
  </LayerCard><Dialog
    open={canEdit && open}
    title="Schedule a window"
    description="Shown on the status page while it runs."
    onClose={() => (open = false)}
  >
    {#if open}
      <WindowForm onDone={() => (open = false)} />
    {/if}
  </Dialog><Dialog
    open={canEdit && editing !== null}
    title="Edit window"
    description={editing?.title}
    onClose={() => (editing = null)}
  >
    {#if editing}{#key editing.id}<WindowForm item={editing} onDone={() => (editing = null)} />{/key}{/if}
  </Dialog><ConfirmDialog
    open={deleting !== null}
    title="Delete maintenance window?"
    description={`${deleting?.title ?? "This window"} will be deleted and removed from its status page.`}
    pending={remove.isPending}
    error={remove.error}
    onConfirm={() => deleting && remove.mutate(deleting.id)}
    onClose={() => {
      deleting = null;
      remove.reset();
    }}
  />
</div>
