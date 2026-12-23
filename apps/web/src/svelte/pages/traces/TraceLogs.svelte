<script lang="ts">
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import type { LogRow } from "@/lib/logs";
  import { traceLogsPath } from "@/lib/logs";
  import type { TraceDetail } from "@/lib/traces";
  import { LEVEL_TONE, logTime } from "@/svelte/pages/logs/helpers.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import CardText from "@/svelte/components/ui/CardText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  let { trace }: { trace: TraceDetail } = $props();
  const search = $derived(traceLogsPath(trace.traceId, new Date(trace.startMs).toISOString()));
  const logPath = (row: LogRow) => `${search}&log=${encodeURIComponent(row.id)}`;
  const columns: Column<LogRow>[] = $derived([
    {
      key: "time",
      header: "Time",
      cellClassName: "whitespace-nowrap font-mono text-[0.75rem] text-[var(--ui-fg-dim)]",
      cell: timeCell,
    },
    { key: "level", header: "Level", cellClassName: "w-24", cell: levelCell },
    { key: "service", header: "Service", cellClassName: "max-w-40 truncate text-[0.8125rem]", cell: serviceCell },
    {
      key: "body",
      header: "Message",
      cellClassName: "max-w-0 w-full",
      cell: bodyCell,
    },
  ]);
</script>

{#snippet timeCell(row: LogRow)}<a data-route class="row-link" href={logPath(row)}>{logTime(row.timeMs)}</a>{/snippet}
{#snippet levelCell(row: LogRow)}
  <StatusBadge tone={LEVEL_TONE[row.level]}>{row.level}</StatusBadge>
{/snippet}
{#snippet serviceCell(row: LogRow)}{row.service}{/snippet}
{#snippet bodyCell(row: LogRow)}<span class="block truncate font-mono text-[0.75rem]" title={row.body}>
    {row.body}
  </span>{/snippet}
<LayerCard title="Logs" description={trace.logs.length >= 200 ? "The first 200 logs of the trace." : undefined} flush>
  {#if trace.logs.length === 0}
    <CardText title="No logs" body="No logs carry this trace id." />
  {:else}
    <DataTable {columns} rows={trace.logs} rowKey={(row) => row.id} rowLink={logPath} />
  {/if}
  {#snippet actions()}<a data-route class="button" href={search}>Search these logs</a>{/snippet}
</LayerCard>
