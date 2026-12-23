<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { api } from "@/lib/api";
  import type { VisitorRow } from "./helpers.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import CardEmpty from "./CardEmpty.svelte";
  let { siteId, query }: { siteId: string; query: string } = $props();
  const visitors = createQuery(() => ({
    queryKey: ["site-visitors", siteId, query],
    queryFn: () => api<{ rows: VisitorRow[] }>(`/api/sites/${siteId}/visitors?${query}`),
  }));
  const rows = $derived(visitors.data?.rows ?? []);
  const columns: Column<VisitorRow>[] = $derived([
    { key: "visitor", header: "Visitor", sort: (row) => row.id, cell: visitorCell },
    {
      key: "views",
      header: "Views",
      className: "text-right!",
      cellClassName: "font-mono text-[0.75rem]",
      sort: (row) => row.views,
      cell: viewsCell,
    },
    {
      key: "events",
      header: "Events",
      className: "text-right!",
      cellClassName: "font-mono text-[0.75rem]",
      sort: (row) => row.events,
      cell: eventsCell,
    },
  ]);
</script>

{#snippet visitorCell(row: VisitorRow)}<a
    data-route
    class="row-link font-mono text-[0.75rem]"
    href={`/analytics/${siteId}/visitors/${row.id}`}
  >
    {row.id}
  </a>{/snippet}
{#snippet viewsCell(row: VisitorRow)}{row.views}{/snippet}
{#snippet eventsCell(row: VisitorRow)}{row.events}{/snippet}
<LayerCard title="Visitors" info="Identity resets each month. The list shows the hash, not an address." flush>
  {#if visitors.error}
    <div class="px-4 pt-3">
      <ErrorText error={visitors.error} />
    </div>
  {/if}
  {#if rows.length === 0}
    <CardEmpty title="No visitors" body="Visitors in this range show up here." />
  {:else}
    <DataTable {columns} {rows} rowKey={(row) => row.id} rowLink={(row) => `/analytics/${siteId}/visitors/${row.id}`} />
  {/if}
</LayerCard>
