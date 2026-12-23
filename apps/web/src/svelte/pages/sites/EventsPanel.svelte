<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { api } from "@/lib/api";
  import type { EventRow } from "./helpers.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import CardEmpty from "./CardEmpty.svelte";
  let { siteId, query }: { siteId: string; query: string } = $props();
  const eventColumns: Column<EventRow>[] = $derived([
    {
      key: "name",
      header: "Name",
      cellClassName: "font-medium text-[var(--ui-fg)]",
      sort: (row) => row.name,
      cell: nameCell,
    },
    {
      key: "count",
      header: "Count",
      className: "text-right!",
      cellClassName: "font-mono text-[0.75rem]",
      sort: (row) => row.count,
      cell: countCell,
    },
    {
      key: "visitors",
      header: "Visitors",
      className: "text-right!",
      cellClassName: "font-mono text-[0.75rem]",
      sort: (row) => row.visitors,
      cell: visitorsCell,
    },
  ]);
  const events = createQuery(() => ({
    queryKey: ["site-events", siteId, query],
    queryFn: () => api<{ total: number; rows: EventRow[] }>(`/api/sites/${siteId}/events?${query}`),
  }));
  const rows = $derived(events.data?.rows ?? []);
</script>

{#snippet nameCell(row: EventRow)}{row.name}{/snippet}
{#snippet countCell(row: EventRow)}{row.count}{/snippet}
{#snippet visitorsCell(row: EventRow)}{row.visitors}{/snippet}
<LayerCard
  title="Custom events"
  description={`${events.data?.total ?? 0} events in this range. Call owleeEvent(name, data) from the tracker.`}
  flush
>
  {#if events.error}
    <div class="px-4 pt-3">
      <ErrorText error={events.error} />
    </div>
  {/if}
  {#if rows.length === 0}
    <CardEmpty title="No events yet" body="Events you send from the tracker show up here." />
  {:else}
    <DataTable columns={eventColumns} {rows} rowKey={(row) => row.name} />
  {/if}
</LayerCard>
