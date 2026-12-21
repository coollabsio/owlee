<script lang="ts">
  import { keepPreviousData, createInfiniteQuery } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { ApiError, api, flattenPages, withCursor } from "@/lib/api";
  import { hasFilter, resolveRange, toggleFilter, writeRange } from "@/lib/logs";
  import type { RangeSpec } from "@/lib/logs";
  import { formatDuration, tracePath } from "@/lib/traces";
  import type { TraceListPage, TraceRow } from "@/lib/traces";
  import { cn } from "@/lib/utils";
  import { useListScope } from "@/svelte/lib/workspace.svelte";
  import { logTime } from "@/svelte/pages/logs/helpers.svelte";
  import { STATUS_TONE, HELP, useUpdateParams } from "./helpers.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import CardText from "@/svelte/components/ui/CardText.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import LoadMore from "@/svelte/components/ui/LoadMore.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import FacetButton from "@/svelte/pages/logs/FacetButton.svelte";
  import RangePicker from "@/svelte/pages/logs/RangePicker.svelte";
  import SearchBox from "@/svelte/pages/logs/SearchBox.svelte";
  import ServiceName from "./ServiceName.svelte";
  let { q, range }: { q: string; range: RangeSpec } = $props();
  const scope = $derived(useListScope());
  const update = useUpdateParams();
  let anchor = $state(Date.now());

  const bounds = $derived(resolveRange(range, anchor));
  const search = $derived(new URLSearchParams({ q, from: String(bounds.from), to: String(bounds.to) }).toString());
  const traces = createInfiniteQuery(() => ({
    queryKey: scope.key("traces", search),
    queryFn: ({ pageParam }) => api<TraceListPage>(withCursor(scope.path(`/api/traces?${search}`), pageParam)),
    initialPageParam: "",
    getNextPageParam: (page) => page.nextCursor ?? undefined,
    placeholderData: keepPreviousData,
  }));
  const fields = $derived(traces.error instanceof ApiError ? (traces.error.fields ?? {}) : {});
  const rows = $derived(
    flattenPages(
      traces.data?.pages.map((page) => page.items.map((row) => ({ ...row, id: `${row.traceId}:${row.spanId}` }))),
    ),
  );
  const setQuery = (next: string) => update((params) => (next ? params.set("q", next) : params.delete("q")));
  const columns: Column<TraceRow & { id: string }>[] = $derived([
    {
      key: "time",
      header: "Time",
      cellClassName: "whitespace-nowrap font-mono text-[0.75rem] text-[var(--ui-fg-dim)]",
      cell: timeCell,
    },
    { key: "service", header: "Service", cellClassName: "max-w-40 truncate text-[0.8125rem]", cell: serviceCell },
    {
      key: "operation",
      header: "Operation",
      cellClassName: "max-w-0 w-full",
      cell: operationCell,
    },
    {
      key: "duration",
      header: "Duration",
      cellClassName: "whitespace-nowrap text-right font-mono text-[0.75rem]",
      cell: durationCell,
    },
    { key: "status", header: "Status", cellClassName: "w-24", cell: statusCell },
    {
      key: "http",
      header: "HTTP",
      cellClassName: "w-16 font-mono text-[0.75rem]",
      cell: httpCell,
    },
  ]);
</script>

{#snippet timeCell(row: TraceRow & { id: string })}<a
    data-route
    class="row-link"
    href={tracePath(row.traceId, row.spanId)}
  >
    {logTime(row.startMs)}
  </a>{/snippet}
{#snippet serviceCell(row: TraceRow & { id: string })}<ServiceName service={row.service} />
{/snippet}
{#snippet operationCell(row: TraceRow & { id: string })}<span
    class="block truncate font-mono text-[0.75rem]"
    title={row.operation}
  >
    {row.operation}
  </span>{/snippet}
{#snippet durationCell(row: TraceRow & { id: string })}{formatDuration(row.durationMs)}{/snippet}
{#snippet statusCell(row: TraceRow & { id: string })}<StatusBadge tone={STATUS_TONE[row.status]}>
    {row.status}
  </StatusBadge>
{/snippet}
{#snippet httpCell(row: TraceRow & { id: string })}{#if row.httpStatus === null}{""}{:else}<span
      class={cn(row.httpStatus >= 500 && "text-[var(--ui-error)]")}
    >
      {row.httpStatus}
    </span>{/if}
{/snippet}
<LayerCard title="Spans" info="Newest first." flush>
  <div class="flex flex-col gap-3 border-b border-[var(--ui-divider)] p-3">
    <div class="flex flex-wrap items-start gap-2">
      <SearchBox
        {q}
        error={fields.q}
        label="Search traces"
        placeholder="service:api duration:>500ms status:error"
        help={HELP}
        onSubmit={(next) => (next === q ? (anchor = Date.now()) : setQuery(next))}
      /><RangePicker
        {range}
        error={fields.to ?? fields.from}
        onChange={(next) => update((params) => writeRange(params, next))}
      />
    </div>
    <div class="flex flex-wrap items-center gap-1.5">
      <FacetButton
        active={hasFilter(q, "status", "error")}
        onClick={() => setQuery(toggleFilter(q, "status", "error"))}
      >
        Errors only
      </FacetButton><FacetButton
        active={hasFilter(q, "duration", ">1s")}
        onClick={() => setQuery(toggleFilter(q, "duration", ">1s"))}
      >
        Slower than 1 s
      </FacetButton>
    </div>
    {#if traces.isError && !fields.q && !fields.to && !fields.from}
      <ErrorText error={traces.error} />
    {/if}
  </div>
  {#if traces.isSuccess && rows.length === 0}
    <CardText title="No matching spans" body="No traces match in this range. Widen the range or change the search." />
  {:else}
    <DataTable
      {columns}
      {rows}
      rowKey={(row) => row.id}
      rowLink={(row) => tracePath(row.traceId, row.spanId)}
      loading={traces.isLoading}
    />
  {/if}
  <LoadMore query={traces} label="Load older" />
</LayerCard>
