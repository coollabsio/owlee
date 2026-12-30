<script lang="ts">
  import {
    keepPreviousData,
    createInfiniteQuery,
    createMutation,
    createQuery,
    useQueryClient,
  } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { api, flattenPages, withCursor } from "@/lib/api";
  import type { ErrorApp, Issue, IssueFeed } from "@/lib/api";
  import { useCanEdit, useListScope } from "@/svelte/lib/workspace.svelte";
  import { cn, fullTime, oneOf, splitTitle } from "@/lib/utils";
  import { timeAgo } from "@/svelte/lib/time.svelte";
  import type { IssueLocationState } from "@/svelte/pages/issue-detail/helpers.svelte";
  import { route, navigate, setParams } from "@/svelte/lib/router.svelte";
  import {
    statuses,
    ranges,
    sorts,
    defaultOrder,
    parseFilters,
    filterSearch,
    feedSearch,
    bulkActions,
    DAY_MS,
  } from "./helpers.svelte";
  import type { IssueSortKey, Filters } from "./helpers.svelte";
  import PriorityMark from "@/svelte/components/error-charts/PriorityMark.svelte";
  import Sparkline from "@/svelte/components/error-charts/Sparkline.svelte";
  import Badge from "@/svelte/components/issue-badge/Badge.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import LoadMore from "@/svelte/components/ui/LoadMore.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  import ViewsMenu from "./ViewsMenu.svelte";
  import Token from "./Token.svelte";

  function issueColumns(): Column<Issue, IssueSortKey | "check" | "trend">[] {
    const check: Column<Issue, "check"> | null = canEdit
      ? {
          key: "check",
          label: "Select",
          className: "w-10 !pr-0",
          stopRowClick: true,
          header: selectAllHeader,
          cell: checkCell,
        }
      : null;
    return [
      ...(check ? [check] : []),
      {
        key: "title",
        header: "Issue",
        sort: true,
        cell: titleCell,
      },
      {
        key: "last_seen",
        header: "Last seen",
        sort: true,
        cellClassName: "whitespace-nowrap",
        cell: lastSeenCell,
      },
      {
        key: "age",
        header: "Age",
        sort: true,
        cellClassName: "whitespace-nowrap",
        cell: ageCell,
      },
      {
        key: "trend",
        label: "Trend",
        header: trendHeader,
        cell: trendCell,
      },
      { key: "events", header: "Events", sort: true, cellClassName: "tabular-nums", cell: eventsCell },
      { key: "users", header: "Users", sort: true, cellClassName: "tabular-nums", cell: usersCell },
      { key: "priority", header: "Priority", sort: true, cell: priorityCell },
    ];
  }

  const client = useQueryClient();
  const canEdit = $derived(useCanEdit());
  const searchParams = $derived(new URLSearchParams(route.search));
  const setSearchParams = setParams;
  const filters = $derived(parseFilters(searchParams));
  const viewQuery = $derived(filterSearch(filters).toString());
  const feedQuery = $derived(feedSearch(filters));
  function setFilters(patch: Partial<Filters>) {
    setSearchParams(filterSearch({ ...filters, ...patch }));
  }
  let draft = $state("");

  let trend = $state<"24h" | "14d">("14d");

  let selection = $state<{ query: string; ids: string[] }>({ query: "", ids: [] });

  const scope = $derived(useListScope());
  const apps = createQuery(() => ({
    queryKey: scope.key("apps"),
    queryFn: () => api<ErrorApp[]>(scope.path("/api/error-apps")),
  }));
  const feed = createInfiniteQuery(() => ({
    queryKey: scope.key("issues", feedQuery),
    queryFn: ({ pageParam }) => api<IssueFeed>(withCursor(scope.path(`/api/error-issues?${feedQuery}`), pageParam)),
    initialPageParam: "",
    getNextPageParam: (page) => page.nextCursor ?? undefined,
    placeholderData: keepPreviousData,
    refetchInterval: 4000,
  }));
  const firstPage = $derived(feed.data?.pages[0]);
  const bulk = createMutation(() => ({
    mutationFn: (body: { ids: string[]; status: Issue["status"] }) =>
      api("/api/error-issues/bulk", { method: "POST", body: JSON.stringify(body) }),
    onSuccess: async () => {
      selection = { query: "", ids: [] };
      await client.invalidateQueries({ queryKey: ["issues"] });
    },
  }));
  let confirmingDelete = $state(false);

  const remove = createMutation(() => ({
    mutationFn: (ids: string[]) => api("/api/error-issues/bulk", { method: "DELETE", body: JSON.stringify({ ids }) }),
    onSuccess: async () => {
      confirmingDelete = false;
      selection = { query: "", ids: [] };
      await client.invalidateQueries({ queryKey: ["issues"] });
    },
  }));
  const issues = $derived(flattenPages(feed.data?.pages.map((page) => page.issues)));
  const counts = $derived(firstPage?.counts);
  const total = $derived(counts ? counts.unresolved + counts.resolved + counts.ignored : 0);
  const visible = $derived(new Set(issues.map((issue) => issue.id)));
  const selected = $derived(selection.query === feedQuery ? selection.ids.filter((id) => visible.has(id)) : []);
  const allChecked = $derived(issues.length > 0 && selected.length === issues.length);
  const waitingApp = $derived(apps.data?.find((app) => app.id === filters.app && !app.lastEventAt));
  const narrowed = $derived(total > 0 || filters.q !== "" || filters.environment !== "");
  function select(ids: string[]) {
    selection = { query: feedQuery, ids };
  }
  const sort = $derived({ key: filters.sort, direction: filters.order || defaultOrder(filters.sort) });
  const columns = $derived(issueColumns());
