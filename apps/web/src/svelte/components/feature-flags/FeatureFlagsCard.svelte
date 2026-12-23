<script lang="ts">
  import { createMutation, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { toast } from "@/svelte/Notifications.svelte";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import type { Flag, InsightSite } from "@/lib/api";
  import { deleteFlag, listFlags, updateFlag } from "@/lib/api";
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import { epochIso, fullTime } from "@/lib/utils";
  import { timeAgo } from "@/svelte/lib/time.svelte";
  import { asInput } from "./helpers.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import CardText from "@/svelte/components/ui/CardText.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import RowActions from "@/svelte/components/ui/RowActions.svelte";
  import Switch from "@/svelte/components/ui/Switch.svelte";
  import FlagForm from "./FlagForm.svelte";
  let { site }: { site: InsightSite } = $props();
  const client = useQueryClient();
  const canEdit = $derived(useCanEdit());
  const queryKey = $derived(["site-flags", site.id]);
  const flags = createQuery(() => ({ queryKey, queryFn: () => listFlags(site.id) }));
  let editing = $state<Flag | "new" | null>(null);

  let deleting = $state<Flag | null>(null);

  const toggle = createMutation(() => ({
    mutationFn: (flag: Flag) => updateFlag(site.id, flag.id, { ...asInput(flag), active: !flag.active }),
    onSuccess: (flag) => {
      toast.success(`${flag.key} ${flag.active ? "turned on" : "turned off"}`);
      return client.invalidateQueries({ queryKey });
    },
    onError: (error) => toast.error(error.message),
  }));
  const remove = createMutation(() => ({
    mutationFn: (flag: Flag) => deleteFlag(site.id, flag.id),
    onSuccess: async () => {
      deleting = null;
      await client.invalidateQueries({ queryKey });
    },
  }));
  const columns: Column<Flag>[] = $derived([
    {
      key: "key",
      header: "Key",
      sort: (flag) => flag.key,
      cell: keyCell,
    },
    {
      key: "active",
      header: "Active",
      sort: (flag) => (flag.active ? 1 : 0),
      stopRowClick: true,
      cell: activeCell,
    },
    {
      key: "read",
      header: "Last read",
      className: "hidden sm:table-cell",
      sort: (flag) => flag.last_called_at,
      cell: readCell,
    },
    {
      key: "calls",
      header: "Calls",
      className: "hidden md:table-cell",
      sort: (flag) => flag.calls.reduce((sum, call) => sum + call.count, 0),
      cell: callsCell,
    },
  ]);
  const actionsColumn: Column<Flag> = $derived({
    key: "actions",
    header: "Actions",
    className: "text-right",
    stopRowClick: true,
    cell: actionsCell,
  });
  const rows = $derived(flags.data ?? []);
</script>

{#snippet keyCell(flag: Flag)}
  <div class="min-w-0">
    {#if canEdit}
      <button type="button" class="row-link font-mono text-[0.75rem]" onclick={() => (editing = flag)}>
        {flag.key}
      </button>
    {:else}<span class="font-mono text-[0.75rem] text-[var(--ui-fg)]">
        {flag.key}
      </span>{/if}
    {#if flag.description}<p class="truncate text-[0.75rem] text-[var(--ui-fg-faint)]">
        {flag.description}
      </p>
    {/if}
  </div>
{/snippet}
{#snippet activeCell(flag: Flag)}
  <Switch
    aria-label={`${flag.key} active`}
    checked={flag.active}
    disabled={!canEdit || (toggle.isPending && toggle.variables?.id === flag.id)}
    onCheckedChange={() => toggle.mutate(flag)}
  />
{/snippet}
{#snippet readCell(flag: Flag)}{#if flag.last_called_at == null}{"never"}{:else}<time
      dateTime={epochIso(flag.last_called_at)}
      title={fullTime(epochIso(flag.last_called_at))}
    >
      {timeAgo(epochIso(flag.last_called_at))}
    </time>{/if}
{/snippet}
{#snippet callsCell(flag: Flag)}{#if flag.calls.length === 0}{"-"}{:else}<span
      class="flex flex-wrap gap-x-3 gap-y-0.5 font-mono text-[0.75rem]"
    >
      {#each flag.calls as call}<span>
          <span class="text-[var(--ui-fg-faint)]">{call.value}</span>
          {call.count.toLocaleString()}
        </span>{/each}
    </span>{/if}
{/snippet}
{#snippet actionsCell(flag: Flag)}
  <RowActions
    label={flag.key}
    actions={[
      { label: "Edit", onSelect: () => (editing = flag) },
      { label: "Delete", danger: true, onSelect: () => (deleting = flag) },
    ]}
  />
{/snippet}
{#snippet cardActions()}
  <Button variant="primary" onclick={() => (editing = "new")}>New flag</Button>
{/snippet}
<LayerCard
  className="lg:col-span-2"
  title="Feature flags"
  info="PostHog SDKs read these flags with the site's public id. Inactive flags are left out of the answer."
  actions={canEdit ? cardActions : undefined}
  flush
>
  {#if flags.error}
    <div class="px-4 pt-3">
      <ErrorText error={flags.error} />
    </div>
  {/if}
  {#if rows.length === 0 && !flags.isLoading}
    <CardText
      title="No feature flags"
      body="Add a flag to roll a feature out to a share of users, or to turn it off without a deploy."
    />
  {:else}
    <DataTable
      columns={canEdit ? [...columns, actionsColumn] : columns}
      {rows}
      rowKey={(flag) => flag.id}
      loading={flags.isLoading}
    />
  {/if}
  <p class="border-t border-[var(--ui-divider)] px-4 py-3 text-[0.75rem] text-[var(--ui-fg-faint)]">
    Server SDKs can evaluate flags in process with a <a data-route class="row-link" href="/settings/api?scope=flags:read">
      token with Feature flags read
    </a> as the personal API key.
  </p>
  <Dialog
    open={canEdit && editing !== null}
    wide
    title={editing === "new" ? "New feature flag" : `Edit ${editing?.key ?? "flag"}`}
    description="A user gets the flag when every property of a condition matches and the user falls inside its rollout."
    onClose={() => (editing = null)}
  >
    {#if editing}{#key editing === "new" ? "new" : editing.id}<FlagForm
          siteId={site.id}
          flag={editing === "new" ? undefined : editing}
          onDone={() => (editing = null)}
        />{/key}{/if}
  </Dialog><ConfirmDialog
    open={deleting !== null}
    title="Delete feature flag?"
    description={`${deleting?.key ?? "This flag"} and its usage counts are deleted. SDKs that still ask for it get no value.`}
    pending={remove.isPending}
    error={remove.error}
    onConfirm={() => deleting && remove.mutate(deleting)}
    onClose={() => {
      deleting = null;
      remove.reset();
    }}
  />
</LayerCard>
