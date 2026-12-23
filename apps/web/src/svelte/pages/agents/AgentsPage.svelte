<script lang="ts">
  import { createMutation, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import type { Column } from "@/svelte/components/data-table/helpers.svelte";
  import type { Agent, CreatedAgent } from "@/lib/api";
  import { api, deleteAgent } from "@/lib/api";
  import { useCanEdit, useListScope } from "@/svelte/lib/workspace.svelte";
  import { timeAgo } from "@/svelte/lib/time.svelte";
  import DataTable from "@/svelte/components/data-table/DataTable.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import Dialog from "@/svelte/components/ui/Dialog.svelte";
  import Empty from "@/svelte/components/ui/Empty.svelte";
  import FilterChips from "@/svelte/components/ui/FilterChips.svelte";
  import FilterValue from "@/svelte/components/ui/FilterValue.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import RowActions from "@/svelte/components/ui/RowActions.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import ProjectTag from "@/svelte/components/project/ProjectTag.svelte";
  import NewAgentForm from "./NewAgentForm.svelte";
  import AgentDetails from "./AgentDetails.svelte";
  import AgentSetup from "./AgentSetup.svelte";

  const client = useQueryClient();
  const canEdit = $derived(useCanEdit());
  const scope = $derived(useListScope());
  const query = createQuery(() => ({
    queryKey: scope.key("agents"),
    queryFn: () => api<Agent[]>(scope.path("/api/agents")),
    refetchInterval: 10_000,
  }));
  let open = $state(false);

  let created = $state<CreatedAgent | null>(null);
  function setCreated(next: typeof created) {
    created = next;
  }
  let search = $state("");

  let onlineFilter = $state<boolean | null>(null);

  let deleting = $state<Agent | null>(null);

  let viewing = $state<Agent | null>(null);
  function setViewing(next: typeof viewing) {
    viewing = next;
  }
  const remove = createMutation(() => ({
    mutationFn: deleteAgent,
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["agents"] });
      deleting = null;
    },
  }));
  const filtered = $derived(
    (query.data ?? []).filter(
      (agent) =>
        agent.name.toLowerCase().includes(search.trim().toLowerCase()) &&
        (onlineFilter === null || agent.online === onlineFilter),
    ),
  );
  const agentColumns: Column<Agent>[] = $derived([
    {
      key: "name",
      header: "Name",
      sort: (agent) => agent.name,
      cellClassName: "font-medium text-[var(--ui-fg)]",
      cell: nameCell,
    },
    {
      key: "status",
      header: "Status",
      sort: (agent) => (agent.online ? "Online" : "Offline"),
      cell: statusCell,
    },
    {
      key: "monitors",
      header: "Monitors",
      className: "hidden sm:table-cell",
      sort: (agent) => agent.monitor_count,
      cell: monitorsCell,
    },
    {
      key: "seen",
      header: "Last seen",
      className: "hidden md:table-cell",
      sort: (agent) => (agent.last_seen_at ? Date.parse(agent.last_seen_at) : null),
      cell: seenCell,
    },
  ]);
  const actionsColumn: Column<Agent> = $derived({
    key: "actions",
    header: "Actions",
    className: "text-right",
    cell: actionsCell,
  });

  function closeNew() {
    open = false;
    created = null;
  }
  const filters = $derived(
    onlineFilter === null
      ? []
      : [
          {
            key: "status",
            label: `Status: ${onlineFilter ? "Online" : "Offline"}`,
            onRemove: () => (onlineFilter = null),
          },
        ],
  );
</script>

{#snippet nameCell(agent: Agent)}{agent.name}<ProjectTag id={agent.project_id} />
{/snippet}
{#snippet statusCell(agent: Agent)}
  <FilterValue
    active={onlineFilter === agent.online}
    label={agent.online ? "Online" : "Offline"}
    onToggle={() => (onlineFilter = onlineFilter === agent.online ? null : agent.online)}
  >
    <StatusBadge tone={agent.online ? "success" : "neutral"}>{agent.online ? "Online" : "Offline"}</StatusBadge>
  </FilterValue>
{/snippet}
{#snippet monitorsCell(agent: Agent)}{agent.monitor_count}{/snippet}
{#snippet seenCell(agent: Agent)}{timeAgo(agent.last_seen_at)}{/snippet}
{#snippet actionsCell(agent: Agent)}
  <RowActions
    label={agent.name}
    actions={[
      { label: "Details", onSelect: () => (viewing = agent) },
      { label: "Delete", danger: true, onSelect: () => (deleting = agent) },
    ]}
  />
{/snippet}
{#snippet newAgent()}
  <Button variant="primary" onclick={() => (open = true)}>New agent</Button>
{/snippet}
<div class="flex flex-col gap-6">
  <PageHeader
    title="Agents"
    info="Agents run checks inside private networks. Each agent reads its checks from a config file on its host and reports results over outbound HTTPS, so nothing needs to be exposed."
  />
  {#if !query.isLoading && (query.data?.length ?? 0) === 0}
    <Empty
      title="No agents"
      body="Add one, list the checks in its config file, and run it next to the services you want to check. Its checks show up under Monitors, in the agent's project."
      action={canEdit ? newAgent : undefined}
    />
  {:else}
    <LayerCard title="All agents" actions={canEdit ? newAgent : null} flush>
      <div class="flex items-center gap-2 border-b border-[var(--ui-divider)] p-2">
        <Input
          class="max-w-64"
          value={search}
          oninput={(event) => (search = event.currentTarget.value)}
          placeholder="Search agents"
          aria-label="Search agents"
        /><FilterChips {filters} onClear={() => (onlineFilter = null)} />
      </div>
      <DataTable
        columns={canEdit ? [...agentColumns, actionsColumn] : agentColumns}
        rows={filtered}
        rowKey={(agent) => agent.id}
        loading={query.isLoading}
      />
      {#if !query.isLoading && filtered.length === 0}<p
          class="flex h-12 items-center justify-center px-4 text-[0.8125rem] text-[var(--ui-fg-faint)]"
        >
          No agents match your search or filters.
        </p>
      {/if}
    </LayerCard>
  {/if}
  <Dialog
    open={canEdit && open}
    wide={created !== null}
    title={created ? `${created.name} is ready` : "New agent"}
    description={created
      ? "Copy the token now. Owlee stores only its hash and cannot show it again."
      : "The name is shown as the check region."}
    onClose={closeNew}
  >
    {#if created}
      <AgentSetup token={created.token} connecting={created} onDone={closeNew} />
    {:else}{#if open}
        <NewAgentForm onCreated={setCreated} />
      {/if}
    {/if}
  </Dialog><Dialog
    open={canEdit && viewing !== null}
    wide
    title={viewing?.name ?? "Agent"}
    description="Owlee stores only a hash of the token, so it cannot show it again. Regenerate the token to get a new one."
    onClose={() => (viewing = null)}
  >
    {#if viewing}{#key viewing.id}<AgentDetails
          agent={viewing}
          onRenamed={setViewing}
          onDone={() => (viewing = null)}
        />{/key}{/if}
  </Dialog><ConfirmDialog
    open={deleting !== null}
    title="Delete agent?"
    description={`${deleting?.name ?? "This agent"} and its token will be deleted, so its host can no longer report checks. An agent that still has monitors cannot be deleted.`}
    pending={remove.isPending}
    error={remove.error}
    onConfirm={() => deleting && remove.mutate(deleting.id)}
    onClose={() => {
      deleting = null;
      remove.reset();
    }}
  />
</div>
