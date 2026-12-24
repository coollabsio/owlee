<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { actionLabel } from "@/lib/activity";
  import { api } from "@/lib/api";
  import type { Overview } from "@/lib/api";
  import { useCanEdit, useListScope } from "@/svelte/lib/workspace.svelte";
  import { formatTime, percent, stateLabel } from "@/lib/utils";
  import { timeAgo } from "@/svelte/lib/time.svelte";
  import { tone } from "./helpers.svelte";
  import type { OverviewMonitor } from "./helpers.svelte";
  import UptimeBars from "@/svelte/components/charts/UptimeBars.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import Empty from "@/svelte/components/ui/Empty.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import CardText from "./CardText.svelte";

  const monitorColumns: Column<OverviewMonitor>[] = $derived([
    {
      key: "name",
      header: "Name",
      sort: (monitor) => monitor.name,
      cellClassName: "max-w-[16rem]",
      cell: nameCell,
    },
    {
      key: "state",
      header: "State",
      sort: (monitor) => stateLabel[monitor.state],
      cell: stateCell,
    },
    {
      key: "history",
      header: "History",
      className: "hidden lg:table-cell",
      cellClassName: "w-[30%]",
      cell: historyCell,
    },
    {
      key: "today",
      header: "Today",
      className: "hidden sm:table-cell",
      sort: (monitor) => monitor.uptime_24h,
      cell: todayCell,
    },
    {
      key: "latency",
      header: "Latency",
      className: "hidden md:table-cell",
      sort: (monitor) => (monitor.job_type === "heartbeat" ? null : monitor.avg_latency_ms),
      cell: latencyCell,
    },
    {
      key: "checked",
      header: "Last check",
      sort: (monitor) => monitor.last_checked_at,
      cellClassName: "whitespace-nowrap",
      cell: checkedCell,
    },
  ]);
  const incidentColumns: Column<Overview["incidents"][number]>[] = $derived([
    {
      key: "title",
      header: "Incident",
      cell: titleCell,
    },
    { key: "status", header: "Status", cellClassName: "text-right", cell: statusCell },
  ]);
  const activityColumns: Column<Overview["activity"][number]>[] = $derived([
    { key: "action", header: "Action", cell: actionCell },
    {
      key: "when",
      header: "When",
      cellClassName: "whitespace-nowrap text-right text-[var(--ui-fg-faint)]",
      cell: whenCell,
    },
  ]);
  const scope = $derived(useListScope());
  const canEdit = $derived(useCanEdit());
  const overview = createQuery(() => ({
    queryKey: scope.key("overview"),
    queryFn: () => api<Overview>(scope.path("/api/overview")),
    refetchInterval: 10_000,
  }));
  const monitors = $derived(overview.data?.monitors ?? []);
  const down = $derived(monitors.filter((monitor) => monitor.state === "down").length);
  const degraded = $derived(monitors.filter((monitor) => monitor.state === "degraded").length);
  const summary = $derived(
    monitors.length === 0
      ? { tone: "neutral" as const, title: "Loading", body: "Reading the latest checks." }
      : down === monitors.length
        ? { tone: "error" as const, title: "Major outage", body: "Every monitor is down." }
        : down > 0
          ? {
              tone: "warning" as const,
              title: "Partial outage",
              body: `${down} of ${monitors.length} monitors ${down === 1 ? "is" : "are"} down.`,
            }
          : degraded > 0
            ? {
                tone: "warning" as const,
                title: "Degraded performance",
                body: "Some checks are slower than their threshold.",
              }
            : {
                tone: "success" as const,
                title: "All systems operational",
                body: `${monitors.length} monitors reporting.`,
              },
  );
  const incidents = $derived(overview.data?.incidents ?? []);
  const activity = $derived(overview.data?.activity ?? []);
</script>

