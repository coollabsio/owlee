<script lang="ts">
  import { untrack } from "svelte";
  import { createQuery } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { nextSort } from "@/svelte/components/data-table/helpers.svelte";
  import { api } from "@/lib/api";
  import type { Monitor } from "@/lib/api";
  import { useCanEdit, useListScope } from "@/svelte/lib/workspace.svelte";
  import { cn, percent, stateLabel } from "@/lib/utils";
  import { route, setParams } from "@/svelte/lib/router.svelte";
  import {
    shownState,
    stateRank,
    stateTone,
    epoch,
    tabs,
    defaultSort,
    parseView,
    listSearch,
    useMonitorLabel,
  } from "./helpers.svelte";
  import type { Tab, SortKey, ListView } from "./helpers.svelte";
  import Search from "reicon-svelte/icons/Search4";
  import UptimeBars from "@/svelte/components/charts/UptimeBars.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import CardText from "@/svelte/components/ui/CardText.svelte";
  import Empty from "@/svelte/components/ui/Empty.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import ProjectTag from "@/svelte/components/project/ProjectTag.svelte";
  import Ago from "./Ago.svelte";
  import MonitorDialog from "./MonitorDialog.svelte";

  const scope = $derived(useListScope());
  const query = createQuery(() => ({
    queryKey: scope.key("monitors"),
    queryFn: () => api<Monitor[]>(scope.path("/api/monitors")),
    refetchInterval: 10_000,
  }));
  const label = useMonitorLabel();
  const canEdit = $derived(useCanEdit());
  let open = $state(false);

  const params = $derived(new URLSearchParams(route.search));
  const view = $derived(parseView(params));
  let draft = $state(untrack(() => view.q));

  const { key } = $derived(route);
  const navigationType = $derived(route.action);
  let seenKey = $state(untrack(() => key));

  $effect(() => {
    if (key !== seenKey) {
      seenKey = key;
      if (navigationType === "POP") draft = view.q;
    }
  });
  const setView = (patch: Partial<ListView>, replace = false) =>
    setParams(listSearch({ ...parseView(new URLSearchParams(window.location.search)), ...patch }), { replace });
  const all = $derived(query.data ?? []);
  const needle = $derived(draft.trim().toLowerCase());
  const matching = $derived(
    all
      .filter(
        (monitor) =>
          !needle || monitor.name.toLowerCase().includes(needle) || monitor.url.toLowerCase().includes(needle),
      )
      .sort((a, b) => Number(b.active) - Number(a.active)),
  );
  const counts = $derived(
    Object.fromEntries(
      tabs.map((tab) => [
        tab.id,
        tab.id === "all" ? matching.length : matching.filter((monitor) => shownState(monitor) === tab.id).length,
      ]),
    ) as Record<Tab, number>,
  );
  const rows = $derived(
    view.state === "all" ? matching : matching.filter((monitor) => shownState(monitor) === view.state),
  );
  const columns: Column<Monitor, SortKey>[] = $derived([
    {
      key: "name",
      header: "Name",
      sort: (monitor) => monitor.name,
      cell: nameCell,
    },
    {
      key: "state",
      header: "State",
      sort: (monitor) => stateRank[shownState(monitor)],
      cell: stateCell,
    },
    {
      key: "today",
      header: "Today",
      className: "hidden md:table-cell",
      sort: (monitor) => monitor.uptime_24h,
      cell: todayCell,
    },
    {
      key: "month",
      header: "30 days",
      className: "hidden sm:table-cell",
      sort: (monitor) => monitor.uptime_30d,
      cell: monthCell,
    },
    {
      key: "checked",
      header: "Last check",
      sort: (monitor) => epoch(monitor.last_checked_at),
      cellClassName: "whitespace-nowrap",
      cell: checkedCell,
    },
  ]);
  const toggle = (key: SortKey) => setView({ sort: nextSort(view.sort, key) ?? defaultSort });
</script>

