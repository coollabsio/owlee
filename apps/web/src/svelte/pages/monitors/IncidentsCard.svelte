<script lang="ts">
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import type { MonitorDetail } from "@/lib/api";
  import { stateLabel } from "@/lib/utils";
  import { span } from "@/svelte/lib/time.svelte";
  import { statusTone as incidentTone } from "@/svelte/pages/incidents/helpers.svelte";
  import type { MonitorIncident } from "./helpers.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import CardText from "@/svelte/components/ui/CardText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import Ago from "./Ago.svelte";
  let { incidents }: { incidents: MonitorDetail["incidents"] } = $props();
  const incidentColumns: Column<MonitorIncident>[] = $derived([
    {
      key: "title",
      header: "Incident",
      sort: (incident) => incident.title,
      cell: titleCell,
    },
    {
      key: "status",
      header: "Status",
      sort: (incident) => stateLabel[incident.status],
      cell: statusCell,
    },
    {
      key: "started",
      header: "Started",
      sort: (incident) => Date.parse(incident.started_at),
      cellClassName: "whitespace-nowrap",
      cell: startedCell,
    },
    {
      key: "duration",
      header: "Duration",
      sort: (incident) =>
        (incident.resolved_at ? Date.parse(incident.resolved_at) : Date.now()) - Date.parse(incident.started_at),
      cellClassName: "whitespace-nowrap",
      cell: durationCell,
    },
  ]);
</script>

{#snippet titleCell(incident: MonitorIncident)}<a data-route class="row-link" href={`/incidents/${incident.id}`}>
    {incident.title}
  </a>{/snippet}
{#snippet statusCell(incident: MonitorIncident)}
  <StatusBadge tone={incidentTone(incident.status)}>
    {stateLabel[incident.status]}
  </StatusBadge>
{/snippet}
{#snippet startedCell(incident: MonitorIncident)}
  <Ago at={incident.started_at} />
{/snippet}
{#snippet durationCell(incident: MonitorIncident)}{incident.resolved_at
    ? span(incident.started_at, incident.resolved_at)
    : `${span(incident.started_at)} so far`}{/snippet}
<LayerCard title="Incidents" description="The last 10 for this monitor." flush>
  {#if incidents.length === 0}
    <CardText title="No incidents" body="An incident opens when the checks fail enough times in a row." />
  {:else}
    <DataTable
      columns={incidentColumns}
      rows={incidents}
      rowKey={(incident) => incident.id}
      rowLink={(incident) => `/incidents/${incident.id}`}
    />
  {/if}
</LayerCard>
