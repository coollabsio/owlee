<script lang="ts">
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import type { Dashboard, DashboardIssue } from "@/lib/api";
  import { timeAgo } from "@/svelte/lib/time.svelte";
  import Sparkline from "@/svelte/components/error-charts/Sparkline.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import Note from "./Note.svelte";
  import Metric from "./Metric.svelte";
  let { errors }: { errors: Dashboard["errors"] } = $props();
  const issueColumns: Column<DashboardIssue>[] = $derived([
    {
      key: "title",
      header: "Issue",
      cellClassName: "max-w-[18rem]",
      cell: titleCell,
    },
    {
      key: "events",
      header: "Events",
      cellClassName: "whitespace-nowrap text-right",
      cell: eventsCell,
    },
  ]);
  const events = $derived(errors.events_24h.reduce((sum, value) => sum + value, 0));
</script>

{#snippet viewAll(to: string, label = "View all")}<a
    data-route
    class="text-[0.6875rem] font-medium text-[var(--ui-fg-faint)] hover:text-[var(--ui-fg)]"
    href={to}
  >
    {label}
  </a>{/snippet}
{#snippet titleCell(issue: DashboardIssue)}<a
    data-route
    class="row-link"
    href={`/errors/${issue.short_id || issue.id}`}
  >
    {issue.title}
  </a>
  <div class="truncate text-[0.6875rem] text-[var(--ui-fg-faint)]">
    {issue.short_id ? `${issue.short_id} · ` : ""}{issue.app_name}
  </div>
{/snippet}
{#snippet eventsCell(issue: DashboardIssue)}
  <div class="font-mono text-[0.75rem]">
    {issue.event_count.toLocaleString()}
  </div>
  <div class="text-[0.6875rem] text-[var(--ui-fg-faint)]">{timeAgo(issue.last_seen)}</div>
{/snippet}
<LayerCard title="Errors" description="Last 24 hours" flush>
  <div class="flex items-end justify-between gap-4 border-b border-[var(--ui-divider)] px-4 py-4">
    <div class="grid flex-1 grid-cols-3 gap-4">
      <Metric label="Unresolved" value={String(errors.unresolved)} emphasize={errors.unresolved > 0} /><Metric
        label="New"
        value={String(errors.new_24h)}
      /><Metric label="Events" value={events.toLocaleString()} />
    </div>
    <div aria-label="Events over the last 24 hours"><Sparkline values={errors.events_24h} /></div>
  </div>
  {#if errors.issues.length === 0}
    <Note>No unresolved issues.</Note>
  {:else}
    <DataTable
      hideHeader
      columns={issueColumns}
      rows={errors.issues}
      rowKey={(issue) => issue.id}
      rowLink={(issue) => `/errors/${issue.short_id || issue.id}`}
    />
  {/if}
  {#snippet actions()}{@render viewAll("/errors")}{/snippet}
</LayerCard>