</script>

{#snippet selectAllHeader()}<input
    type="checkbox"
    class="align-middle"
    indeterminate={selected.length > 0 && !allChecked}
    checked={allChecked}
    oninput={() => select(allChecked ? [] : issues.map((issue) => issue.id))}
    aria-label="Select all issues"
  />
{/snippet}
{#snippet checkCell(issue: Issue)}<input
    type="checkbox"
    class="align-middle"
    checked={selected.includes(issue.id)}
    aria-label={`Select ${issue.shortId}`}
    oninput={(event) =>
      select(event.currentTarget.checked ? [...selected, issue.id] : selected.filter((id) => id !== issue.id))}
  />
{/snippet}
{#snippet titleCell(issue: Issue)}{const parts = $derived(splitTitle(issue.title))}{const isNew =
    $derived(Date.now() - new Date(issue.firstSeen).getTime() < DAY_MS)}
  <div class="font-medium text-[var(--ui-fg)]">{parts.type}</div>
  {#if parts.message}
    <div class="text-[0.8125rem] text-[var(--ui-fg-dim)]">{parts.message}</div>
  {/if}
  <div class="mt-1 flex flex-wrap items-center gap-2 text-[0.75rem] text-[var(--ui-fg-faint)]">
    <span class="font-mono text-[var(--ui-fg-dim)]">{issue.shortId}</span>{#if !filters.app}
      <Badge>
        {issue.appName}
      </Badge>
    {/if}
    {#if isNew}
      <Badge tone="info">New</Badge>
    {/if}
    {#if issue.unhandled}
      <Badge tone="fatal">Unhandled</Badge>
    {/if}<span>{issue.culprit || "No culprit"}</span>
  </div>
{/snippet}
{#snippet lastSeenCell(issue: Issue)}<span title={fullTime(issue.lastSeen)}>{timeAgo(issue.lastSeen)}</span>{/snippet}
{#snippet ageCell(issue: Issue)}<span title={fullTime(issue.firstSeen)}>{timeAgo(issue.firstSeen)}</span>{/snippet}
{#snippet trendHeader()}<span class="inline-flex items-center gap-2">
    Trend<span
      class="inline-flex gap-px rounded-md border border-[var(--ui-control-border)] bg-[var(--ui-control-bg)] p-px"
    >
      {#each ["24h", "14d"] as const as item}
        <button
          type="button"
          class={cn(
            "rounded-[5px] px-1.5 py-0.5 text-[0.6875rem] text-[var(--ui-fg-faint)] hover:text-[var(--ui-fg)]",
            trend === item && "bg-[var(--ui-hover)] text-[var(--ui-fg)]",
          )}
          onclick={() => (trend = item)}
        >
          {item}
        </button>
      {/each}
    </span>
  </span>{/snippet}
{#snippet trendCell(issue: Issue)}
  <Sparkline values={trend === "24h" ? issue.trend24h : issue.trend14d} />
{/snippet}
{#snippet eventsCell(issue: Issue)}{issue.periodEventCount}{/snippet}
{#snippet usersCell(issue: Issue)}{issue.userCount}{/snippet}
{#snippet priorityCell(issue: Issue)}
  <PriorityMark priority={issue.priority} />
{/snippet}
<div class="flex flex-col gap-6">
  <PageHeader
    title="Issues"
    info="Errors from your Sentry SDKs, grouped into issues. The list refreshes every few seconds."
  /><LayerCard title="Issue feed" flush>
    <div class="min-w-0 border-b border-[var(--ui-divider)] px-3">
      <nav class="-mb-px flex gap-1 overflow-x-auto overflow-y-hidden" aria-label="Issue status">
        {#each statuses as item}{const count = $derived(!counts ? null : item.id === "all" ? total : counts[item.id])}<button
            type="button"
            aria-current={item.id === filters.status ? "page" : undefined}
            class={cn(
              "h-10 shrink-0 border-b-2 px-2.5 text-[0.8125rem] font-medium transition-colors",
              item.id === filters.status
                ? "border-[var(--ui-accent)] text-[var(--ui-fg)]"
                : "border-transparent text-[var(--ui-fg-faint)] hover:text-[var(--ui-fg)]",
            )}
            onclick={() => setFilters({ status: item.id })}
          >
            {item.label}{#if count !== null}<span class="ml-1.5 font-normal tabular-nums text-[var(--ui-fg-faint)]">
                {count.toLocaleString()}
              </span>{/if}
          </button>
        {/each}
      </nav>
    </div>
    <div class="flex flex-wrap items-center gap-2 border-b border-[var(--ui-divider)] p-3">
      <form
        class="flex h-8 min-w-[15rem] flex-1 items-center gap-1 overflow-hidden rounded-lg border border-[var(--ui-control-border)] bg-[var(--ui-control-bg)] px-1.5 focus-within:border-[var(--ui-accent)]"
        onsubmit={(event) => {
          event.preventDefault();
          setFilters({ q: draft.trim() });
          draft = "";
        }}
      >
        {#if filters.q}
          <Token label={filters.q} onRemove={() => setFilters({ q: "" })} />
        {/if}<input
          class="h-full min-w-[8rem] flex-1 bg-transparent px-1 text-[0.875rem] text-[var(--ui-fg)] outline-none placeholder:text-[var(--ui-fg-faint)]"
          placeholder="Search title, culprit, or id"
          value={draft}
          oninput={(event) => (draft = event.currentTarget.value)}
        />
      </form>
      <div class="w-40">
        <Select
          aria-label="App"
          value={filters.app}
          onChange={(app) => setFilters({ app })}
          options={[
            { value: "", label: "All apps" },
            ...(apps.data ?? []).map((app) => ({ value: app.id, label: app.name })),
          ]}
        />
      </div>
      <div class="w-44">
        <Select
          aria-label="Environment"
          value={filters.environment}
          onChange={(environment) => setFilters({ environment })}
          options={[
            { value: "", label: "All environments" },
            ...(firstPage?.environments ?? []).map((item) => ({ value: item, label: item })),
          ]}
        />
      </div>
      <div class="w-28">
        <Select
          aria-label="Time range"
          value={filters.since}
          onChange={(since) => setFilters({ since })}
          options={ranges.map((item) => ({ value: item, label: `Last ${item}` }))}
        />
      </div>
    </div>
    {#if feed.isError}<p class="p-4 text-[0.8125rem] text-[var(--ui-error)]">
        {(feed.error as Error).message}
      </p>
    {/if}
    {#if apps.data?.length === 0}
      <div class="flex min-h-40 flex-col items-center justify-center px-4 py-10 text-center">
        <h2 class="text-[0.875rem] font-medium text-[var(--ui-fg)]">No apps yet</h2>
        <p class="mx-auto mt-1 max-w-[28rem] text-[0.8125rem] text-[var(--ui-fg-faint)]">
          {canEdit
            ? "Create an app to get a DSN and a step-by-step SDK guide. Its errors show up here."
            : "An editor has to create an app before errors can be collected."}
        </p>
        {#if canEdit}<a data-route class="button button-highlighted mt-4" href="/errors/apps">Create an app</a>{/if}
      </div>
    {/if}
    {#if apps.data?.length !== 0 && feed.data && issues.length === 0}
      <div class="flex min-h-40 flex-col items-center justify-center px-4 py-10 text-center">
        <h2 class="text-[0.875rem] font-medium text-[var(--ui-fg)]">
          {narrowed ? "No issues match this view" : "No issues in this view"}
        </h2>
        <p class="mx-auto mt-1 max-w-[28rem] text-[0.8125rem] text-[var(--ui-fg-faint)]">
          {narrowed
            ? "Try another tab, a longer time range, or a broader search."
            : "Point a Sentry SDK at an app DSN and throw an error. Events in the selected range show up here."}
        </p>
        {#if waitingApp}<a data-route class="button mt-4" href={`/errors/apps/${waitingApp.id}`}>
            Open the {waitingApp.name} setup guide
          </a>{/if}
      </div>
    {/if}
    {#if issues.length > 0 || feed.isLoading}
      <DataTable
        className="min-w-[60rem]"
        {columns}
        rows={issues}
        rowKey={(issue) => issue.id}
        onRowClick={(issue) =>
          navigate(`/errors/${issue.shortId || issue.id}`, {
            state: { listSearch: viewQuery } satisfies IssueLocationState,
          })}
        loading={feed.isLoading}
        {sort}
        onSort={(key) => {
          const next = oneOf(key, sorts, sort.key);
          setFilters(
            next === sort.key ? { order: sort.direction === "asc" ? "desc" : "asc" } : { sort: next, order: "" },
          );
        }}
      />
    {/if}
    <LoadMore query={feed} label="Load more issues" />
    {#snippet actions()}{#if canEdit && selected.length > 0}<span class="text-[0.75rem] text-[var(--ui-fg-faint)]">
          {selected.length} selected
        </span>{#each bulkActions[filters.status] as action}{#key action.status}<Button
              variant={action.highlighted ? "highlighted" : "default"}
              size="sm"
              disabled={bulk.isPending}
              onclick={() => bulk.mutate({ ids: selected, status: action.status })}
            >
              {action.label}
            </Button>{/key}{/each}
        <Button
          variant="danger"
          size="sm"
          disabled={bulk.isPending || remove.isPending}
          onclick={() => (confirmingDelete = true)}
        >
          Delete
        </Button>
      {/if}
      <ViewsMenu
        current={viewQuery}
        onApply={(query) => setSearchParams(filterSearch(parseFilters(new URLSearchParams(query))))}
      />
    {/snippet}
  </LayerCard><ConfirmDialog
    open={confirmingDelete}
    title={selected.length === 1 ? "Delete issue?" : `Delete ${selected.length} issues?`}
    description="The selected issues and their stored events are deleted. A new event of the same error opens a new issue. This cannot be undone."
    confirmLabel="Delete"
    pending={remove.isPending}
    error={remove.error}
    onConfirm={() => remove.mutate(selected)}
    onClose={() => (confirmingDelete = false)}
  />
</div>
