<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { Dashboard } from "@/lib/api";
  import type { TelemetrySource } from "@/lib/logs";
  import { useListScope } from "@/svelte/lib/workspace.svelte";
  import { inUse } from "./helpers.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import Skeleton from "@/svelte/components/ui/Skeleton.svelte";
  import SetupCard from "./SetupCard.svelte";
  import AiToolsCard from "./AiToolsCard.svelte";
  import QuotaNotice from "./QuotaNotice.svelte";
  import MonitorsCard from "./MonitorsCard.svelte";
  import IncidentsCard from "./IncidentsCard.svelte";
  import PagesCard from "./PagesCard.svelte";
  import ErrorsCard from "./ErrorsCard.svelte";
  import ObservabilityCard from "./ObservabilityCard.svelte";
  import TrafficCard from "./TrafficCard.svelte";

  const scope = $derived(useListScope());
  const home = createQuery(() => ({
    queryKey: scope.key("dashboard"),
    queryFn: () => api<Dashboard>(scope.path("/api/dashboard")),
    refetchInterval: 15_000,
  }));
  const sources = createQuery(() => ({
    queryKey: scope.key("telemetry-sources"),
    queryFn: () => api<TelemetrySource[]>(scope.path("/api/telemetry-sources")),
  }));
  // Read `home.data` first: a query only reports changes to the fields that were read, so it would stay undefined when
  // `sources` loads last.
  const data = $derived(home.data && !sources.isPending ? home.data : undefined);
  const sourceList = $derived(sources.data ?? []);
  const used = $derived(inUse(data!, sourceList));
</script>

{#if !data}
  <div class="flex flex-col gap-6">
    <PageHeader title="Home" info="Monitors, incidents, errors, and traffic." />
    {#if home.error}
      <ErrorText error={home.error} />
    {:else}
      <div class="flex flex-col gap-6" aria-busy="true">
        <LayerCard><Skeleton className="h-32 w-full" /></LayerCard>
        <div class="grid items-start gap-6 lg:grid-cols-2">
          <LayerCard><Skeleton className="h-24 w-full" /></LayerCard><LayerCard>
            <Skeleton className="h-24 w-full" />
          </LayerCard>
        </div>
      </div>
    {/if}
  </div>
{:else}{#if !used.status && !used.errors && !used.observability && !used.analytics}
    <div class="flex flex-col gap-6">
      <PageHeader title="Get started" info="Owlee does four things. Set up the ones you need." />
      <div class="grid gap-6 lg:grid-cols-2">
        <SetupCard id="status" /><SetupCard id="errors" /><SetupCard id="observability" /><SetupCard id="analytics" />
      </div>
      <AiToolsCard />
    </div>
  {:else}
    <div class="flex flex-col gap-6">
      <PageHeader title="Home" info="Monitors, incidents, errors, and traffic." /><ErrorText
        error={home.error}
      /><QuotaNotice hits={data.quota_hits} />
      {#if used.status}
        <MonitorsCard {data} />
        <div class="grid items-start gap-6 lg:grid-cols-2">
          <IncidentsCard incidents={data.incidents} /><PagesCard pages={data.pages} />
        </div>
      {/if}
      <div class="grid items-start gap-6 lg:grid-cols-2">
        {#if used.errors}
          <ErrorsCard errors={data.errors} />
        {:else}
          <SetupCard id="errors" />
        {/if}
        {#if used.analytics}
          <TrafficCard analytics={data.analytics} />
        {:else}
          <SetupCard id="analytics" />
        {/if}
        {#if used.observability}
          <ObservabilityCard sources={sourceList} />
        {:else}
          <SetupCard id="observability" />
        {/if}
        {#if !used.status}
          <SetupCard id="status" />
        {/if}
      </div>
    </div>
  {/if}
{/if}
