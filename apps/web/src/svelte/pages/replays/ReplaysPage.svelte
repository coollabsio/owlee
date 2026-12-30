<script lang="ts">
  import { untrack } from "svelte";
  import { keepPreviousData, createInfiniteQuery, createQuery } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { api, flattenPages, withCursor } from "@/lib/api";
  import type { ErrorApp } from "@/lib/api";
  import { clock, REPLAY_PRIVACY_TEXT } from "@/lib/replay";
  import type { ReplayPage as ReplayList, ReplaySummary } from "@/lib/replay";
  import { fullTime } from "@/lib/utils";
  import { timeAgo } from "@/svelte/lib/time.svelte";
  import { useListScope } from "@/svelte/lib/workspace.svelte";
  import { route, setParams } from "@/svelte/lib/router.svelte";
  import { iso, replayPath, filterKeys } from "./helpers.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import LoadMore from "@/svelte/components/ui/LoadMore.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";

  const replayColumns: Column<ReplaySummary>[] = $derived([
    {
      key: "started",
      header: "Started",
      cellClassName: "whitespace-nowrap",
      cell: startedCell,
    },
    { key: "app", header: "App", cellClassName: "whitespace-nowrap", cell: appCell },
    {
      key: "duration",
      header: "Length",
      className: "text-right",
      cellClassName: "tabular-nums",
      cell: durationCell,
    },
    {
      key: "url",
      header: "First page",
      cellClassName: "max-w-[22rem]",
      cell: urlCell,
    },
    { key: "user", header: "User", cellClassName: "break-all", cell: userCell },
    {
      key: "browser",
      header: "Browser",
      cell: browserCell,
    },
    { key: "release", header: "Release", cellClassName: "break-all", cell: releaseCell },
    {
      key: "errors",
      header: "Errors",
      className: "text-right",
      cellClassName: "tabular-nums",
      cell: errorsCell,
    },
  ]);
  const searchParams = $derived(new URLSearchParams(route.search));
  const setSearchParams = setParams;
  const value = (key: string) => searchParams.get(key) ?? "";
  const hasErrors = $derived(searchParams.get("errors") === "1");
  function setFilter(key: string, next: string) {
    const params = new URLSearchParams(searchParams);
    if (next) params.set(key, next);
    else params.delete(key);
    setSearchParams(params, { replace: true });
  }
  const params = $derived.by(() => {
    const params = new URLSearchParams();
    for (const key of filterKeys) {
      const text = value(key).trim();
      if (text) params.set(key === "app" ? "app_id" : key, text);
    }
    if (hasErrors) params.set("hasErrors", "true");
    return params;
  });
  let query = $state(untrack(() => params.toString()));
  $effect(() => {
    const value = params.toString();
    const timer = setTimeout(() => (query = value), 300);
    return () => clearTimeout(timer);
  });
  const scope = $derived(useListScope());
  const apps = createQuery(() => ({
    queryKey: scope.key("apps"),
    queryFn: () => api<ErrorApp[]>(scope.path("/api/error-apps")),
  }));
  const list = createInfiniteQuery(() => ({
    queryKey: scope.key("replays", query),
    queryFn: ({ pageParam }) =>
      api<ReplayList>(withCursor(scope.path(`/api/error-replays${query ? `?${query}` : ""}`), pageParam)),
    initialPageParam: "",
    getNextPageParam: (page) => page.nextCursor ?? undefined,
    placeholderData: keepPreviousData,
  }));
  const rows = $derived(flattenPages(list.data?.pages.map((page) => page.items)));
  const anyOn = $derived(apps.data?.some((app) => app.replays.enabled) ?? true);
</script>

