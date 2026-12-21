<script lang="ts">
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import type { Dashboard, DashboardSite } from "@/lib/api";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import Note from "./Note.svelte";
  import Metric from "./Metric.svelte";
  let { analytics }: { analytics: Dashboard["analytics"] } = $props();
  const siteColumns: Column<DashboardSite>[] = $derived([
    {
      key: "name",
      header: "Site",
      sort: (site) => site.name,
      cell: nameCell,
    },
    {
      key: "visitors",
      header: "Visitors",
      className: "text-right",
      cellClassName: "font-mono",
      sort: (site) => site.visitors,
      cell: visitorsCell,
    },
    {
      key: "pageviews",
      header: "Views",
      className: "text-right",
      cellClassName: "font-mono",
      sort: (site) => site.pageviews,
      cell: pageviewsCell,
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
{#snippet nameCell(site: DashboardSite)}<a data-route class="row-link" href={`/analytics/${site.id}`}>{site.name}</a>
  <div class="truncate text-[0.6875rem] text-[var(--ui-fg-faint)]">{site.domain}</div>
{/snippet}
{#snippet visitorsCell(site: DashboardSite)}{site.visitors.toLocaleString()}{/snippet}
{#snippet pageviewsCell(site: DashboardSite)}{site.pageviews.toLocaleString()}{/snippet}
<LayerCard title="Traffic" description={`Last ${analytics.days} days, against the ${analytics.days} days before`} flush>
  <div class="grid grid-cols-3 gap-4 border-b border-[var(--ui-divider)] px-4 py-4">
    <Metric
      label="Visitors"
      value={analytics.visitors.toLocaleString()}
      previous={{ current: analytics.visitors, previous: analytics.previous_visitors }}
    /><Metric
      label="Pageviews"
      value={analytics.pageviews.toLocaleString()}
      previous={{ current: analytics.pageviews, previous: analytics.previous_pageviews }}
    /><Metric
      label="Link clicks"
      value={analytics.clicks.toLocaleString()}
      previous={{ current: analytics.clicks, previous: analytics.previous_clicks }}
    />
  </div>
  {#if analytics.top_sites.length === 0}
    <Note>
      No sites yet. <a data-route class="auth-text-link" href="/analytics">Add a site</a>
    </Note>
  {:else}
    <DataTable
      columns={siteColumns}
      rows={analytics.top_sites}
      rowKey={(site) => site.id}
      rowLink={(site) => `/analytics/${site.id}`}
    />
  {/if}
  {#snippet actions()}{@render viewAll("/analytics", "Sites")}{@render viewAll("/links", "Links")}{/snippet}
</LayerCard>
