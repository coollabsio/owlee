<script lang="ts">
  import { keepPreviousData, createQuery } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { ApiError, api } from "@/lib/api";
  import { parseRange, resolveRange, SERVICE_RANGES, writeRange } from "@/lib/logs";
  import { formatDuration, operationTracesPath } from "@/lib/traces";
  import type { OperationRow, ServiceDetail } from "@/lib/traces";
  import { cn, percent } from "@/lib/utils";
  import { useListScope } from "@/svelte/lib/workspace.svelte";
  import { route } from "@/svelte/lib/router.svelte";
  import { useUpdateParams, withRange, LATENCY_COLORS } from "./helpers.svelte";
  import SeriesChart from "@/svelte/components/charts/SeriesChart.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import CardText from "@/svelte/components/ui/CardText.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import Skeleton from "@/svelte/components/ui/Skeleton.svelte";
  import RangePicker from "@/svelte/pages/logs/RangePicker.svelte";
  import TracesTabs from "./TracesTabs.svelte";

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
  const { service = "" } = $derived(route.params);
  const params = $derived(new URLSearchParams(route.search));
  const update = useUpdateParams();
  const scope = $derived(useListScope());
  const source = $derived(params.get("source") ?? "");
  const range = $derived(parseRange(params, SERVICE_RANGES));
  let anchor = $state(Date.now());

  const bounds = $derived(resolveRange(range, anchor, SERVICE_RANGES));
  const search = $derived(
    new URLSearchParams({ ...(source ? { source } : {}), from: String(bounds.from), to: String(bounds.to) }).toString(),
  );
  const detail = createQuery(() => ({
    queryKey: scope.key("service", service, search),
    queryFn: () => api<ServiceDetail>(scope.path(`/api/services/${encodeURIComponent(service)}?${search}`)),
    placeholderData: keepPreviousData,
  }));
  const fields = $derived(detail.error instanceof ApiError ? (detail.error.fields ?? {}) : {});
  const data = $derived(detail.data);
  const series = $derived(data?.series ?? []);
  const times = $derived(series.map((point) => point.t));
  const path = (row: OperationRow) => operationTracesPath(service, row.operation, bounds.from, bounds.to);
  const columns: Column<OperationRow>[] = $derived([
    {
      key: "operation",
      header: "Operation",
      sort: (row) => row.operation,
      cellClassName: "max-w-0 w-full",
      cell: operationCell,
    },
    ...countColumns<OperationRow>(),
    ...latencyColumns<OperationRow>(),
  ]);
  const count = (value: number) => Math.round(value).toLocaleString();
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
{#snippet operationCell(row: OperationRow)}<a
    data-route
    class="row-link block truncate font-mono text-[0.75rem]"
    href={path(row)}
    title={row.operation}
  >
    {row.operation}
  </a>{/snippet}
<div class="flex flex-col gap-6">
  <PageHeader title={service || "(none)"} keepTitle>
    {#snippet description()}<a
        data-route
        class="hover:text-[var(--ui-fg)]"
        href={withRange("/traces/services", range, SERVICE_RANGES)}
      >
        Services
      </a>{#if data}{` · one point per ${formatDuration(data.bucketMs)}`}{/if}
    {/snippet}
    {#snippet actions()}<a data-route class="button" href={operationTracesPath(service, "", bounds.from, bounds.to)}>
        View traces
      </a>{/snippet}
  </PageHeader><TracesTabs />{#key JSON.stringify(range)}<RangePicker
      {range}
      options={SERVICE_RANGES}
      error={fields.to ?? fields.from}
      onChange={(next) => {
        anchor = Date.now();
        update((params) => writeRange(params, next, SERVICE_RANGES));
      }}
    />{/key}{#if detail.isError && !fields.to && !fields.from}
    <ErrorText error={detail.error} />
  {/if}
  <div class="grid gap-4 lg:grid-cols-3">
    <LayerCard title="Requests">
      {#if detail.isLoading}
        <Skeleton className="h-36 w-full" />
      {:else}
        <SeriesChart
          label="Requests per bucket"
          {times}
          format={count}
          lines={[{ label: "Requests", color: "var(--ui-accent)", values: series.map((point) => point.requests) }]}
        />
      {/if}
    </LayerCard><LayerCard title="Errors">
      {#if detail.isLoading}
        <Skeleton className="h-36 w-full" />
      {:else}
        <SeriesChart
          label="Errors per bucket"
          {times}
          format={count}
          lines={[{ label: "Errors", color: "var(--ui-error)", values: series.map((point) => point.errors) }]}
        />
      {/if}
    </LayerCard><LayerCard title="Latency">
      {#if detail.isLoading}
        <Skeleton className="h-36 w-full" />
      {:else}
        <SeriesChart
          label="Latency percentiles per bucket"
          {times}
          format={formatDuration}
          lines={[
            { label: "p50", color: LATENCY_COLORS.p50, values: series.map((point) => point.p50Ms) },
            { label: "p95", color: LATENCY_COLORS.p95, values: series.map((point) => point.p95Ms) },
            { label: "p99", color: LATENCY_COLORS.p99, values: series.map((point) => point.p99Ms) },
          ]}
        />
      {/if}
    </LayerCard>
  </div>
  <LayerCard title="Operations" flush>
    {#if detail.isSuccess && data && data.operations.length === 0}
      <CardText title="No requests" body="No requests in this range." />
    {:else}
      <DataTable
        {columns}
        rows={data?.operations ?? []}
        rowKey={(row) => row.operation}
        rowLink={path}
        loading={detail.isLoading}
      />
    {/if}
  </LayerCard>
</div>
