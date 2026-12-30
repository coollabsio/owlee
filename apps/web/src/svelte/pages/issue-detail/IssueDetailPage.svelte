<script lang="ts">
  import { untrack, flushSync } from "svelte";
  import {
    keepPreviousData,
    createInfiniteQuery,
    createMutation,
    createQuery,
    useQueryClient,
  } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { api, flattenPages, withCursor } from "@/lib/api";
  import type { EventNeighbors, EventPage, EventSummary, Issue, IssueDetail, NormalizedEvent } from "@/lib/api";
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import { traceLogsPath } from "@/lib/logs";
  import { watchReplayPath } from "@/lib/replay";
  import { tracePath } from "@/lib/traces";
  import { cn, fullTime, splitTitle } from "@/lib/utils";
  import { timeAgo } from "@/svelte/lib/time.svelte";
  import { route, navigate, setParams } from "@/svelte/lib/router.svelte";
  import type { IssueLocationState, View, SectionKey } from "./helpers.svelte";
  import { ranges, tabs, parseView, viewSearch, statusActions, sections, traceIdOf } from "./helpers.svelte";
  import ChevronLeft from "reicon-svelte/icons/ChevronLeft";
  import ChevronRight from "reicon-svelte/icons/ChevronRight";
  import Code from "reicon-svelte/icons/Code";
  import SkipNext from "reicon-svelte/icons/SkipNext";
  import SkipPrev from "reicon-svelte/icons/SkipPrev";
  import Histogram from "@/svelte/components/error-charts/Histogram.svelte";
  import Badge from "@/svelte/components/issue-badge/Badge.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import LoadMore from "@/svelte/components/ui/LoadMore.svelte";
  import NotFound from "@/svelte/components/ui/NotFound.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  import Skeleton from "@/svelte/components/ui/Skeleton.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import EventSections from "./EventSections.svelte";
  import CopyButton from "./CopyButton.svelte";
  import Detail from "./Detail.svelte";
  import EventChips from "./EventChips.svelte";

  const eventColumns: Column<EventSummary>[] = $derived([
    { key: "id", header: "Event", cellClassName: "font-mono text-[0.75rem]", cell: idCell },
    {
      key: "time",
      header: "Time",
      sort: (row) => Date.parse(row.timestamp),
      cellClassName: "whitespace-nowrap",
      cell: timeCell,
    },
    { key: "environment", header: "Environment", sort: (row) => row.environment, cell: environmentCell },
    { key: "release", header: "Release", sort: (row) => row.release, cellClassName: "break-all", cell: releaseCell },
    { key: "user", header: "User", sort: (row) => row.user, cellClassName: "break-all", cell: userCell },
  ]);
  const { id = "", eventId } = $derived(route.params);

  const location = route;
  const canEdit = $derived(useCanEdit());
  const client = useQueryClient();
  const searchParams = $derived(new URLSearchParams(route.search));
  const setSearchParams = setParams;
  const view = $derived(parseView(searchParams));
  let q = $state(untrack(() => view.q));
  $effect(() => {
    const value = view.q;
    const timer = setTimeout(() => (q = value), 300);
    return () => clearTimeout(timer);
  });
  let inAppOnly = $state(true);
  function setInAppOnly(next: typeof inAppOnly) {
    inAppOnly = next;
  }
  let open = $state<Record<SectionKey, boolean>>({
    stack: true,
    highlights: true,
    breadcrumbs: true,
    tags: true,
    context: true,
    raw: false,
  });

  const listSearch = $derived((location.state as IssueLocationState | null)?.listSearch);
  const filterQuery = $derived(new URLSearchParams({ range: view.range, environment: view.environment, q }).toString());
  const issue = createQuery(() => ({
    queryKey: ["issue", id, view.range, view.environment, q],
    queryFn: () => api<IssueDetail>(`/api/error-issues/${encodeURIComponent(id)}?${filterQuery}`),
    placeholderData: keepPreviousData,
  }));
  const latest = $derived(issue.data?.latest ?? null);
  const pickedOther = $derived(Boolean(eventId) && eventId !== latest?.eventId);
  const issuePath = $derived(issue.data ? `/api/error-issues/${encodeURIComponent(issue.data.id)}` : "");
  const eventList = createInfiniteQuery(() => ({
    queryKey: ["issue-events", issuePath, filterQuery],
    queryFn: ({ pageParam }) => api<EventPage>(withCursor(`${issuePath}/events?${filterQuery}`, pageParam)),
    initialPageParam: "",
    getNextPageParam: (page) => page.nextCursor ?? undefined,
    enabled: Boolean(issuePath) && view.tab === "events",
    placeholderData: keepPreviousData,
  }));
  const currentEventId = $derived(eventId || latest?.eventId);
  const neighbors = createQuery(() => ({
    queryKey: ["event-neighbors", issuePath, currentEventId, filterQuery],
    queryFn: () =>
      api<EventNeighbors>(`${issuePath}/events/${encodeURIComponent(currentEventId ?? "")}/neighbors?${filterQuery}`),
    enabled: Boolean(issuePath && currentEventId) && view.tab !== "events",
  }));
  const picked = createQuery(() => ({
    queryKey: ["event", eventId],
    queryFn: () => api<NormalizedEvent>(`/api/error-events/${eventId}`),
    enabled: pickedOther,
    placeholderData: keepPreviousData,
  }));
  let confirmingDelete = $state(false);

  const remove = createMutation(() => ({
    mutationFn: () => api(`/api/error-issues/${encodeURIComponent(issue.data?.id ?? id)}`, { method: "DELETE" }),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["issues"] });
      navigate(listSearch ? `/errors?${listSearch}` : "/errors");
    },
  }));
  const update = createMutation(() => ({
    mutationFn: (status: Issue["status"]) =>
      api(`/api/error-issues/${issue.data?.id ?? id}`, { method: "PATCH", body: JSON.stringify({ status }) }),
    onSuccess: () =>
      Promise.all([
        client.invalidateQueries({ queryKey: ["issue", id] }),
        client.invalidateQueries({ queryKey: ["issues"] }),
      ]),
  }));
  const data = $derived(issue.data!);
  const event = $derived(pickedOther ? picked.data : latest);
  const traceId = $derived(event ? traceIdOf(event) : null);
  const events = $derived(flattenPages(eventList.data?.pages.map((page) => page.items)));
  const parts = $derived(splitTitle(data.title));
  const issueKey = $derived(data.shortId || data.id);
  const rangeLabel = $derived(`last ${view.range}`);
  function setView(patch: Partial<View>, replace = false) {
    setSearchParams(viewSearch({ ...view, ...patch }), { replace, state: location.state });
  }
  function openEvent(nextId: string) {
    navigate(
      { pathname: `/errors/${issueKey}/events/${nextId}`, search: viewSearch({ ...view, tab: "event" }).toString() },
      { state: location.state },
    );
  }
  function reveal(key: SectionKey) {
    flushSync(() => (open = { ...open, [key]: true }));
    document.getElementById(`event-${key}`)?.scrollIntoView({ behavior: "smooth", block: "start" });
  }
  const toggle = (key: SectionKey) => () => (open = { ...open, [key]: !open[key] });
  const jumps: { label: string; icon: typeof ChevronLeft; target?: string | null }[] = $derived([
    { label: "First event", icon: SkipPrev, target: data.firstEventId },
    { label: "Older event", icon: ChevronLeft, target: neighbors.data?.olderId },
    { label: "Newer event", icon: ChevronRight, target: neighbors.data?.newerId },
    { label: "Latest event", icon: SkipNext, target: data.latestEventId },
  ]);
