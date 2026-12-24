<script lang="ts">
  import { createMutation, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { ErrorApp } from "@/lib/api";
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import { guideFor } from "@/lib/platform-guides";
  import { fullTime } from "@/lib/utils";
  import { timeAgo } from "@/svelte/lib/time.svelte";
  import { route, navigate } from "@/svelte/lib/router.svelte";
  import { UPLOAD_STEP } from "./helpers.svelte";
  import Stat from "@/svelte/components/charts/Stat.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import NotFound from "@/svelte/components/ui/NotFound.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import Skeleton from "@/svelte/components/ui/Skeleton.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import ReplaySettingsCard from "@/svelte/pages/replays/ReplaySettingsCard.svelte";
  import SetupGuide from "./SetupGuide.svelte";
  import DsnCard from "./DsnCard.svelte";
  import SourceMapsCard from "./SourceMapsCard.svelte";
  import AppQuota from "./AppQuota.svelte";
  import IngestProtection from "./IngestProtection.svelte";

  const { id = "" } = $derived(route.params);

  const canEdit = $derived(useCanEdit());
  const client = useQueryClient();
  const app = createQuery(() => ({
    queryKey: ["app", id],
    queryFn: () => api<ErrorApp>(`/api/error-apps/${id}`),
    refetchInterval: (query) => (query.state.data && !query.state.data.lastEventAt ? 3000 : false),
  }));
  let sawWaiting = $state(false);

  let showGuide = $state(false);

  let confirming = $state(false);

  const { hash } = $derived(route);
  $effect(() => {
    if (hash === `#${UPLOAD_STEP}`) showGuide = true;
  });
  const remove = createMutation(() => ({
    mutationFn: () => api(`/api/error-apps/${id}`, { method: "DELETE" }),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["apps"] });
      navigate("/errors/apps");
    },
  }));
  const data = $derived(app.data!);
  const receiving = $derived(data.lastEventAt != null);
  $effect(() => {
    if (!data) return;
    if (!receiving && !sawWaiting) sawWaiting = true;
  });
</script>

{#if app.isLoading}
  <div class="flex flex-col gap-6" aria-busy="true">
    <div class="space-y-2">
      <Skeleton className="h-3 w-32" /><Skeleton className="h-6 w-48" /><Skeleton className="h-3 w-72" />
    </div>
    <LayerCard><Skeleton className="h-16 w-full" /></LayerCard><LayerCard>
      <Skeleton className="h-40 w-full" />
    </LayerCard>
  </div>
{:else}{#if app.isError || !app.data}
    <NotFound
      error={app.error}
      title="App not found"
      body="This app was deleted, or it belongs to a workspace you are not in."
      back={{ to: "/errors/apps", label: "All apps" }}
    />
  {:else}
    <div class="flex flex-col gap-6">
      <div>
        <nav class="mb-2 flex items-center gap-2 text-[0.8125rem] text-[var(--ui-fg-faint)]">
          <a data-route href="/errors/apps">Apps</a><span>/</span><span class="text-[var(--ui-fg-dim)]">
            {data.name}
          </span>
        </nav>
        {#snippet pageActions()}
          <Button variant="danger" onclick={() => (confirming = true)}>Delete app</Button>
        {/snippet}
        <PageHeader
          title={data.name}
          keepTitle
          description={`App id ${data.id} · ${guideFor(data.platform).label}`}
          actions={canEdit ? pageActions : undefined}
        />
      </div>
      {#if receiving}
        <LayerCard
          title={sawWaiting ? "First event received" : "Activity"}
          description={sawWaiting ? "The SDK is connected. Errors from now on are grouped into issues." : undefined}
        >
          <div class="grid grid-cols-2 gap-4 md:grid-cols-4">
            <Stat label="Issues" value={data.issueCount.toLocaleString()} /><Stat
              label="Events"
              value={data.eventCount.toLocaleString()}
            />
            <div title={fullTime(data.lastEventAt)}><Stat label="Last event" value={timeAgo(data.lastEventAt)} /></div>
            <Stat label="Today" value={`${data.usedToday.toLocaleString()} / ${data.dailyQuota.toLocaleString()}`} />
          </div>
          {#snippet actions()}<a data-route class="button button-highlighted" href={`/errors?app=${data.id}`}>
              View issues
            </a>{/snippet}
        </LayerCard>
      {:else}
        <LayerCard
          title="Waiting for the first event"
          info="Follow the steps below. This page checks for new events every few seconds."
        >
          <p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">
            Nothing received yet. If the test error does not show up within a minute, check that the DSN below matches
            the one in your app and that your app can reach this server.
          </p>
          {#snippet actions()}
            <StatusBadge tone="info">Listening</StatusBadge>
          {/snippet}
        </LayerCard>
      {/if}
      <SetupGuide
        app={data}
        open={!receiving || showGuide}
        onToggle={receiving ? () => (showGuide = !showGuide) : undefined}
      /><SourceMapsCard app={data} /><DsnCard dsn={data.dsn} />{#key String(data.quotaOverride ?? "inherit")}<AppQuota
          app={data}
        />{/key}{#key JSON.stringify([data.allowedDomains, data.inboundFilters, data.spikeProtection, data.acceptCheckIns])}<IngestProtection
          app={data}
        />{/key}{#key JSON.stringify( [data.replays.enabled, data.replays.dailyBytes, data.replays.hourlyLimit] )}<ReplaySettingsCard
          app={data}
        />{/key}<ConfirmDialog
        open={confirming}
        title="Delete app?"
        description={`${data.name}, its ${data.issueCount.toLocaleString()} issues, and every stored event are deleted. SDKs using this DSN are rejected. This cannot be undone.`}
        confirmLabel="Delete app"
        pending={remove.isPending}
        error={remove.error}
        onConfirm={() => remove.mutate()}
        onClose={() => (confirming = false)}
      />
    </div>
  {/if}
{/if}
