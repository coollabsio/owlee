<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { InsightSite } from "@/lib/api";
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import { cn } from "@/lib/utils";
  import { route, setParams } from "@/svelte/lib/router.svelte";
  import { ranges, tabs, parseView, viewSearch, rangeQuery } from "./helpers.svelte";
  import type { Tab, SiteView } from "./helpers.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import NotFound from "@/svelte/components/ui/NotFound.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  import Skeleton from "@/svelte/components/ui/Skeleton.svelte";
  import UnverifiedBanner from "./UnverifiedBanner.svelte";
  import OverviewPanel from "./OverviewPanel.svelte";
  import RealtimePanel from "./RealtimePanel.svelte";
  import EventsPanel from "./EventsPanel.svelte";
  import VisitorsPanel from "./VisitorsPanel.svelte";
  import SetupPanel from "./SetupPanel.svelte";
  import SettingsPanel from "./SettingsPanel.svelte";
  const { siteId } = $derived(route.params);
  const query = createQuery(() => ({
    queryKey: ["sites", "detail", siteId],
    queryFn: () => api<InsightSite>(`/api/sites/${siteId}`),
    refetchInterval: (state) => (state.state.data && state.state.data.last_event_at == null ? 3000 : false),
  }));
  const params = $derived(new URLSearchParams(route.search));
  const canEdit = $derived(useCanEdit());
  let landing = $state<Tab | null>(null);

  let sawWaiting = $state(false);

  const site = $derived(query.data);
  $effect(() => {
    if (site && landing == null) landing = site.last_event_at == null && canEdit ? "setup" : "overview";
  });
  $effect(() => {
    if (site && site.last_event_at == null && !sawWaiting) sawWaiting = true;
  });
  const view = $derived(parseView(params));
  const tab = $derived(view.tab ?? landing);
  const setView = (patch: Partial<SiteView>) =>
    setParams(
      viewSearch({ ...parseView(new URLSearchParams(window.location.search)), ...patch }, landing ?? "overview"),
    );
  const overviewSearch = $derived(viewSearch({ tab: "overview", range: view.range }, landing ?? "overview").toString());
  const overviewLink = $derived(`/analytics/${site?.id}${overviewSearch ? `?${overviewSearch}` : ""}`);
  // The range ends now. Set it again when the site changes, such as at its first event, and on each click on a tab.
  const range = $derived.by(() => {
    void site;
    void route.key;
    return rangeQuery(view.range);
  });
</script>

{#if query.isLoading || (site && landing == null)}
  <div class="flex flex-col gap-6" aria-busy="true">
    <div class="space-y-2"><Skeleton className="h-6 w-40" /><Skeleton className="h-3 w-72" /></div>
    <LayerCard><Skeleton className="h-16 w-full" /></LayerCard><LayerCard>
      <Skeleton className="h-40 w-full" />
    </LayerCard>
  </div>
{:else}{#if !site || !landing}
    <NotFound
      error={query.error}
      title="Site not found"
      body="This site was deleted, or it belongs to a workspace you are not in."
      back={{ to: "/analytics", label: "All sites" }}
    />
  {:else}
    <div class="flex flex-col gap-6">
      {#snippet pageActions()}
        <Select
          className="w-36"
          aria-label="Range"
          value={view.range}
          options={ranges.map((range) => ({ value: range.id, label: range.label }))}
          onChange={(range) => setView({ range })}
        />
      {/snippet}
      <PageHeader
        title={site.name}
        keepTitle
        description={site.domain}
        info="No cookies, no stored IP addresses"
        actions={tabs.find((item) => item.id === tab)!.ranged ? pageActions : undefined}
      />
      {#if !site.ingest_open}
        <UnverifiedBanner {site} />
      {/if}
      <div class="-mt-2 min-w-0 border-b border-[var(--ui-divider)]">
        <nav class="-mb-px flex gap-1 overflow-x-auto overflow-y-hidden" aria-label="Site sections">
          {#each tabs as item}
            <button
              type="button"
              aria-current={item.id === tab ? "page" : undefined}
              class={cn(
                "h-9 shrink-0 border-b-2 px-2.5 text-[0.8125rem] font-medium transition-colors",
                item.id === tab
                  ? "border-[var(--ui-accent)] text-[var(--ui-fg)]"
                  : "border-transparent text-[var(--ui-fg-faint)] hover:text-[var(--ui-fg)]",
              )}
              onclick={() => setView({ tab: item.id })}
            >
              {item.label}
            </button>
          {/each}
        </nav>
      </div>
      {#if tab === "overview"}
        <OverviewPanel {siteId} query={range} />
      {/if}
      {#if tab === "setup"}
        <SetupPanel {site} {sawWaiting} {overviewLink} />
      {/if}
      {#if tab === "realtime"}
        <RealtimePanel {siteId} />
      {/if}
      {#if tab === "events"}
        <EventsPanel {siteId} query={range} />
      {/if}
      {#if tab === "visitors"}
        <VisitorsPanel {siteId} query={range} />
      {/if}
      {#if tab === "settings"}
        <SettingsPanel {site} />
      {/if}
    </div>
  {/if}
{/if}
