<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { InsightOverview } from "@/lib/api";
  import DailyBars from "@/svelte/components/charts/DailyBars.svelte";
  import Stat from "@/svelte/components/charts/Stat.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import StatGrid from "./StatGrid.svelte";
  import VitalsCard from "./VitalsCard.svelte";
  import BreakdownCard from "./BreakdownCard.svelte";
  let { siteId, query }: { siteId: string; query: string } = $props();
  const overview = createQuery(() => ({
    queryKey: ["site-overview", siteId, query],
    queryFn: () => api<InsightOverview>(`/api/sites/${siteId}/overview?${query}`),
  }));
  const data = $derived(overview.data);
</script>

<div class="flex flex-col gap-6">
  <ErrorText error={overview.error} /><LayerCard title="Summary" info="Totals for the selected range.">
    <StatGrid className="xl:grid-cols-4">
      <Stat label="Pageviews" value={data?.pageviews} /><Stat label="Visitors" value={data?.visitors} /><Stat
        label="Visits"
        value={data?.visits}
      /><Stat
        label="Bounce rate"
        value={data && data.visits ? `${Math.round((data.bounces / data.visits) * 100)}%` : "-"}
      />
    </StatGrid>
  </LayerCard><LayerCard title="Pageviews" info="Views per day.">
    <DailyBars series={data?.series ?? []} field="views" />
  </LayerCard>
  <div class="grid items-start gap-6 lg:grid-cols-2 xl:grid-cols-3">
    <BreakdownCard {siteId} {query} title="Pages" views={[{ dimension: "path", label: "Path" }]} /><BreakdownCard
      {siteId}
      {query}
      title="Referrers"
      views={[{ dimension: "referrer", label: "Referrers" }]}
    /><BreakdownCard
      {siteId}
      {query}
      title="Locations"
      views={[{ dimension: "country", label: "Countries" }]}
    /><BreakdownCard
      {siteId}
      {query}
      title="Technology"
      views={[
        { dimension: "browser", label: "Browsers" },
        { dimension: "os", label: "OS" },
        { dimension: "device", label: "Devices" },
      ]}
    /><VitalsCard {siteId} {query} />
  </div>
</div>
