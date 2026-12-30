<script lang="ts">
  import { createMutation, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import { api } from "@/lib/api";
  import type { Channel } from "@/lib/api";
  import { formatTime, providerLabel } from "@/lib/utils";
  import { deliveryStatus } from "./helpers.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import FilterChips from "@/svelte/components/ui/FilterChips.svelte";
  import FilterValue from "@/svelte/components/ui/FilterValue.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import RowActions from "@/svelte/components/ui/RowActions.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import ChannelForm from "./ChannelForm.svelte";
  import CardText from "./CardText.svelte";

  const client = useQueryClient();
  const query = createQuery(() => ({
    queryKey: ["notifications"],
    queryFn: () => api<Channel[]>("/api/notifications"),
  }));
  let open = $state(false);

  let editing = $state<Channel | null>(null);

  let deleting = $state<Channel | null>(null);

  let providerFilter = $state<Channel["provider"] | null>(null);

  const test = createMutation(() => ({
    mutationFn: (id: string) => api<Channel>(`/api/notifications/${id}/test`, { method: "POST" }),
    onSuccess: () => client.invalidateQueries({ queryKey: ["notifications"] }),
  }));
  const remove = createMutation(() => ({
    mutationFn: (id: string) => api(`/api/notifications/${id}`, { method: "DELETE" }),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["notifications"] });
      deleting = null;
    },
  }));
  const all = $derived(query.data ?? []);
  const channels = $derived(all.filter((channel) => !providerFilter || channel.provider === providerFilter));
  const columns: Column<Channel>[] = $derived([
    {
      key: "name",
      header: "Channel",
      sort: (channel) => channel.name,
      cellClassName: "max-w-[20rem]",
      cell: nameCell,
    },
    {
      key: "scope",
      header: "Scope",
      className: "hidden md:table-cell",
      cellClassName: "whitespace-nowrap",
      sort: (channel) => channel.monitor_ids.length,
      cell: scopeCell,
    },
    {
      key: "delivery",
      header: "Last delivery",
      className: "hidden xl:table-cell",
      cellClassName: "max-w-[16rem]",
      sort: (channel) => (channel.deliveries[0] ? Date.parse(channel.deliveries[0].created_at) : null),
      cell: deliveryCell,
    },
    {
      key: "status",
      header: "Status",
      sort: (channel) => (channel.enabled ? "Enabled" : "Off"),
      cell: statusCell,
    },
    {
      key: "actions",
      header: "Actions",
      className: "text-right",
      cell: actionsCell,
    },
  ]);
</script>

{#snippet nameCell(channel: Channel)}
  <div class="font-medium text-[var(--ui-fg)]">{channel.name}</div>
  <div class="truncate text-[0.6875rem] text-[var(--ui-fg-faint)]">
    <FilterValue
      active={providerFilter === channel.provider}
      label={providerLabel[channel.provider]}
      onToggle={() => (providerFilter = providerFilter === channel.provider ? null : channel.provider)}
    >
      {providerLabel[channel.provider]}
    </FilterValue>{" "}· {channel.config.unreadable
      ? "Settings unreadable, edit to re-enter"
      : channel.config.to || channel.config.url_preview || (channel.config.chat_id && `chat ${channel.config.chat_id}`) || (channel.config.topic && `${channel.config.server_url}/${channel.config.topic}`)}
  </div>
{/snippet}
{#snippet scopeCell(channel: Channel)}{channel.monitor_ids.length === 0
    ? "All monitors"
    : `${channel.monitor_ids.length} monitors`}{#if channel.error_issues}
    <div class="text-[0.6875rem] text-[var(--ui-fg-faint)]">and error issues</div>
  {/if}
{/snippet}
{#snippet deliveryCell(channel: Channel)}{const last = $derived(channel.deliveries[0])}{#if !last}{"-"}{:else}
    <div class="truncate">
      {deliveryStatus(last)} · {last.event}
    </div>
    <div class="truncate text-[0.6875rem] text-[var(--ui-fg-faint)]">
      {formatTime(last.created_at)}{last.attempts > 1 ? ` · ${last.attempts} attempts` : ""}{last.error
        ? ` · ${last.error}`
        : ""}
    </div>
  {/if}
{/snippet}
{#snippet statusCell(channel: Channel)}
  <StatusBadge tone={channel.enabled ? "success" : "neutral"}>
    {channel.enabled ? "Enabled" : "Off"}
  </StatusBadge>
{/snippet}
{#snippet actionsCell(channel: Channel)}
  <RowActions
    label={channel.name}
    actions={[
      { label: "Edit", onSelect: () => (editing = channel) },
      { label: "Send test", onSelect: () => test.mutate(channel.id), disabled: test.isPending },
      { label: "Delete", danger: true, onSelect: () => (deleting = channel) },
    ]}
  />
{/snippet}
<div class="flex flex-col gap-6">
  <PageHeader
    title="Notifications"
    info="Email, webhooks, Slack, Discord, Telegram, and ntfy. Slack and Discord use their incoming-webhook URL; Telegram uses a bot token and a chat ID; ntfy uses a server URL and a topic."
  /><ErrorText error={test.error} /><LayerCard
    title="Channels"
    description={query.data ? `${all.length} total` : undefined}
    flush
  >
    {#if providerFilter}
      <div class="border-b border-[var(--ui-divider)] p-2">
        <FilterChips
          filters={[
            {
              key: "provider",
              label: `Type: ${providerLabel[providerFilter]}`,
              onRemove: () => (providerFilter = null),
            },
          ]}
          onClear={() => (providerFilter = null)}
        />
      </div>
    {/if}
    {#if !query.isLoading && all.length === 0}
      <CardText
        title="No channels"
        body="A channel with no monitors attached hears every transition. Link one to narrow it."
      />
    {:else}{#if !query.isLoading && channels.length === 0}
        <CardText title="No matching channels" body="Remove the type filter to see every channel." />
      {:else}
        <DataTable {columns} rows={channels} rowKey={(channel) => channel.id} loading={query.isLoading} />
      {/if}
    {/if}
    {#snippet actions()}
      <Button variant="primary" onclick={() => (open = true)}>New channel</Button>
    {/snippet}
  </LayerCard><Dialog
    {open}
    title="New channel"
    description="Alerts fire when a monitor changes state, and for new or regressed error issues."
    onClose={() => (open = false)}
  >
    {#if open}
      <ChannelForm onDone={() => (open = false)} />
    {/if}
  </Dialog><Dialog
    open={editing !== null}
    title="Edit channel"
    description={editing?.name}
    onClose={() => (editing = null)}
  >
    {#if editing}{#key editing.id}<ChannelForm channel={editing} onDone={() => (editing = null)} />{/key}{/if}
  </Dialog><ConfirmDialog
    open={deleting !== null}
    title="Delete notification channel?"
    description={`${deleting?.name ?? "This channel"} will stop sending alerts and its delivery history will be deleted.`}
    pending={remove.isPending}
    error={remove.error}
    onConfirm={() => deleting && remove.mutate(deleting.id)}
    onClose={() => {
      deleting = null;
      remove.reset();
    }}
  />
</div>
