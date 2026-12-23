<script lang="ts">
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import type { TraceError } from "@/lib/traces";
  import { fullTime } from "@/lib/utils";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import CardText from "@/svelte/components/ui/CardText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  let { errors }: { errors: TraceError[] } = $props();
  const path = (row: TraceError) =>
    `/errors/${encodeURIComponent(row.issueId)}/events/${encodeURIComponent(row.eventId)}`;
  const columns: Column<TraceError>[] = $derived([
    {
      key: "title",
      header: "Error",
      cellClassName: "max-w-0 w-full",
      cell: titleCell,
    },
    { key: "level", header: "Level", cellClassName: "w-24", cell: levelCell },
    {
      key: "time",
      header: "Time",
      cellClassName: "whitespace-nowrap text-[0.75rem] text-[var(--ui-fg-dim)]",
      cell: timeCell,
    },
  ]);
</script>

{#snippet titleCell(row: TraceError)}<a
    data-route
    class="row-link block truncate text-[0.8125rem]"
    href={path(row)}
    title={row.title}
  >
    {row.title}
  </a>{/snippet}
{#snippet levelCell(row: TraceError)}
  <StatusBadge tone={row.level === "warning" ? "warning" : row.level === "info" ? "info" : "error"}>
    {row.level}
  </StatusBadge>
{/snippet}
{#snippet timeCell(row: TraceError)}{fullTime(row.timestamp)}{/snippet}
<LayerCard title="Errors" flush>
  {#if errors.length === 0}
    <CardText title="No errors" body="No error events carry this trace id." />
  {:else}
    <DataTable {columns} rows={errors} rowKey={(row) => row.eventId} rowLink={path} />
  {/if}
</LayerCard>
