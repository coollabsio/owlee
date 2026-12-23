<script lang="ts">
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import type { Dashboard, DashboardFailing } from "@/lib/api";
  import { duration, percent, stateLabel } from "@/lib/utils";
  import { tone, summary } from "./helpers.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import Note from "./Note.svelte";
  import Metric from "./Metric.svelte";
  let { data }: { data: Dashboard } = $props();
  const failingColumns: Column<DashboardFailing>[] = $derived([
    {
      key: "name",
      header: "Failing",
      sort: (monitor) => monitor.name,
      cellClassName: "max-w-[16rem]",
      cell: nameCell,
    },
    {
      key: "state",
      header: "State",
      sort: (monitor) => stateLabel[monitor.state] ?? monitor.state,
      cell: stateCell,
    },
    // Negated so ascending puts the shortest outage first, like the duration it shows.
    {
      key: "for",
      header: "For",
      cellClassName: "whitespace-nowrap",
      sort: (monitor) => (monitor.since ? -Date.parse(monitor.since) : null),
      cell: forCell,
    },
    {
      key: "today",
      header: "Today",
      className: "hidden sm:table-cell",
      sort: (monitor) => monitor.uptime_today,
      cell: todayCell,
    },
    {
      key: "latency",
      header: "Latency",
      className: "hidden md:table-cell",
      sort: (monitor) => monitor.avg_latency_ms,
      cell: latencyCell,
    },
  ]);
  const { monitors } = $derived(data);
  const count = $derived(monitors.up + monitors.down + monitors.degraded + monitors.pending + monitors.paused);
  const failing = $derived(monitors.down + monitors.degraded);
  const status = $derived(summary(data));
  const extra = $derived(
    [
      monitors.pending > 0 ? `${monitors.pending} pending` : null,
      monitors.paused > 0 ? `${monitors.paused} paused` : null,
    ].filter(Boolean),
  );
</script>

{#snippet viewAll(to: string, label = "View all")}<a
    data-route
    class="text-[0.6875rem] font-medium text-[var(--ui-fg-faint)] hover:text-[var(--ui-fg)]"
    href={to}
  >
    {label}
  </a>{/snippet}
{#snippet nameCell(monitor: DashboardFailing)}<a data-route class="row-link" href={`/monitors/${monitor.id}`}>
    {monitor.name}
  </a>
  <div class="truncate text-[0.6875rem] text-[var(--ui-fg-faint)]">{monitor.url}</div>
{/snippet}
{#snippet stateCell(monitor: DashboardFailing)}
  <StatusBadge tone={tone(monitor.state)}>
    {stateLabel[monitor.state] ?? monitor.state}
  </StatusBadge>
{/snippet}
{#snippet forCell(monitor: DashboardFailing)}{duration(monitor.since)}{/snippet}
{#snippet todayCell(monitor: DashboardFailing)}{percent(monitor.uptime_today)}{/snippet}
{#snippet latencyCell(monitor: DashboardFailing)}{monitor.avg_latency_ms == null
    ? "-"
    : `${monitor.avg_latency_ms} ms`}{/snippet}
<LayerCard
  title="Monitors"
  description={failing > monitors.failing.length
    ? `Showing ${monitors.failing.length} of ${failing} failing`
    : undefined}
  flush
>
  {#if count === 0}
    <Note>
      No monitors yet. <a data-route class="auth-text-link" href="/monitors">Create a monitor</a>
    </Note>
  {:else}
    <div class="grid grid-cols-2 gap-6 border-b border-[var(--ui-divider)] px-4 py-4 sm:grid-cols-3 xl:grid-cols-5">
      <Metric label="Up" value={String(monitors.up)} /><Metric
        label="Down"
        value={String(monitors.down)}
        emphasize={monitors.down > 0}
      /><Metric label="Degraded" value={String(monitors.degraded)} /><Metric
        label="Uptime today"
        value={percent(monitors.uptime_today)}
      /><Metric
        label="Response today"
        value={monitors.avg_latency_ms == null ? "-" : `${monitors.avg_latency_ms} ms`}
      />
    </div>
    {#if extra.length > 0}<p
        class="border-b border-[var(--ui-divider)] px-4 py-2 text-[0.75rem] text-[var(--ui-fg-faint)]"
      >
        {extra.join(" · ")}
      </p>
    {/if}
    {#if monitors.failing.length === 0}
      <Note>Nothing is failing.</Note>
    {:else}
      <DataTable
        columns={failingColumns}
        rows={monitors.failing}
        rowKey={(monitor) => monitor.id}
        rowLink={(monitor) => `/monitors/${monitor.id}`}
      />
    {/if}
  {/if}
  {#snippet actions()}
    <StatusBadge tone={status.tone}>{status.title}</StatusBadge>{@render viewAll("/monitors")}{/snippet}
</LayerCard>