</script>

{#snippet idCell(row: EventSummary)}{row.id.slice(0, 8)}{/snippet}
{#snippet timeCell(row: EventSummary)}<span title={fullTime(row.timestamp)}>{timeAgo(row.timestamp)}</span>{/snippet}
{#snippet environmentCell(row: EventSummary)}{row.environment || "-"}{/snippet}
{#snippet releaseCell(row: EventSummary)}{row.release || "-"}{/snippet}
{#snippet userCell(row: EventSummary)}{row.user || "-"}{/snippet}
{#if issue.isLoading}
  <div class="flex flex-col gap-6" aria-busy="true">
    <div class="space-y-2">
      <Skeleton className="h-3 w-32" /><Skeleton className="h-6 w-80" /><Skeleton className="h-3 w-56" />
    </div>
    <LayerCard><Skeleton className="h-24 w-full" /></LayerCard><LayerCard>
      <Skeleton className="h-64 w-full" />
    </LayerCard>
  </div>
{:else}{#if issue.isError || !issue.data}
    <NotFound
      error={issue.error}
      title="Issue not found"
      body="This issue was deleted, or its app belongs to a workspace you are not in."
      back={{ to: "/errors", label: "All issues" }}
    />
  {:else}
    <div class="flex flex-col gap-4">
      <div>
        <nav class="mb-2 flex flex-wrap items-center gap-2 text-[0.8125rem] text-[var(--ui-fg-faint)]">
          <a data-route href={listSearch ? `/errors?${listSearch}` : "/errors"} class="hover:text-[var(--ui-fg)]">
            Issues
          </a><span>/</span><span class="font-mono text-[var(--ui-fg-dim)]">{data.shortId}</span><CopyButton
            quiet
            text={data.shortId}
            label="Copy ID"
          /><CopyButton quiet text={`${window.location.origin}/errors/${issueKey}`} label="Copy link" />
        </nav>
        {#snippet pageActions()}{#each statusActions[data.status] as action}{#key action.status}<Button
                variant={action.highlighted ? "highlighted" : "default"}
                disabled={update.isPending}
                onclick={() => update.mutate(action.status)}
              >
                {#if update.isPending && update.variables === action.status}
                  <Spinner />{action.pending}{:else}{action.label}{/if}
              </Button>{/key}{/each}
          <Button variant="danger" onclick={() => (confirmingDelete = true)}>Delete</Button>
        {/snippet}
        <PageHeader
          title={parts.type}
          keepTitle
          description={parts.message || undefined}
          actions={canEdit ? pageActions : undefined}
        />
        <div class="-mt-3 flex flex-wrap items-center gap-2 text-[0.75rem] text-[var(--ui-fg-faint)]">
          <Badge tone={data.level}>{data.level}</Badge><Badge tone={data.status}>
            {data.status === "ignored" ? "Archived" : data.status}
          </Badge>
          {#if data.unhandled}
            <Badge tone="fatal">Unhandled</Badge>
          {/if}
          {#if data.culprit}<span class="break-all font-mono text-[var(--ui-fg-dim)]">
              {data.culprit}
            </span>{/if}
        </div>
        <ErrorText error={update.error} /><ConfirmDialog
          open={confirmingDelete}
          title="Delete issue?"
          description={`${data.shortId} and its ${data.eventCount.toLocaleString()} stored events are deleted. A new event of this error opens a new issue. This cannot be undone.`}
          confirmLabel="Delete issue"
          pending={remove.isPending}
          error={remove.error}
          onConfirm={() => remove.mutate()}
          onClose={() => (confirmingDelete = false)}
        />
      </div>
      <div class="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--ui-divider)]">
        <nav class="-mb-px flex gap-1" aria-label="Issue view">
          {#each tabs as item}
            <button
              type="button"
              aria-current={item.id === view.tab ? "page" : undefined}
              class={cn(
                "h-10 shrink-0 border-b-2 px-2.5 text-[0.8125rem] font-medium transition-colors",
                item.id === view.tab
                  ? "border-[var(--ui-accent)] text-[var(--ui-fg)]"
                  : "border-transparent text-[var(--ui-fg-faint)] hover:text-[var(--ui-fg)]",
              )}
              onclick={() => setView({ tab: item.id })}
            >
              {item.label}{#if item.id === "events"}<span
                  class="ml-1.5 font-normal tabular-nums text-[var(--ui-fg-faint)]"
                >
                  {data.periodEventCount.toLocaleString()}
                </span>{/if}
            </button>
          {/each}
        </nav>
        <div class="flex flex-wrap items-center gap-2 pb-2">
          <div class="w-48">
            <Input
              placeholder="Search events"
              aria-label="Search events"
              value={view.q}
              oninput={(input) => setView({ q: input.currentTarget.value }, true)}
            />
          </div>
          <div class="w-40">
            <Select
              aria-label="Environment"
              value={view.environment}
              onChange={(environment) => setView({ environment })}
              options={[
                { value: "", label: "All environments" },
                ...data.environments.map((item) => ({ value: item, label: item })),
              ]}
            />
          </div>
          <div class="w-28">
            <Select
              aria-label="Time range"
              value={view.range}
              onChange={(range) => setView({ range })}
              options={ranges.map((item) => ({ value: item, label: `Last ${item}` }))}
            />
          </div>
        </div>
      </div>
      <div class="grid min-w-0 gap-6 xl:grid-cols-[minmax(0,1fr)_300px]">
        <div class="flex min-w-0 flex-col gap-4">
          {#if view.tab === "events"}
            <LayerCard
              title="Events"
              description={`Latest ${events.length} of ${data.periodEventCount} in the ${rangeLabel}`}
              flush
            >
              {#if eventList.isLoading}
                <div class="space-y-2 p-4" aria-busy="true">
                  <Skeleton className="h-4 w-full" /><Skeleton className="h-4 w-full" /><Skeleton
                    className="h-4 w-2/3"
                  />
                </div>
              {:else}{#if eventList.isError}
                  <ErrorText error={eventList.error} />
                {:else}{#if events.length === 0}<p class="p-6 text-center text-[0.8125rem] text-[var(--ui-fg-faint)]">
                      No events match these filters.
                    </p>
                  {:else}
                    <DataTable
                      columns={eventColumns}
                      rows={events}
                      rowKey={(row) => row.id}
                      onRowClick={(row) => openEvent(row.id)}
                      rowSelected={(row) => row.id === event?.eventId}
                    /><LoadMore query={eventList} label="Load older events" />
                  {/if}
                {/if}
              {/if}
            </LayerCard>
          {:else}
            <LayerCard title={event ? `Event ${event.eventId.slice(0, 8)}` : "Event"}>
              {#if event}
                <div class="flex flex-col gap-3">
                  <EventChips {event} />
                  {#if event.replay || traceId}
                    <div class="flex flex-wrap gap-2">
                      {#if event.replay}<a
                          data-route
                          class="button"
                          href={watchReplayPath(data.appId, event.replay, event.timestamp)}
                        >
                          Watch replay
                        </a>{/if}
                      {#if traceId}<a data-route class="button" href={traceLogsPath(traceId, event.timestamp)}>
                          Logs for this trace
                        </a>{/if}
                      {#if traceId && event.traceSpans}<a data-route class="button" href={tracePath(traceId)}>
                          View trace
                        </a>{/if}
                    </div>
                  {/if}
                  <nav
                    class="flex flex-wrap gap-4 text-[0.75rem] font-medium text-[var(--ui-fg-faint)]"
                    aria-label="Event sections"
                  >
                    {#each sections as section}
                      <button type="button" class="hover:text-[var(--ui-fg)]" onclick={() => reveal(section.key)}>
                        {section.label}
                      </button>
                    {/each}
                  </nav>
                </div>
              {:else}{#if pickedOther && picked.isError}
                  <ErrorText error={picked.error} />
                {:else}{#if pickedOther}
                    <div class="space-y-2 py-4" aria-busy="true">
                      <Skeleton className="h-4 w-64" /><Skeleton className="h-3 w-40" />
                    </div>
                  {:else}<p class="py-4 text-center text-[0.8125rem] text-[var(--ui-fg-faint)]">
                      No events match these filters.
                    </p>
                  {/if}
                {/if}
              {/if}
              {#snippet actions()}{#each jumps as { label, icon: Icon, target }}<button
                    type="button"
                    class="icon-button"
                    aria-label={label}
                    disabled={!target || target === event?.eventId}
                    onclick={() => target && openEvent(target)}
                  >
                    <Icon class="size-4" aria-hidden="true"></Icon>
                  </button>
                {/each}
                <button
                  type="button"
                  class="icon-button"
                  aria-label="Raw JSON"
                  disabled={!event}
                  onclick={() => reveal("raw")}
                >
                  <Code class="size-4" aria-hidden="true"></Code>
                </button>
              {/snippet}
            </LayerCard>
            {#if event}
              <EventSections {event} appId={data.appId} {open} {toggle} {inAppOnly} onInAppOnly={setInAppOnly} />
            {/if}
          {/if}
        </div>
        <aside class="flex flex-col gap-4 xl:sticky xl:top-7 xl:self-start">
          <LayerCard
            title={`${data.periodEventCount.toLocaleString()} ${data.periodEventCount === 1 ? "event" : "events"}`}
            description={`In the ${rangeLabel}`}
          >
            <Histogram values={data.histogram} />
          </LayerCard><LayerCard title="Details">
            <dl class="grid grid-cols-2 gap-3 text-[0.8125rem]">
              <Detail label="Last seen">
                <span title={fullTime(data.lastSeen)}>{timeAgo(data.lastSeen)}</span>
              </Detail><Detail label="First seen">
                <span title={fullTime(data.firstSeen)}>{timeAgo(data.firstSeen)}</span>
              </Detail><Detail label="Events, all time">{data.eventCount.toLocaleString()}</Detail><Detail
                label={`Users, ${rangeLabel}`}
              >
                {data.userCount.toLocaleString()}
              </Detail>
              {#if data.replayEventCount > 0}
                <Detail label="Events with a replay">
                  {data.replayEventCount.toLocaleString()}
                </Detail>
              {/if}
              <Detail label="Environment">{data.environment || "-"}</Detail><Detail label="Release">
                {data.release || "-"}
              </Detail><Detail label="App">
                <a data-route class="text-[var(--ui-accent-light)]" href={`/errors/apps/${data.appId}`}>
                  {data.appName}
                </a>
              </Detail>
            </dl>
          </LayerCard><LayerCard title="Tags" description={`Share of events in the ${rangeLabel}`}>
            {#if data.tags.length === 0}<p class="text-center text-[0.8125rem] text-[var(--ui-fg-faint)]">
                No tags in this range.
              </p>
            {:else}
              <div class="flex flex-col gap-4">
                {#each data.tags as group}
                  <div>
                    <div class="mb-1.5 text-[0.75rem] font-medium text-[var(--ui-fg)]">{group.key}</div>
                    <ul class="flex flex-col gap-2">
                      {#each group.values as tag}{const share = $derived((tag.count / Math.max(data.periodEventCount, 1)) * 100)}
                        <li title={`${tag.count} of ${data.periodEventCount} events`}>
                          <div class="flex justify-between gap-2 text-[0.75rem] text-[var(--ui-fg-dim)]">
                            <span class="truncate">{tag.value}</span><span class="tabular-nums">
                              {Math.round(share)}%
                            </span>
                          </div>
                          <div class="mt-1 h-1 rounded-full bg-[var(--ui-hover)]">
                            <div class="h-1 rounded-full bg-[var(--ui-accent)]" style:width={`${share}%`}></div>
                          </div>
                        </li>
                      {/each}
                    </ul>
                  </div>
                {/each}
              </div>
            {/if}
          </LayerCard>
        </aside>
      </div>
    </div>
  {/if}
{/if}