{#snippet startedCell(row: ReplaySummary)}{const at = $derived(iso(row.startedMs ?? row.receivedMs))}<span
    class="flex items-center gap-2"
    title={fullTime(at)}
  >
    <a data-route class="row-link" href={replayPath(row)}>{timeAgo(at)}</a>{#if row.live}
      <StatusBadge tone="success">Live</StatusBadge>
    {/if}
    {#if !row.hasStart}
      <StatusBadge tone="warning">Incomplete</StatusBadge>
    {/if}
  </span>{/snippet}
{#snippet appCell(row: ReplaySummary)}{row.appName}{/snippet}
{#snippet durationCell(row: ReplaySummary)}{row.durationMs == null ? "-" : clock(row.durationMs)}{/snippet}
{#snippet urlCell(row: ReplaySummary)}<span class="flex min-w-0 items-center gap-2">
    <span class="truncate" title={row.firstUrl ?? undefined}>{row.firstUrl ?? "-"}</span>{#if row.urlCount > 1}<span
        class="shrink-0 text-[var(--ui-fg-faint)]"
      >
        +{row.urlCount - 1} more
      </span>{/if}
  </span>{/snippet}
{#snippet userCell(row: ReplaySummary)}{row.userLabel ?? "-"}{/snippet}
{#snippet browserCell(row: ReplaySummary)}{[row.browser, row.os].filter(Boolean).join(" on ") || "-"}{/snippet}
{#snippet releaseCell(row: ReplaySummary)}{row.release ?? "-"}{/snippet}
{#snippet errorsCell(row: ReplaySummary)}{#if row.errorCount > 0}<span class="text-[var(--ui-error)]">
      {row.errorCount}
    </span>{:else}{"0"}{/if}
{/snippet}
<div class="flex flex-col gap-6">
  <PageHeader
    title="Replays"
    info="Recordings of what users did on the page, from the Replay integration of the browser SDK. Newest first."
  /><LayerCard title="Replay list" flush>
    <div class="flex flex-wrap items-center gap-2 border-b border-[var(--ui-divider)] p-3">
      <div class="w-40">
        <Select
          aria-label="App"
          value={value("app")}
          onChange={(app) => setFilter("app", app)}
          options={[
            { value: "", label: "All apps" },
            ...(apps.data ?? []).map((app) => ({ value: app.id, label: app.name })),
          ]}
        />
      </div>
      <div class="w-56">
        <Input
          placeholder="Page URL contains"
          aria-label="Page URL contains"
          value={value("url")}
          oninput={(event) => setFilter("url", event.currentTarget.value)}
        />
      </div>
      <div class="w-36">
        <Input
          placeholder="Release"
          aria-label="Release"
          value={value("release")}
          oninput={(event) => setFilter("release", event.currentTarget.value)}
        />
      </div>
      <div class="w-36">
        <Input
          placeholder="Environment"
          aria-label="Environment"
          value={value("environment")}
          oninput={(event) => setFilter("environment", event.currentTarget.value)}
        />
      </div>
      <label class="flex items-center gap-1.5 px-1 text-[0.75rem] text-[var(--ui-fg-faint)]">
        <input
          type="checkbox"
          checked={hasErrors}
          oninput={(event) => setFilter("errors", event.currentTarget.checked ? "1" : "")}
        />With errors only
      </label>
    </div>
    {#if list.isError}
      <div class="p-4">
        <ErrorText error={list.error} />
      </div>
    {:else}{#if !list.isLoading && rows.length === 0}
        <div class="flex flex-col items-center gap-2 p-6 text-center text-[0.8125rem] text-[var(--ui-fg-faint)]">
          {#if query}<p>No replays match these filters.</p>
          {:else}{#if anyOn}<p>
                No replays yet. They show up here a few seconds after a recorded page sends its first part.
              </p>
            {:else}<p>
                Replays are off for every app. Turn on Store replays in the Session replay settings of an app, then add
                the Replay integration to the browser SDK.
              </p>
              <p>{REPLAY_PRIVACY_TEXT}</p>
              <a data-route class="button mt-2" href="/errors/apps">Open apps</a>{/if}
          {/if}
        </div>
      {:else}
        <DataTable
          columns={replayColumns}
          {rows}
          rowKey={(row) => `${row.appId}/${row.id}`}
          rowLink={replayPath}
          loading={list.isLoading}
        /><LoadMore query={list} label="Load older replays" />
      {/if}
    {/if}
  </LayerCard>
</div>