{#snippet nameCell(monitor: OverviewMonitor)}<a data-route class="row-link" href={`/monitors/${monitor.id}`}>
    {monitor.name}
  </a>
  <div class="truncate text-[0.6875rem] text-[var(--ui-fg-faint)]">{monitor.url}</div>
{/snippet}
{#snippet stateCell(monitor: OverviewMonitor)}
  <StatusBadge tone={tone(monitor.state)}>
    {stateLabel[monitor.state]}
  </StatusBadge>
{/snippet}
{#snippet historyCell(monitor: OverviewMonitor)}
  <UptimeBars bars={monitor.bars} className="h-6" />
{/snippet}
{#snippet todayCell(monitor: OverviewMonitor)}{percent(monitor.uptime_24h)}{/snippet}
{#snippet latencyCell(monitor: OverviewMonitor)}{monitor.job_type === "heartbeat" || monitor.avg_latency_ms == null
    ? "-"
    : `${monitor.avg_latency_ms} ms`}{/snippet}
{#snippet checkedCell(monitor: OverviewMonitor)}{timeAgo(monitor.last_checked_at)}{/snippet}
{#snippet titleCell(incident: Overview["incidents"][number])}<a
    data-route
    class="row-link"
    href={`/incidents/${incident.id}`}
  >
    {incident.title}
  </a>
  <div class="text-[0.6875rem] text-[var(--ui-fg-faint)]">{formatTime(incident.started_at)}</div>
{/snippet}
{#snippet statusCell(incident: Overview["incidents"][number])}
  <StatusBadge tone={tone(incident.status)}>
    {stateLabel[incident.status]}
  </StatusBadge>
{/snippet}
{#snippet actionCell(event: Overview["activity"][number])}{actionLabel(event.action)}{/snippet}
{#snippet whenCell(event: Overview["activity"][number])}{timeAgo(event.occurred_at)}{/snippet}
{#snippet header()}
  <PageHeader title="Overview" info="Live checks, uptime, and the incidents customers can see." />
{/snippet}
{#if monitors.length === 0 && !overview.isLoading && !overview.error}
  <div class="flex flex-col gap-6">
    {@render header()}
    {#snippet emptyAction()}
      <a data-route class="button button-highlighted" href="/monitors">Create a monitor</a>
    {/snippet}
    <Empty
      title="Nothing is being watched"
      body="Create an HTTP or TCP monitor. The scheduler probes it on the interval you set and opens an incident after repeated failures."
      action={canEdit ? emptyAction : undefined}
    />
  </div>
{:else}
  <div class="flex flex-col gap-6">
    {@render header()}<LayerCard title="System status">
      <p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">{summary.body}</p>
      {#snippet actions()}
        <StatusBadge tone={summary.tone}>{summary.title}</StatusBadge>
      {/snippet}
    </LayerCard>
    {#if overview.error}<p class="field-error">{(overview.error as Error).message}</p>
    {/if}
    <LayerCard title="Monitors" description="30-day history" flush>
      <DataTable
        columns={monitorColumns}
        rows={monitors}
        rowKey={(monitor) => monitor.id}
        rowLink={(monitor) => `/monitors/${monitor.id}`}
        loading={overview.isLoading}
      />
      {#snippet actions()}<a
          data-route
          class="text-[0.6875rem] font-medium text-[var(--ui-fg-faint)] hover:text-[var(--ui-fg)]"
          href="/monitors"
        >
          View all
        </a>{/snippet}
    </LayerCard>
    <div class="grid items-start gap-6 lg:grid-cols-2">
      <LayerCard title="Open incidents" flush>
        {#if incidents.length === 0}
          <CardText
            title="No open incidents"
            body="Incidents open here after repeated failures or when you report one."
          />
        {:else}
          <DataTable
            hideHeader
            columns={incidentColumns}
            rows={incidents}
            rowKey={(incident) => incident.id}
            rowLink={(incident) => `/incidents/${incident.id}`}
          />
        {/if}
      </LayerCard><LayerCard title="Activity" flush>
        {#if activity.length === 0}
          <CardText title="No activity yet" body="Changes to monitors, incidents, and channels show up here." />
        {:else}
          <DataTable hideHeader columns={activityColumns} rows={activity} rowKey={(event) => event.id} />
        {/if}
      </LayerCard>
    </div>
  </div>
{/if}