{#snippet nameCell(monitor: Monitor)}<a data-route class="row-link" href={`/monitors/${monitor.id}`}>
    {monitor.name}
  </a><ProjectTag id={monitor.project_id} />
  <div class="truncate text-[0.6875rem] text-[var(--ui-fg-faint)]">{label(monitor)}</div>
{/snippet}
{#snippet stateCell(monitor: Monitor)}
  <StatusBadge tone={stateTone[shownState(monitor)]}>
    {stateLabel[shownState(monitor)]}
  </StatusBadge>
{/snippet}
{#snippet todayCell(monitor: Monitor)}{percent(monitor.uptime_24h)}{/snippet}
{#snippet monthCell(monitor: Monitor)}
  <div class="flex items-center gap-3">
    <UptimeBars bars={monitor.bars} className="hidden h-5 w-32 lg:flex" /><span class="tabular-nums">
      {percent(monitor.uptime_30d)}
    </span>
  </div>
{/snippet}
{#snippet checkedCell(monitor: Monitor)}
  <Ago at={monitor.last_checked_at} />
{/snippet}
<div class="flex flex-col gap-6">
  <PageHeader
    title="Monitors"
    info="HTTP and TCP checks from this server. Heartbeat monitors wait for a ping. Agents add checks from their own config files."
  />
  {#if all.length === 0 && !query.isLoading}
    {#snippet emptyAction()}
      <Button variant="primary" onclick={() => (open = true)}>New monitor</Button>
    {/snippet}
    <Empty
      title="No monitors"
      body="Paste a URL or a host:port, or create a heartbeat monitor that waits for a ping."
      action={canEdit ? emptyAction : undefined}
    />
  {:else}{#snippet cardActions()}
      <Button variant="primary" onclick={() => (open = true)}>New monitor</Button>
    {/snippet}
    <LayerCard
      title="All monitors"
      description={query.data ? `${all.length} total` : undefined}
      actions={canEdit ? cardActions : undefined}
      flush
    >
      <div class="min-w-0 border-b border-[var(--ui-divider)] px-3">
        <nav class="-mb-px flex gap-1 overflow-x-auto overflow-y-hidden" aria-label="Monitor state">
          {#each tabs as tab}
            <button
              type="button"
              aria-current={tab.id === view.state ? "page" : undefined}
              class={cn(
                "h-10 shrink-0 border-b-2 px-2.5 text-[0.8125rem] font-medium transition-colors",
                tab.id === view.state
                  ? "border-[var(--ui-accent)] text-[var(--ui-fg)]"
                  : "border-transparent text-[var(--ui-fg-faint)] hover:text-[var(--ui-fg)]",
              )}
              onclick={() => setView({ state: tab.id })}
            >
              {tab.label}{#if query.data}<span class="ml-1.5 font-normal tabular-nums text-[var(--ui-fg-faint)]">
                  {counts[tab.id]}
                </span>{/if}
            </button>
          {/each}
        </nav>
      </div>
      <div class="flex flex-wrap items-center gap-2 border-b border-[var(--ui-divider)] p-2">
        <div class="relative w-full sm:w-72">
          <Search
            class="pointer-events-none absolute left-3 top-1/2 size-4 -translate-y-1/2 text-[var(--ui-fg-faint)]"
            aria-hidden="true"
          ></Search><Input
            style="padding-left:36px"
            placeholder="Search by name or URL"
            value={draft}
            oninput={(event) => {
              draft = event.currentTarget.value;
              setView({ q: event.currentTarget.value }, true);
            }}
            aria-label="Search monitors"
          />
        </div>
      </div>
      {#if !query.isLoading && rows.length === 0}
        <CardText
          title="No matching monitors"
          body={view.state === "all"
            ? "Try a different name or URL."
            : `No ${tabs.find((tab) => tab.id === view.state)?.label.toLowerCase()} monitors${needle ? " match the search" : ""}.`}
        />
      {:else}
        <DataTable
          {columns}
          {rows}
          rowKey={(monitor) => monitor.id}
          rowLink={(monitor) => `/monitors/${monitor.id}`}
          loading={query.isLoading}
          sort={view.sort}
          onSort={toggle}
        />
      {/if}
    </LayerCard>
  {/if}
  {#if canEdit}
    <MonitorDialog {open} onClose={() => (open = false)} />
  {/if}
</div>
