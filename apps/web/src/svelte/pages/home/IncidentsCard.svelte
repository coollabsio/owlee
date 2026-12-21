<script lang="ts">
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import type { Dashboard, DashboardIncident } from "@/lib/api";
  import { duration, stateLabel } from "@/lib/utils";
  import { tone } from "./helpers.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import Note from "./Note.svelte";
  let { incidents }: { incidents: Dashboard["incidents"] } = $props();
  const incidentColumns: Column<DashboardIncident>[] = $derived([
    {
      key: "title",
      header: "Incident",
      cell: titleCell,
    },
    { key: "status", header: "Status", cellClassName: "text-right", cell: statusCell },
  ]);
</script>

{#snippet viewAll(to: string, label = "View all")}<a
    data-route
    class="text-[0.6875rem] font-medium text-[var(--ui-fg-faint)] hover:text-[var(--ui-fg)]"
    href={to}
  >
    {label}
  </a>{/snippet}
{#snippet titleCell(incident: DashboardIncident)}<a data-route class="row-link" href={`/incidents/${incident.id}`}>
    {incident.title}
  </a>
  <div class="text-[0.6875rem] text-[var(--ui-fg-faint)]">
    {stateLabel[incident.impact] ?? incident.impact} · {duration(incident.started_at)}
  </div>
{/snippet}
{#snippet statusCell(incident: DashboardIncident)}
  <StatusBadge tone={tone(incident.status)}>
    {stateLabel[incident.status] ?? incident.status}
  </StatusBadge>
{/snippet}
<LayerCard title="Open incidents" description={incidents.open > 0 ? `${incidents.open} open` : undefined} flush>
  {#if incidents.items.length === 0}
    <Note>No open incidents.</Note>
  {:else}
    <DataTable
      hideHeader
      columns={incidentColumns}
      rows={incidents.items}
      rowKey={(incident) => incident.id}
      rowLink={(incident) => `/incidents/${incident.id}`}
    />
  {/if}
  {#snippet actions()}{@render viewAll("/incidents")}{/snippet}
</LayerCard>
