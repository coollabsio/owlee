<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { api } from "@/lib/api";
  import type { ErrorApp } from "@/lib/api";
  import { useCanEdit, useListScope } from "@/svelte/lib/workspace.svelte";
  import { guideFor } from "@/lib/platform-guides";
  import { fullTime } from "@/lib/utils";
  import { timeAgo } from "@/svelte/lib/time.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import Badge from "@/svelte/components/issue-badge/Badge.svelte";
  import ProjectTag from "@/svelte/components/project/ProjectTag.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import FilterChips from "@/svelte/components/ui/FilterChips.svelte";
  import FilterValue from "@/svelte/components/ui/FilterValue.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import NewAppForm from "./NewAppForm.svelte";

  const canEdit = $derived(useCanEdit());
  const scope = $derived(useListScope());
  const apps = createQuery(() => ({
    queryKey: scope.key("apps"),
    queryFn: () => api<ErrorApp[]>(scope.path("/api/error-apps")),
  }));
  let open = $state(false);

  let platformFilter = $state<string | null>(null);

  const rows = $derived((apps.data ?? []).filter((app) => !platformFilter || app.platform === platformFilter));
  const columns: Column<ErrorApp>[] = $derived([
    {
      key: "name",
      header: "Name",
      sort: (app) => app.name,
      cell: nameCell,
    },
    {
      key: "platform",
      header: "Platform",
      sort: (app) => guideFor(app.platform).label,
      cell: platformCell,
    },
    {
      key: "status",
      header: "Status",
      sort: (app) => (app.lastEventAt ? Date.parse(app.lastEventAt) : null),
      cellClassName: "whitespace-nowrap",
      cell: statusCell,
    },
    {
      key: "issues",
      header: "Issues",
      className: "text-right",
      cellClassName: "tabular-nums",
      sort: (app) => app.issueCount,
      cell: issuesCell,
    },
  ]);
</script>

{#snippet nameCell(app: ErrorApp)}<a data-route class="row-link" href={`/errors/apps/${app.id}`}>
    {app.name}
  </a><ProjectTag id={app.projectId} />
  {#if app.quotaExceeded}
    <StatusBadge tone="error">
      Daily quota reached ({app.usedToday}/{app.dailyQuota})
    </StatusBadge>
  {/if}
{/snippet}
{#snippet platformCell(app: ErrorApp)}
  <FilterValue
    active={platformFilter === app.platform}
    label={guideFor(app.platform).label}
    onToggle={() => (platformFilter = platformFilter === app.platform ? null : app.platform)}
  >
    <Badge>{guideFor(app.platform).label}</Badge>
  </FilterValue>
{/snippet}
{#snippet statusCell(app: ErrorApp)}<span title={app.lastEventAt ? fullTime(app.lastEventAt) : undefined}>
    {#if app.lastEventAt}
      <StatusBadge tone="success">
        Last event {timeAgo(app.lastEventAt)}
      </StatusBadge>
    {:else}
      <StatusBadge>Waiting for events</StatusBadge>
    {/if}
  </span>{/snippet}
{#snippet issuesCell(app: ErrorApp)}{app.issueCount.toLocaleString()}{/snippet}
<div class="flex flex-col gap-6">
  <PageHeader title="Apps" info="Each app has a Sentry DSN. Paste it into an official SDK and errors land in Issues." />
  {#snippet cardActions()}
    <Button variant="highlighted" onclick={() => (open = true)}>New app</Button>
  {/snippet}
  <LayerCard title="All apps" actions={canEdit && apps.data?.length !== 0 ? cardActions : undefined} flush>
    {#if platformFilter}
      <div class="border-b border-[var(--ui-divider)] p-2">
        <FilterChips
          filters={[
            {
              key: "platform",
              label: `Platform: ${guideFor(platformFilter).label}`,
              onRemove: () => (platformFilter = null),
            },
          ]}
          onClear={() => (platformFilter = null)}
        />
      </div>
    {/if}
    {#if apps.data && apps.data.length === 0}
      <div class="flex min-h-40 flex-col items-center justify-center px-4 py-10 text-center">
        <h2 class="text-[0.875rem] font-medium text-[var(--ui-fg)]">No apps yet</h2>
        <p class="mx-auto mt-1 max-w-[28rem] text-[0.8125rem] text-[var(--ui-fg-faint)]">
          {canEdit
            ? "An app gives you a DSN and a setup guide. Most SDKs send their first error within a few minutes."
            : "An editor has to create an app before errors can be collected."}
        </p>
        {#if canEdit}
          <Button class="mt-4" variant="highlighted" onclick={() => (open = true)}>Create your first app</Button>
        {/if}
      </div>
    {/if}
    {#if apps.isLoading || (apps.data && apps.data.length > 0)}
      <DataTable
        {columns}
        {rows}
        rowKey={(app) => app.id}
        rowLink={(app) => `/errors/apps/${app.id}`}
        loading={apps.isLoading}
      />
    {/if}
  </LayerCard><Dialog
    open={canEdit && open}
    title="New app"
    description="Pick the platform you will install the SDK on. The setup guide follows it."
    onClose={() => (open = false)}
  >
    {#if open}
      <NewAppForm />
    {/if}
  </Dialog>
</div>
