<script lang="ts">
  import { keepPreviousData, createInfiniteQuery, createQuery } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { ApiError, api, flattenPages, withCursor } from "@/lib/api";
  import type { LogFacets, LogPage, LogRow, RangeSpec, Tail } from "@/lib/logs";
  import { mergeNewer, resolveRange, TAIL_INTERVAL_MS, TAIL_LIMIT_MS, toggleFilter, writeRange } from "@/lib/logs";
  import { cn } from "@/lib/utils";
  import { useListScope, useWorkspace, withProject } from "@/svelte/lib/workspace.svelte";
  import { LEVEL_TONE, HELP, logTime } from "./helpers.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import CardText from "@/svelte/components/ui/CardText.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import LoadMore from "@/svelte/components/ui/LoadMore.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import SearchBox from "./SearchBox.svelte";
  import RangePicker from "./RangePicker.svelte";
  import TailButton from "./TailButton.svelte";
  import FacetBar from "./FacetBar.svelte";
  import LogPanel from "./LogPanel.svelte";

  let {
    q,
    range,
    selected,
    update,
  }: {
    q: string;
    range: RangeSpec;
    selected: string | null;
    update: (change: (next: URLSearchParams) => void) => void;
  } = $props();
  const scope = $derived(useListScope());
  const { project } = $derived(useWorkspace());
  let anchor = $state(Date.now());

  const bounds = $derived(resolveRange(range, anchor));
  const search = $derived(new URLSearchParams({ q, from: String(bounds.from), to: String(bounds.to) }).toString());
  const logs = createInfiniteQuery(() => ({
    queryKey: scope.key("logs", search),
    queryFn: ({ pageParam }) => api<LogPage>(withCursor(scope.path(`/api/logs?${search}`), pageParam)),
    initialPageParam: "",
    getNextPageParam: (page) => page.nextCursor ?? undefined,
    placeholderData: keepPreviousData,
  }));
  const facets = createQuery(() => ({
    queryKey: scope.key("log-facets", search),
    queryFn: () => api<LogFacets>(scope.path(`/api/logs/facets?${search}`)),
    placeholderData: keepPreviousData,
  }));
  const fields = $derived(logs.error instanceof ApiError ? (logs.error.fields ?? {}) : {});
  let tail = $state<Tail>({ status: "off" });

  let tailRows = $state<LogRow[]>([]);

  let tailError = $state<unknown>(null);

  let tailCursor: string | null = null;
  const firstPage = $derived(logs.data?.pages[0]);
  $effect(() => {
    if (tail.status !== "live") return;
    const until = tail.until;
    let busy = false;
    let cancelled = false;
    const poll = () => {
      if (Date.now() >= until) {
        tail = { status: "expired" };
        return;
      }
      if (busy || document.visibilityState !== "visible" || !tailCursor) return;
      busy = true;
      let more = false;
      // The tail looks at the last hour up to now, whatever range the search shows.
      const now = Date.now();
      const params = new URLSearchParams({
        q,
        from: String(now - 3_600_000),
        to: String(now + 60_000),
        after: tailCursor,
      });
      api<LogPage>(withProject(`/api/logs?${params}`, project))
        .then((page) => {
          if (cancelled) return;
          tailCursor = page.tailCursor;
          more = page.more;
          if (page.items.length > 0) tailRows = mergeNewer(page.items, tailRows);
          tailError = null;
        })
        .catch((error: unknown) => {
          if (!cancelled) tailError = error;
        })
        .finally(() => {
          busy = false;
          // A burst left rows after this page: fetch them now, not on the next tick.
          if (more && !cancelled) poll();
        });
    };
    const timer = setInterval(poll, TAIL_INTERVAL_MS);
    return () => {
      cancelled = true;
      clearInterval(timer);
    };
  });
  const startTail = () => {
    tailCursor ??= firstPage?.tailCursor ?? null;
    tailError = null;
    tail = { status: "live", until: Date.now() + TAIL_LIMIT_MS };
  };
  const rows = $derived(flattenPages([tailRows, ...(logs.data?.pages.map((page) => page.items) ?? [])]));
  const select = (id: string | null) =>
    update((next) => {
      if (id) next.set("log", id);
      else next.delete("log");
    });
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

{#snippet timeCell(row: LogRow)}
  <button type="button" class="row-link" aria-label={`Open log from ${logTime(row.timeMs)}`}>
    {logTime(row.timeMs)}
  </button>
{/snippet}
{#snippet levelCell(row: LogRow)}
  <StatusBadge tone={LEVEL_TONE[row.level]}>{row.level}</StatusBadge>
{/snippet}
{#snippet serviceCell(row: LogRow)}{row.service}{/snippet}
{#snippet bodyCell(row: LogRow)}<span class="block truncate font-mono text-[0.75rem]" title={row.body}>
    {row.body}
  </span>{/snippet}
<div class={cn("grid gap-4", selected && "xl:grid-cols-[minmax(0,1fr)_28rem]")}>
  <LayerCard title="Log stream" info="Newest first." flush>
    <div class="flex flex-col gap-3 border-b border-[var(--ui-divider)] p-3">
      <div class="flex flex-wrap items-start gap-2">
        <SearchBox
          {q}
          error={fields.q}
          label="Search logs"
          placeholder="timeout service:api level:>=warn -env:dev"
          help={HELP}
          onSubmit={(next) =>
            next === q
              ? (anchor = Date.now())
              : update((params) => (next ? params.set("q", next) : params.delete("q")))}
        /><RangePicker
          {range}
          error={fields.to ?? fields.from}
          onChange={(next) => update((params) => writeRange(params, next))}
        />
      </div>
      {#if tail.status === "expired"}<p class="flex items-center gap-2 text-[0.8125rem] text-[var(--ui-fg-faint)]">
          Live tail stopped after 10 minutes.<Button size="sm" onclick={startTail}>Start again</Button>
        </p>
      {/if}
      {#if tailError}
        <ErrorText error={tailError} />
      {/if}
      {#if logs.isError && !fields.q && !fields.to && !fields.from}
        <ErrorText error={logs.error} />
      {/if}
      <FacetBar
        facets={facets.data}
        {q}
        onToggle={(key, value) => update((params) => params.set("q", toggleFilter(q, key, value)))}
      />
    </div>
    {#if logs.isSuccess && rows.length === 0}
      <CardText title="No matching logs" body="No logs match in this range. Widen the range or change the search." />
    {:else}
      <DataTable
        {columns}
        {rows}
        rowKey={(row) => row.id}
        onRowClick={(row) => select(row.id === selected ? null : row.id)}
        rowSelected={(row) => row.id === selected}
        loading={logs.isLoading}
      />
    {/if}
    <LoadMore query={logs} label="Load older" />
    {#snippet actions()}
      <TailButton
        {tail}
        disabled={range.kind === "custom" || !firstPage}
        onStart={startTail}
        onStop={() => (tail = { status: "off" })}
      />
    {/snippet}
  </LayerCard>
  {#if selected}
    <LogPanel id={selected} onClose={() => select(null)} />
  {/if}
</div>
