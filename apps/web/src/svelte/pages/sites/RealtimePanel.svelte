<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { api } from "@/lib/api";
  import type { RealtimeItem } from "./helpers.svelte";
  import Stat from "@/svelte/components/charts/Stat.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import CardEmpty from "./CardEmpty.svelte";
  let { siteId }: { siteId: string } = $props();
  const realtimeColumns: Column<RealtimeItem>[] = $derived([
    {
      key: "page",
      header: "Page",
      cellClassName: "font-medium text-[var(--ui-fg)]",
      sort: (item) => item.path ?? item.type,
      cell: pageCell,
    },
    { key: "type", header: "Type", sort: (item) => item.type, cell: typeCell },
    {
      key: "country",
      header: "Country",
      className: "hidden sm:table-cell",
      sort: (item) => item.country,
      cell: countryCell,
    },
    {
      key: "browser",
      header: "Browser",
      className: "hidden sm:table-cell",
      sort: (item) => item.browser,
      cell: browserCell,
    },
  ]);
  const realtime = createQuery(() => ({
    queryKey: ["site-realtime", siteId],
    queryFn: () => api<{ current_visitors: number; activity: RealtimeItem[] }>(`/api/sites/${siteId}/realtime`),
    refetchInterval: 10_000,
  }));
  const activity = $derived(realtime.data?.activity ?? []);
</script>

{#snippet pageCell(item: RealtimeItem)}{item.path ?? item.type}{/snippet}
{#snippet typeCell(item: RealtimeItem)}{item.type}{/snippet}
{#snippet countryCell(item: RealtimeItem)}{item.country ?? "-"}{/snippet}
{#snippet browserCell(item: RealtimeItem)}{item.browser ?? "-"}{/snippet}
<div class="flex flex-col gap-6">
  <ErrorText error={realtime.error} /><LayerCard title="Right now" description="Visitors in the last 5 minutes.">
    <Stat label="Current visitors" value={realtime.data?.current_visitors ?? 0} />
  </LayerCard><LayerCard title="Activity" flush>
    {#if activity.length === 0}
      <CardEmpty title="No activity" body="New page views and events show up here." />
    {:else}
      <DataTable columns={realtimeColumns} rows={activity} rowKey={(item, index) => `${item.timestamp}-${index}`} />
    {/if}
  </LayerCard>
</div>
