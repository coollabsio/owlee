<script lang="ts">
  import { createMutation, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import type { Column, SortState } from "@/svelte/components/data-table/helpers.svelte";
  import { nextSort, sortRows } from "@/svelte/components/data-table/helpers.svelte";
  import { api } from "@/lib/api";
  import type { Check, MonitorDetail } from "@/lib/api";
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import { fullTime, percent, span, stateLabel } from "@/lib/utils";
  import { route, navigate } from "@/svelte/lib/router.svelte";
  import {
    shownState,
    stateTone,
    checkTone,
    epoch,
    checksPerPage,
    regionLabel,
    statePhrase,
    isProblem,
    ms,
    useMonitorLabel,
  } from "./helpers.svelte";
  import LatencyChart from "@/svelte/components/charts/LatencyChart.svelte";
  import UptimeBars from "@/svelte/components/charts/UptimeBars.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import CardText from "@/svelte/components/ui/CardText.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import CopyInput from "@/svelte/components/ui/CopyInput.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import NotFound from "@/svelte/components/ui/NotFound.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import Skeleton from "@/svelte/components/ui/Skeleton.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import Switch from "@/svelte/components/ui/Switch.svelte";
  import Ago from "./Ago.svelte";
  import ProblemBanner from "./ProblemBanner.svelte";
  import IncidentsCard from "./IncidentsCard.svelte";
  import SetupCard from "./SetupCard.svelte";
  import Stat from "./Stat.svelte";
  import MonitorDialog from "./MonitorDialog.svelte";

  const checkColumns: Column<Check>[] = $derived([
    {
      key: "result",
      header: "Result",
      sort: (check) => stateLabel[check.status] ?? check.status,
      cell: resultCell,
    },
    { key: "status", header: "Status", sort: (check) => check.status_code, cell: statusCell },
    {
      key: "latency",
      header: "Latency",
      sort: (check) => (check.status === "failure" ? null : check.latency_ms),
      cellClassName: "whitespace-nowrap",
      cell: latencyCell,
    },
    { key: "error", header: "Error", sort: (check) => check.error, cell: errorCell },
    { key: "from", header: "From", sort: regionLabel, cell: showRegion },
    {
      key: "when",
      header: "When",
      sort: (check) => epoch(check.checked_at),
      cellClassName: "whitespace-nowrap",
      cell: whenCell,
    },
  ]);
  const { id = "" } = $derived(route.params);

  const canEdit = $derived(useCanEdit());
  const client = useQueryClient();
  let editing = $state(false);

  let deleting = $state(false);

  let checksPage = $state(0);

  let failuresOnly = $state(false);

  let checksSort = $state<SortState<string>>(null);

  const query = createQuery(() => ({
    queryKey: ["monitor", id],
    queryFn: () => api<MonitorDetail>(`/api/monitors/${id}`),
    refetchInterval: 10_000,
  }));
  const label = useMonitorLabel();
  const run = createMutation(() => ({
    mutationFn: () => api<MonitorDetail>(`/api/monitors/${id}/checks`, { method: "POST" }),
    onSuccess: (monitor) => client.setQueryData(["monitor", id], monitor),
  }));
  const pause = createMutation(() => ({
    mutationFn: (active: boolean) =>
      api<MonitorDetail>(`/api/monitors/${id}/active`, { method: "POST", body: JSON.stringify({ active }) }),
    onSuccess: (monitor) => client.setQueryData(["monitor", id], monitor),
  }));
  const remove = createMutation(() => ({
    mutationFn: () => api(`/api/monitors/${id}`, { method: "DELETE" }),
    onSuccess: () => navigate("/monitors"),
  }));
  const monitor = $derived(query.data!);
  const checks = $derived(
    sortRows(
      (monitor.recent ?? []).filter((check) => !failuresOnly || isProblem(check.status)),
      checkColumns,
      checksSort,
    ),
  );
  const pages = $derived(Math.ceil(checks.length / checksPerPage));
  const pageIndex = $derived(Math.min(checksPage, Math.max(0, pages - 1)));
  const shown = $derived(checks.slice(pageIndex * checksPerPage, (pageIndex + 1) * checksPerPage));
  const monitorState = $derived(shownState(monitor));
  const problem = $derived(monitorState === "down" || monitorState === "degraded");
</script>

{#snippet showRegion(check: Check)}{regionLabel(check)}{/snippet}
{#snippet resultCell(check: Check)}
  <StatusBadge tone={checkTone[check.status] ?? "info"}>
    {stateLabel[check.status] ?? check.status}
  </StatusBadge>
{/snippet}
{#snippet statusCell(check: Check)}{check.status_code ?? "-"}{/snippet}
{#snippet latencyCell(check: Check)}{check.status === "failure" ? "-" : `${check.latency_ms} ms`}{/snippet}
{#snippet errorCell(check: Check)}{check.error || "-"}{/snippet}
{#snippet whenCell(check: Check)}
  <Ago at={check.checked_at} />
{/snippet}
{#if query.isLoading}
  <div class="flex flex-col gap-6" aria-busy="true">
    <div class="space-y-2"><Skeleton className="h-6 w-48" /><Skeleton className="h-3 w-72" /></div>
    <LayerCard><Skeleton className="h-24 w-full" /></LayerCard><LayerCard>
      <Skeleton className="h-40 w-full" />
    </LayerCard>
  </div>
{:else}{#if !monitor}
    <NotFound
      error={query.error}
      title="Monitor not found"
      body="This monitor was deleted, or it belongs to a workspace you are not in."
      back={{ to: "/monitors", label: "All monitors" }}
    />
  {:else}
    <div class="flex flex-col gap-6">
      <PageHeader title={monitor.name} keepTitle>
        {#snippet description()}{label(monitor)}<span class="mt-1 block font-medium text-[var(--ui-fg-dim)]">
            {statePhrase[monitorState]} for
            <time dateTime={monitor.state_changed_at} title={fullTime(monitor.state_changed_at)}>
              {span(monitor.state_changed_at)}
            </time>
          </span>{/snippet}
        {#snippet actions()}
          <StatusBadge tone={stateTone[monitorState]}>
            {stateLabel[monitorState]}
          </StatusBadge>
          {#if canEdit}{#if !monitor.agent_id && monitor.job_type !== "heartbeat"}
              <Button variant="primary" onclick={() => run.mutate()} disabled={run.isPending}>
                {#if run.isPending}
                  <Spinner />Checking…{:else}{"Run check"}{/if}
              </Button>
            {/if}
            <Button onclick={() => pause.mutate(!monitor.active)}>
              {monitor.active ? "Pause" : "Resume"}
            </Button>
            {#if !monitor.agent_id}
              <Button onclick={() => (editing = true)}>Edit</Button>
            {/if}
            <Button variant="danger" onclick={() => (deleting = true)}>Delete</Button>
          {/if}
        {/snippet}
      </PageHeader><ErrorText error={run.error || pause.error} />
      {#if problem}
        <ProblemBanner {monitor} />
      {/if}
      {#if monitor.agent_id}
        <LayerCard title="Managed by an agent">
          <p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">
            This check is defined in the agent's config file. Change it there and restart the agent.
          </p>
        </LayerCard>
      {/if}
      {#if monitor.job_type === "heartbeat"}
        <LayerCard title="Ping" info="The job calls this URL when it finishes. A late or failed ping opens an incident.">
          {#if monitor.ping_url}
            <CopyInput value={monitor.ping_url} label="Copy ping URL" />
          {:else}
            <p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">The ping URL is shown to editors.</p>
          {/if}
          <p class="mt-2 text-[0.8125rem] text-[var(--ui-fg-dim)]">
            Expect a ping every {monitor.interval_seconds}s, with {monitor.grace_seconds ?? 0}s of grace.
            {#if monitor.slug} Sentry check-ins use slug <span class="font-mono">{monitor.slug}</span>.{/if}
          </p>
        </LayerCard>
      {/if}
      <SetupCard {monitor} {canEdit} bannerShown={problem} /><LayerCard title="Uptime" description="Last 90 days">
        <div class="grid grid-cols-3 gap-4 sm:grid-cols-6">
          <Stat label="Today" value={percent(monitor.uptime_24h)} /><Stat
            label="30 days"
            value={percent(monitor.uptime_30d)}
          /><Stat label="90 days" value={percent(monitor.uptime_90d)} /><Stat
            label="p50 latency, 24h"
            value={ms(monitor.latency_24h?.p50)}
          /><Stat label="p95 latency, 24h" value={ms(monitor.latency_24h?.p95)} /><Stat
            label="Max latency, 24h"
            value={ms(monitor.latency_24h?.max)}
          />
        </div>
        <UptimeBars bars={monitor.bars} className="mt-4" />
      </LayerCard><LayerCard title="Latency"><LatencyChart checks={monitor.recent ?? []} /></LayerCard><LayerCard
        title="Recent checks"
        flush
      >
        {#if checks.length === 0}{#if failuresOnly}
            <CardText
              title="No failed checks"
              body={`None of the last ${monitor.recent?.length ?? 0} checks failed or was degraded.`}
            />
          {:else}
            <CardText
              title="No checks yet"
              body={monitor.job_type === "heartbeat"
                ? monitor.active
                  ? "The first ping appears here."
                  : canEdit
                    ? "Resume the monitor to accept pings."
                    : "An editor can resume the monitor to accept pings."
                : monitor.active
                  ? "The first result appears here in a few seconds."
                  : canEdit
                    ? "Resume the monitor to run checks."
                    : "An editor can resume the monitor to run checks."}
            />
          {/if}
        {:else}
          <DataTable
            columns={checkColumns}
            rows={shown}
            rowKey={(check) => check.id}
            sort={checksSort}
            onSort={(key) => {
              checksSort = nextSort(checksSort, key);
              checksPage = 0;
            }}
          />
        {/if}
        {#if pages > 1}
          <div
            class="flex items-center justify-between gap-3 border-t border-[var(--ui-divider)] px-4 py-2 text-[0.8125rem] text-[var(--ui-fg-faint)]"
          >
            <span>
              Showing {pageIndex * checksPerPage + 1}-{pageIndex * checksPerPage + shown.length} of {checks.length}
            </span>
            <div class="flex gap-2">
              <Button size="sm" onclick={() => (checksPage = pageIndex - 1)} disabled={pageIndex === 0}>
                Previous
              </Button><Button size="sm" onclick={() => (checksPage = pageIndex + 1)} disabled={pageIndex >= pages - 1}>
                Next
              </Button>
            </div>
          </div>
        {/if}
        {#snippet actions()}<label class="flex items-center gap-2 text-[0.8125rem] text-[var(--ui-fg-dim)]">
            Failures only<Switch
              checked={failuresOnly}
              onCheckedChange={(on) => {
                failuresOnly = on;
                checksPage = 0;
              }}
              aria-label="Failures only"
            />
          </label>{/snippet}
      </LayerCard><IncidentsCard incidents={monitor.incidents} />
      {#if monitor.agent_id || !canEdit}{:else}
        <MonitorDialog open={editing} onClose={() => (editing = false)} {monitor} />
      {/if}
      <ConfirmDialog
        open={deleting}
        title="Delete monitor?"
        description={`${monitor.name} and its check history will be deleted.`}
        pending={remove.isPending}
        error={remove.error}
        onConfirm={() => remove.mutate()}
        onClose={() => (deleting = false)}
      />
    </div>
  {/if}
{/if}
