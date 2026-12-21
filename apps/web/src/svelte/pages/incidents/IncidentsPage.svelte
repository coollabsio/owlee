<script lang="ts">
  import { untrack } from "svelte";
  import { keepPreviousData, createInfiniteQuery } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { api, flattenPages, withCursor } from "@/lib/api";
  import type { Incident, Paged } from "@/lib/api";
  import { useCanEdit, useListScope } from "@/svelte/lib/workspace.svelte";
  import { formatTime, stateLabel } from "@/lib/utils";
  import { statuses, impacts, impactTone, statusTone } from "./helpers.svelte";
  import Search from "reicon-svelte/icons/Search4";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import CardText from "@/svelte/components/ui/CardText.svelte";
  import Empty from "@/svelte/components/ui/Empty.svelte";
  import FilterChips from "@/svelte/components/ui/FilterChips.svelte";
  import FilterValue from "@/svelte/components/ui/FilterValue.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import LoadMore from "@/svelte/components/ui/LoadMore.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import ProjectTag from "@/svelte/components/project/ProjectTag.svelte";
  import IncidentDialog from "./IncidentDialog.svelte";

  const scope = $derived(useListScope());
  const canEdit = $derived(useCanEdit());
  let open = $state(false);

  let search = $state("");

  let impactFilter = $state<Incident["impact"] | null>(null);

  let statusFilter = $state<Incident["status"] | null>(null);

  let needle = $state(untrack(() => search.trim()));
  $effect(() => {
    const value = search.trim();
    const timer = setTimeout(() => (needle = value), 300);
    return () => clearTimeout(timer);
  });
  const filterQuery = $derived(
    new URLSearchParams({
      ...(needle ? { q: needle } : {}),
      ...(impactFilter ? { impact: impactFilter } : {}),
      ...(statusFilter ? { status: statusFilter } : {}),
    }).toString(),
  );
  const query = createInfiniteQuery(() => ({
    queryKey: scope.key("incidents", filterQuery),
    queryFn: ({ pageParam }) =>
      api<Paged<Incident>>(withCursor(scope.path(`/api/incidents?${filterQuery}`), pageParam)),
    initialPageParam: "",
    getNextPageParam: (page) => page.next_cursor ?? undefined,
    placeholderData: keepPreviousData,
  }));
  const loaded = $derived(flattenPages(query.data?.pages.map((page) => page.items)));
  const unfiltered = $derived(!needle && !impactFilter && !statusFilter);
  const columns: Column<Incident>[] = $derived([
    {
      key: "title",
      header: "Incident",
      sort: (incident) => incident.title,
      cellClassName: "max-w-[28rem]",
      cell: titleCell,
    },
    {
      key: "impact",
      header: "Impact",
      sort: (incident) => impacts.findIndex((item) => item.value === incident.impact),
      cell: impactCell,
    },
    {
      key: "status",
      header: "Status",
      sort: (incident) => statuses.findIndex((item) => item.value === incident.status),
      cell: statusCell,
    },
    {
      key: "source",
      header: "Source",
      className: "hidden md:table-cell",
      sort: (incident) => (incident.auto ? "Automatic" : "Manual"),
      cell: sourceCell,
    },
    {
      key: "started",
      header: "Started",
      sort: (incident) => Date.parse(incident.started_at),
      cellClassName: "whitespace-nowrap",
      cell: startedCell,
    },
  ]);
  const filters = $derived([
    ...(impactFilter
      ? [{ key: "impact", label: `Impact: ${stateLabel[impactFilter]}`, onRemove: () => (impactFilter = null) }]
      : []),
    ...(statusFilter
      ? [{ key: "status", label: `Status: ${stateLabel[statusFilter]}`, onRemove: () => (statusFilter = null) }]
      : []),
  ]);
</script>

{#snippet titleCell(incident: Incident)}<a data-route class="row-link" href={`/incidents/${incident.id}`}>
    {incident.title}
  </a><ProjectTag id={incident.project_id} />
  <div class="truncate text-[0.6875rem] text-[var(--ui-fg-faint)]">
    {incident.updates.at(-1)?.message || "-"}
  </div>
{/snippet}
{#snippet impactCell(incident: Incident)}
  <FilterValue
    active={impactFilter === incident.impact}
    label={stateLabel[incident.impact]}
    onToggle={() => (impactFilter = impactFilter === incident.impact ? null : incident.impact)}
  >
    <StatusBadge tone={impactTone(incident.impact)}>{stateLabel[incident.impact]}</StatusBadge>
  </FilterValue>
{/snippet}
{#snippet statusCell(incident: Incident)}
  <FilterValue
    active={statusFilter === incident.status}
    label={stateLabel[incident.status]}
    onToggle={() => (statusFilter = statusFilter === incident.status ? null : incident.status)}
  >
    <StatusBadge tone={statusTone(incident.status)}>{stateLabel[incident.status]}</StatusBadge>
  </FilterValue>
{/snippet}
{#snippet sourceCell(incident: Incident)}{incident.auto ? "Automatic" : "Manual"}{/snippet}
{#snippet startedCell(incident: Incident)}{formatTime(incident.started_at)}{/snippet}
<div class="flex flex-col gap-6">
  <PageHeader
    title="Incidents"
    info="A timeline customers read on the status page. Automatic incidents open after repeated failures."
  />
  {#if unfiltered && query.data && loaded.length === 0 && !query.isPlaceholderData}
    {#snippet emptyAction()}
      <Button variant="primary" onclick={() => (open = true)}>Report incident</Button>
    {/snippet}
    <Empty
      title="No incidents"
      body="When a monitor crosses its failure threshold, Owlee files one. You can also write one by hand."
      action={canEdit ? emptyAction : undefined}
    />
  {:else}{#snippet cardActions()}
      <Button variant="primary" onclick={() => (open = true)}>Report incident</Button>
    {/snippet}
    <LayerCard
      title="All incidents"
      description={query.data
        ? query.hasNextPage
          ? `Newest ${loaded.length}`
          : `${loaded.length} ${unfiltered ? "total" : "matching"}`
        : undefined}
      actions={canEdit ? cardActions : undefined}
      flush
    >
      <div class="flex flex-wrap items-center gap-2 border-b border-[var(--ui-divider)] p-2">
        <div class="relative w-full sm:w-72">
          <Search
            class="pointer-events-none absolute left-3 top-1/2 size-4 -translate-y-1/2 text-[var(--ui-fg-faint)]"
            aria-hidden="true"
          ></Search><Input
            style="padding-left:36px"
            placeholder="Search by title"
            value={search}
            oninput={(event) => (search = event.currentTarget.value)}
            aria-label="Search incidents"
          />
        </div>
        <FilterChips
          {filters}
          onClear={() => {
            impactFilter = null;
            statusFilter = null;
          }}
        />
      </div>
      {#if !query.isLoading && loaded.length === 0}
        <CardText title="No matching incidents" body="Try a different title, or remove a filter." />
      {:else}
        <DataTable
          {columns}
          rows={loaded}
          rowKey={(incident) => incident.id}
          rowLink={(incident) => `/incidents/${incident.id}`}
          loading={query.isLoading}
        /><LoadMore {query} label="Load older incidents" />
      {/if}
    </LayerCard>
  {/if}
  {#if canEdit}
    <IncidentDialog {open} onClose={() => (open = false)} />
  {/if}
</div>
