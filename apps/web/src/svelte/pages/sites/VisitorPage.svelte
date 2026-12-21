<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { api } from "@/lib/api";
  import { route } from "@/svelte/lib/router.svelte";
  import type { VisitorActivity } from "./helpers.svelte";
  import Stat from "@/svelte/components/charts/Stat.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import Skeleton from "@/svelte/components/ui/Skeleton.svelte";
  import CardEmpty from "./CardEmpty.svelte";
  import StatGrid from "./StatGrid.svelte";

  const visitorActivityColumns: Column<VisitorActivity>[] = $derived([
    {
      key: "page",
      header: "Page",
      cellClassName: "font-medium text-[var(--ui-fg)]",
      sort: (item) => item.path ?? item.type,
      cell: pageCell,
    },
    { key: "title", header: "Title", sort: (item) => item.title, cell: titleCell },
    { key: "type", header: "Type", className: "text-right!", sort: (item) => item.type, cell: typeCell },
  ]);
  const { siteId, visitorId } = $derived(route.params);
  const detail = createQuery(() => ({
    queryKey: ["visitor", siteId, visitorId],
    queryFn: () =>
      api<{
        visitor: {
          id: string;
          browser: string | null;
          os: string | null;
          country: string | null;
          device: string | null;
        };
        activity: VisitorActivity[];
      }>(`/api/sites/${siteId}/visitors/${visitorId}`),
    enabled: Boolean(siteId && visitorId),
  }));
  const visitor = $derived(detail.data?.visitor);
  const activity = $derived(detail.data?.activity ?? []);
</script>

{#snippet pageCell(item: VisitorActivity)}{item.path ?? item.type}{/snippet}
{#snippet titleCell(item: VisitorActivity)}{item.title || "-"}{/snippet}
{#snippet typeCell(item: VisitorActivity)}{item.type}{/snippet}
{#if detail.isLoading}
  <div class="flex flex-col gap-6" aria-busy="true">
    <div class="space-y-2"><Skeleton className="h-6 w-40" /><Skeleton className="h-3 w-72" /></div>
    <LayerCard><Skeleton className="h-16 w-full" /></LayerCard><LayerCard>
      <Skeleton className="h-40 w-full" />
    </LayerCard>
  </div>
{:else}
  <div class="flex flex-col gap-6">
    <PageHeader keepTitle title="Visitor" description={visitor ? `Hash ${visitor.id}` : undefined} /><ErrorText
      error={detail.error}
    /><LayerCard title="Details">
      <StatGrid className="xl:grid-cols-4">
        <Stat label="Country" value={visitor?.country ?? "-"} /><Stat
          label="Browser"
          value={visitor?.browser ?? "-"}
        /><Stat label="Operating system" value={visitor?.os ?? "-"} /><Stat
          label="Device"
          value={visitor?.device ?? "-"}
        />
      </StatGrid>
    </LayerCard><LayerCard title="Activity" flush>
      {#if activity.length === 0}
        <CardEmpty title="No activity" />
      {:else}
        <DataTable
          columns={visitorActivityColumns}
          rows={activity}
          rowKey={(item, index) => `${item.timestamp}-${index}`}
        />
      {/if}
    </LayerCard>
  </div>
{/if}
