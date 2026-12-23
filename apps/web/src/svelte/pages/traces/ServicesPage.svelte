<script lang="ts">
  import { keepPreviousData, createQuery } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { ApiError, api } from "@/lib/api";
  import { parseRange, resolveRange, SERVICE_RANGES, writeRange } from "@/lib/logs";
  import { formatDuration, servicePath } from "@/lib/traces";
  import type { ServiceRow } from "@/lib/traces";
  import { cn, percent } from "@/lib/utils";
  import { useListScope } from "@/svelte/lib/workspace.svelte";
  import { route } from "@/svelte/lib/router.svelte";
  import { useUpdateParams, withRange } from "./helpers.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import CardText from "@/svelte/components/ui/CardText.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import RangePicker from "@/svelte/pages/logs/RangePicker.svelte";
  import TracesTabs from "./TracesTabs.svelte";
  import ServiceName from "./ServiceName.svelte";

  const latencyColumns = <T extends { p50Ms: number; p95Ms: number; p99Ms: number }>(): Column<T>[] =>
    (["p50Ms", "p95Ms", "p99Ms"] as const).map((key) => ({
      key,
      header: key.slice(0, 3),
      sort: (row: T) => row[key],
      cellClassName: "whitespace-nowrap text-right font-mono text-[0.75rem]",
      cell: key === "p50Ms" ? p50 : key === "p95Ms" ? p95 : p99,
    }));
  function countColumns<T extends { requests: number; errorRate: number }>(): Column<T>[] {
    return [
      {
        key: "requests",
        header: "Requests",
        sort: (row) => row.requests,
        cellClassName: "text-right font-mono text-[0.75rem]",
        cell: requestsCell,
      },
      {
        key: "errorRate",
        header: "Error rate",
        sort: (row) => row.errorRate,
        cellClassName: "text-right font-mono text-[0.75rem]",
        cell: errorRateCell,
      },
    ];
  }
  const params = $derived(new URLSearchParams(route.search));
  const update = useUpdateParams();
  const scope = $derived(useListScope());
  const range = $derived(parseRange(params, SERVICE_RANGES));
  let anchor = $state(Date.now());

  const bounds = $derived(resolveRange(range, anchor, SERVICE_RANGES));
  const search = $derived(new URLSearchParams({ from: String(bounds.from), to: String(bounds.to) }).toString());
  const services = createQuery(() => ({
    queryKey: scope.key("services", search),
    queryFn: () => api<{ items: ServiceRow[] }>(scope.path(`/api/services?${search}`)),
    placeholderData: keepPreviousData,
  }));
  const fields = $derived(services.error instanceof ApiError ? (services.error.fields ?? {}) : {});
  const path = (row: ServiceRow) => withRange(servicePath(row.service, row.sourceId), range, SERVICE_RANGES);
  const columns: Column<ServiceRow>[] = $derived([
    {
      key: "service",
      header: "Service",
      sort: (row) => row.service,
      cellClassName: "text-[0.8125rem]",
      cell: serviceCell,
    },
    {
      key: "source",
      header: "Source",
      sort: (row) => row.sourceName,
      cellClassName: "text-[0.8125rem] text-[var(--ui-fg-dim)]",
      cell: sourceCell,
    },
    ...countColumns<ServiceRow>(),
    ...latencyColumns<ServiceRow>(),
  ]);
</script>

{#snippet p50(row: { p50Ms: number })}{formatDuration(row.p50Ms)}{/snippet}
{#snippet p95(row: { p95Ms: number })}{formatDuration(row.p95Ms)}{/snippet}
{#snippet p99(row: { p99Ms: number })}{formatDuration(row.p99Ms)}{/snippet}
{#snippet requestsCell(row: { requests: number; errorRate: number })}{row.requests.toLocaleString()}{/snippet}
{#snippet errorRateCell(row: { requests: number; errorRate: number })}<span
    class={cn(row.errorRate > 0 && "text-[var(--ui-error)]")}
  >
    {percent(row.errorRate)}
  </span>{/snippet}
{#snippet serviceCell(row: ServiceRow)}<a data-route class="row-link" href={path(row)}>
    <ServiceName service={row.service} />
  </a>{/snippet}
{#snippet sourceCell(row: ServiceRow)}{row.sourceName}{/snippet}
<div class="flex flex-col gap-6">
  <PageHeader title="Traces" info="Request rate, errors, and latency of the entry spans of each service." /><TracesTabs
  /><LayerCard title="Services" info="Entry spans of each service." flush>
    <div class="flex flex-col gap-3 border-b border-[var(--ui-divider)] p-3">
      {#key JSON.stringify(range)}<RangePicker
          {range}
          options={SERVICE_RANGES}
          error={fields.to ?? fields.from}
          onChange={(next) => {
            anchor = Date.now();
            update((params) => writeRange(params, next, SERVICE_RANGES));
          }}
        />{/key}{#if services.isError && !fields.to && !fields.from}
        <ErrorText error={services.error} />
      {/if}
    </div>
    {#if services.isSuccess && services.data.items.length === 0}
      <CardText
        title="No services"
        body="No service sent spans in this range. Services show up once a source sends traces."
      />
    {:else}
      <DataTable
        {columns}
        rows={services.data?.items ?? []}
        rowKey={(row) => `${row.sourceId}:${row.service}`}
        rowLink={path}
        loading={services.isLoading}
      />
    {/if}
  </LayerCard>
</div>
