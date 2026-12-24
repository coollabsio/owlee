<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { InsightLink, InsightRow, LinkOverview } from "@/lib/api";
  import { route } from "@/svelte/lib/router.svelte";
  import BarList from "@/svelte/components/charts/BarList.svelte";
  import DailyBars from "@/svelte/components/charts/DailyBars.svelte";
  import Stat from "@/svelte/components/charts/Stat.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import Skeleton from "@/svelte/components/ui/Skeleton.svelte";
  import LinkDangerCard from "./LinkDangerCard.svelte";

  const { linkId } = $derived(route.params);
  let to = $state((() => Math.floor(Date.now() / 1000))());
  const query = $derived(`from=${to - 30 * 86_400}&to=${to}`);
  const link = createQuery(() => ({
    queryKey: ["link", linkId],
    queryFn: () => api<InsightLink>(`/api/links/${linkId}`),
    enabled: Boolean(linkId),
  }));
  const overview = createQuery(() => ({
    queryKey: ["link-overview", linkId, query],
    queryFn: () => api<LinkOverview>(`/api/links/${linkId}/overview?${query}`),
    enabled: Boolean(linkId),
  }));
  const referrers = createQuery(() => ({
    queryKey: ["link-referrers", linkId, query],
    queryFn: () => api<{ rows: InsightRow[] }>(`/api/links/${linkId}/breakdown/referrer?${query}`),
    enabled: Boolean(linkId),
  }));
  const item = $derived(link.data);
</script>

{#if link.isLoading}
  <div class="flex flex-col gap-6" aria-busy="true">
    <div class="space-y-2"><Skeleton className="h-6 w-40" /><Skeleton className="h-3 w-80" /></div>
    <LayerCard><Skeleton className="h-16 w-full" /></LayerCard><LayerCard>
      <Skeleton className="h-40 w-full" />
    </LayerCard>
  </div>
{:else}
  <div class="flex flex-col gap-6">
    <PageHeader
      keepTitle
      title={item ? `/${item.slug}` : "Link"}
      description={item ? `${item.destination} · ${window.location.origin}/go/${item.slug}` : undefined}
    /><ErrorText error={link.error ?? overview.error} /><LayerCard title="Summary" description="Last 30 days.">
      <div class="grid gap-6 sm:grid-cols-2">
        <Stat label="Clicks" value={overview.data?.clicks ?? item?.total_clicks} /><Stat
          label="Visitors"
          value={overview.data?.visitors}
        />
      </div>
    </LayerCard><LayerCard title="Clicks" description="Clicks per day over the last 30 days.">
      <DailyBars series={overview.data?.series ?? []} field="clicks" />
    </LayerCard><LayerCard title="Referrers" flush>
      <BarList rows={referrers.data?.rows ?? []} empty="No referrers in the last 30 days." />
    </LayerCard>
    {#if item}<LinkDangerCard link={item} />{/if}
  </div>
{/if}
