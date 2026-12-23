<script lang="ts">
  import { createMutation, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { TelemetrySource } from "@/lib/logs";
  import { useCanEdit, useListScope } from "@/svelte/lib/workspace.svelte";
  import { otelEnv, otlpEndpoint } from "@/lib/otel-guides";
  import { timeAgo } from "@/svelte/lib/time.svelte";

  import { route, navigate } from "@/svelte/lib/router.svelte";
  import { quotaLabel } from "./helpers.svelte";
  import CodeBlock from "@/svelte/components/setup-guide/CodeBlock.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import CopyInput from "@/svelte/components/ui/CopyInput.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import NotFound from "@/svelte/components/ui/NotFound.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import Skeleton from "@/svelte/components/ui/Skeleton.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import EditSourceDialog from "./EditSourceDialog.svelte";
  import IntakeTable from "./IntakeTable.svelte";
  import SetupExamples from "./SetupExamples.svelte";

  const { id = "" } = $derived(route.params);
  const location = route;

  const canEdit = $derived(useCanEdit());
  const client = useQueryClient();
  const scope = $derived(useListScope({ allProjects: true }));
  let token = $state<string | null>((() => (location.state as { token?: string } | null)?.token ?? null)());

  $effect(() => {
    if (location.state) navigate(location.pathname, { replace: true, state: null });
  });
  const sources = createQuery(() => ({
    queryKey: scope.key("telemetry-sources"),
    queryFn: () => api<TelemetrySource[]>(scope.path("/api/telemetry-sources")),
    refetchInterval: (query) => (query.state.data?.find((item) => item.id === id)?.firstLogAt ? false : 3000),
  }));
  let sawWaiting = $state(false);

  let editing = $state<"rename" | "quota" | null>(null);

  let confirming = $state<"rotate" | "delete" | null>(null);

  const act = createMutation(() => ({
    mutationFn: async (kind: "rotate" | "delete") => {
      if (kind === "delete") {
        await api<void>(`/api/telemetry-sources/${id}`, { method: "DELETE" });
        navigate("/sources");
        return;
      }
      const rotated = await api<{ token: string }>(`/api/telemetry-sources/${id}/rotate`, { method: "POST" });
      token = rotated.token;
    },
    onSuccess: async () => {
      confirming = null;
      await client.invalidateQueries({ queryKey: ["telemetry-sources"] });
    },
  }));
  const source = $derived(sources.data?.find((item) => item.id === id));
  const receiving = $derived(source?.firstLogAt !== null);
  $effect(() => {
    if (!receiving && !sawWaiting) sawWaiting = true;
  });
  const origin = $derived(window.location.origin);
  const shownToken = $derived(token ?? "<token>");
</script>

{#if sources.isLoading}
  <div class="flex flex-col gap-6" aria-busy="true">
    <Skeleton className="h-6 w-48" /><LayerCard><Skeleton className="h-16 w-full" /></LayerCard><LayerCard>
      <Skeleton className="h-40 w-full" />
    </LayerCard>
  </div>
{:else}{#if !source}
    <NotFound
      error={sources.error}
      title="Source not found"
      body="This source was deleted, or it belongs to a workspace you are not in."
      back={{ to: "/sources", label: "All sources" }}
    />
  {:else}
    <div class="flex flex-col gap-6">
      <div>
        <nav class="mb-2 flex items-center gap-2 text-[0.8125rem] text-[var(--ui-fg-faint)]">
          <a data-route href="/sources">Sources</a><span>/</span><span class="text-[var(--ui-fg-dim)]">
            {source.name}
          </span>
        </nav>
        {#snippet pageActions()}
          <Button onclick={() => (editing = "rename")}>Rename</Button><Button onclick={() => (editing = "quota")}>
            Daily quota
          </Button><Button onclick={() => (confirming = "rotate")}>Rotate token</Button><Button
            variant="danger"
            onclick={() => (confirming = "delete")}
          >
            Delete
          </Button>
        {/snippet}
        <PageHeader
          title={source.name}
          keepTitle
          description={`Token …${source.tokenHint} · daily quota ${quotaLabel(source).toLowerCase()} · created ${timeAgo(source.createdAt)}`}
          actions={canEdit ? pageActions : undefined}
        />
      </div>
      {#if receiving}
        <LayerCard
          title={sawWaiting ? "First log received" : "Receiving data"}
          description={`First log ${timeAgo(source.firstLogAt)}.`}
        >
          <IntakeTable {source} />
          {#snippet actions()}<a data-route class="button button-highlighted" href="/logs"> View logs </a>{/snippet}
        </LayerCard>
      {:else}
        <LayerCard
          title="Waiting for the first data"
          info="Set the two variables below and start your app. This page checks every few seconds."
        >
          <IntakeTable {source} />
          {#snippet actions()}
            <StatusBadge tone="info">Listening</StatusBadge>
          {/snippet}
        </LayerCard>
      {/if}
      {#if token}
        <LayerCard
          title="Token"
          info="Copy it now. Owlee stores only its hash and cannot show it again. The examples below include it."
        >
          <CopyInput value={token} label="Copy token" />
        </LayerCard>
      {/if}
      <LayerCard
        title="Endpoint"
        info={token
          ? "Set these in the environment of the app or Collector."
          : "Replace <token> with the token shown when the source was made. Lost it? Rotate the token."}
      >
        <div class="flex flex-col gap-3">
          <CopyInput value={otlpEndpoint(origin)} label="Copy endpoint" /><CodeBlock
            file="Environment variables"
            code={otelEnv(origin, shownToken).join("\n")}
          />
        </div>
      </LayerCard><SetupExamples {origin} token={shownToken} />
      {#if editing}
        <EditSourceDialog kind={editing} {source} onClose={() => (editing = null)} />
      {/if}
      <ConfirmDialog
        open={confirming !== null}
        title={confirming === "delete" ? `Delete ${source.name}?` : `Rotate the token of ${source.name}?`}
        description={confirming === "delete"
          ? "Its logs, traces, and metrics are deleted, and senders using its token are rejected. This cannot be undone."
          : "The current token stops working at once. Senders must get the new one."}
        confirmLabel={confirming === "delete" ? "Delete source" : "Rotate token"}
        pending={act.isPending}
        error={act.error}
        onConfirm={() => confirming && act.mutate(confirming)}
        onClose={() => {
          confirming = null;
          act.reset();
        }}
      />
    </div>
  {/if}
{/if}
