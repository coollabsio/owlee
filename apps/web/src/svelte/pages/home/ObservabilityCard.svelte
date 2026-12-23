<script lang="ts">
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import type { TelemetrySource } from "@/lib/logs";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  let { sources }: { sources: TelemetrySource[] } = $props();
  const sourceColumns: Column<TelemetrySource>[] = $derived([
    { key: "name", header: "Source", cell: nameCell },
    {
      key: "state",
      header: "State",
      cellClassName: "text-right",
      // As on the Sources page: no log yet means the source waits for its first data.
      cell: stateCell,
    },
  ]);
</script>

{#snippet viewAll(to: string, label = "View all")}<a
    data-route
    class="text-[0.6875rem] font-medium text-[var(--ui-fg-faint)] hover:text-[var(--ui-fg)]"
    href={to}
  >
    {label}
  </a>{/snippet}
{#snippet nameCell(source: TelemetrySource)}<a data-route class="row-link" href={`/sources/${source.id}`}>
    {source.name}
  </a>{/snippet}
{#snippet stateCell(source: TelemetrySource)}{#if source.firstLogAt === null && source.intake.logs.stored === 0}
    <StatusBadge>Waiting for data</StatusBadge>
  {:else}
    <StatusBadge tone="success">Receiving</StatusBadge>
  {/if}
{/snippet}
<LayerCard title="Logs and traces" flush>
  <DataTable
    hideHeader
    columns={sourceColumns}
    rows={sources}
    rowKey={(source) => source.id}
    rowLink={(source) => `/sources/${source.id}`}
  />
  {#snippet actions()}{@render viewAll("/logs", "Logs")}{@render viewAll("/traces", "Traces")}{@render viewAll(
      "/sources",
      "Sources",
    )}{/snippet}
</LayerCard>
