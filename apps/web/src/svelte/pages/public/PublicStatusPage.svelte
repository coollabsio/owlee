<script lang="ts">
  import { createInfiniteQuery, createQuery } from "@tanstack/svelte-query";
  import { api, flattenPages, withCursor } from "@/lib/api";
  import type { Paged, PublicIncident, PublicPage } from "@/lib/api";
  import { formatTime, percent, stateLabel } from "@/lib/utils";
  import { route } from "@/svelte/lib/router.svelte";
  import { bannerCopy, tone, notFound } from "./helpers.svelte";
  import UptimeBars from "@/svelte/components/charts/UptimeBars.svelte";
  import Empty from "@/svelte/components/ui/Empty.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import LoadMore from "@/svelte/components/ui/LoadMore.svelte";
  import Skeleton from "@/svelte/components/ui/Skeleton.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";

  let { slug: hostedSlug }: { slug?: string } = $props();
  const params = $derived(route.params);
  const slug = $derived(hostedSlug ?? params.slug ?? "");
  const query = createQuery(() => ({
    queryKey: ["public", slug],
    queryFn: () => api<PublicPage>(`/api/public/${slug}`),
    // A missing page stays missing; any other failure retries on the next tick.
    refetchInterval: (query) => (notFound(query.state.error) ? false : 15_000),
  }));
  let wantOlder = $state(false);

  const olderFrom = $derived(query.data?.incidents_next_cursor ?? "");
  const older = createInfiniteQuery(() => ({
    queryKey: ["public-incidents", slug, olderFrom],
    queryFn: ({ pageParam }) => api<Paged<PublicIncident>>(withCursor(`/api/public/${slug}/incidents`, pageParam)),
    initialPageParam: olderFrom,
    getNextPageParam: (page) => page.next_cursor ?? undefined,
    enabled: wantOlder && Boolean(olderFrom),
  }));
  const title = $derived(query.data?.title);
  $effect(() => {
    if (!title) return;
    const previous = document.title;
    document.title = title;
    return () => {
      document.title = previous;
    };
  });
  const page = $derived(query.data!);
  const banner = $derived(bannerCopy[page.banner]);
  const active = $derived(page.open_incidents);
  const history = $derived(
    flattenPages([page.incidents, ...(older.data?.pages.map((slice) => slice.items) ?? [])]).filter(
      (incident) => incident.status === "resolved",
    ),
  );
  const loadOlder = $derived(
    wantOlder
      ? {
          hasNextPage: older.isLoading || older.hasNextPage,
          isFetchingNextPage: older.isFetching,
          fetchNextPage: older.fetchNextPage,
        }
      : { hasNextPage: Boolean(olderFrom), isFetchingNextPage: false, fetchNextPage: () => (wantOlder = true) },
  );
  const maintenances = $derived(
    page.maintenances.filter((item) => item.active || new Date(item.starts_at).getTime() > query.dataUpdatedAt),
  );
</script>

{#if query.isLoading}
  <div class="min-h-svh bg-[var(--ui-canvas)]" aria-busy="true">
    <div class="mx-auto flex max-w-3xl flex-col gap-6 px-4 py-12 sm:py-16">
      <div class="space-y-2"><Skeleton className="h-7 w-48" /><Skeleton className="h-3 w-72" /></div>
      <LayerCard><Skeleton className="h-8 w-56" /></LayerCard><LayerCard>
        <Skeleton className="h-40 w-full" />
      </LayerCard>
    </div>
  </div>
{:else}{#if !query.data}
    <div class="grid min-h-svh place-items-center bg-[var(--ui-canvas)] px-4">
      <div class="w-full max-w-md">
        {#if notFound(query.error)}
          <Empty title="Status page not found" body="Check the address of the page." />
        {:else}
          <Empty title="Status page unavailable" body="The status page could not be loaded. Retrying…" />
        {/if}
      </div>
    </div>
  {:else}
    <div class="min-h-svh bg-[var(--ui-canvas)] text-[var(--ui-fg)]">
      <div class="mx-auto flex max-w-3xl flex-col gap-6 px-4 py-12 sm:py-16">
        <header class="flex items-start justify-between gap-4">
          <div class="min-w-0">
            <h1 class="text-[1.5rem] font-semibold leading-8 tracking-tight">{page.title}</h1>
            {#if page.description}<p class="mt-1 text-[0.8125rem] text-[var(--ui-fg-faint)]">{page.description}</p>
            {/if}
          </div>
          {#if page.homepage_url}<a class="button shrink-0" href={page.homepage_url}>Homepage</a>{/if}
        </header>
        <LayerCard title="Current status">
          <p class="text-[1.125rem] font-semibold text-[var(--ui-fg)]">{banner.title}</p>
          {#snippet actions()}
            <StatusBadge tone={banner.tone}>{banner.label}</StatusBadge>
          {/snippet}
        </LayerCard>
        {#if maintenances.length > 0}
          <LayerCard title="Maintenance" flush>
            <ul>
              {#each maintenances as item}
                <li class="border-t border-[var(--ui-divider)] px-4 py-3 first:border-t-0">
                  <div class="flex flex-wrap items-center gap-2">
                    <span class="text-[0.8125rem] font-medium text-[var(--ui-fg)]">{item.title}</span><StatusBadge
                      tone={item.active ? "info" : "neutral"}
                    >
                      {item.active ? "In progress" : "Scheduled"}
                    </StatusBadge>
                  </div>
                  {#if item.message}<p class="mt-1 text-[0.8125rem] text-[var(--ui-fg-dim)]">{item.message}</p>
                  {/if}
                  <p class="mt-1 text-[0.6875rem] text-[var(--ui-fg-faint)]">
                    {formatTime(item.starts_at)} - {formatTime(item.ends_at)}
                  </p>
                </li>
              {/each}
            </ul>
          </LayerCard>
        {/if}
        <LayerCard title="Components" description="Uptime over the last 90 days." flush>
          {#if page.components.length === 0}<p
              class="px-4 py-10 text-center text-[0.8125rem] text-[var(--ui-fg-faint)]"
            >
              No components on this page yet.
            </p>
          {:else}<ul>
              {#each page.components as component}
                <li class="border-t border-[var(--ui-divider)] p-4 first:border-t-0">
                  <div class="flex items-start justify-between gap-3">
                    <div class="min-w-0">
                      <div class="text-[0.8125rem] font-medium text-[var(--ui-fg)]">{component.name}</div>
                      {#if component.description}<p class="text-[0.75rem] text-[var(--ui-fg-faint)]">
                          {component.description}
                        </p>
                      {/if}
                    </div>
                    <div class="flex shrink-0 flex-col items-end gap-1">
                      <StatusBadge tone={tone(component.state)}>{stateLabel[component.state]}</StatusBadge>
                      <div class="text-[0.6875rem] text-[var(--ui-fg-faint)]">
                        {percent(component.uptime_90d)} uptime
                      </div>
                    </div>
                  </div>
                  <UptimeBars bars={component.bars} className="mt-3" />
                  <div class="mt-1 flex justify-between text-[0.6875rem] text-[var(--ui-fg-faint)]">
                    <span>90 days ago</span><span>Today</span>
                  </div>
                </li>
              {/each}
            </ul>{/if}
        </LayerCard><LayerCard title="Incidents" flush>
          {#if active.length === 0 && history.length === 0}
            <div class="px-4 py-10 text-center">
              <p class="text-[0.875rem] font-medium text-[var(--ui-fg)]">No incidents reported</p>
              <p class="mt-1 text-[0.8125rem] text-[var(--ui-fg-faint)]">Incidents and their updates show up here.</p>
            </div>
          {:else}<ul>
              {#each [...active, ...history] as incident}
                <li class="border-t border-[var(--ui-divider)] p-4 first:border-t-0">
                  <div class="flex flex-wrap items-center gap-2">
                    <h3 class="text-[0.8125rem] font-medium text-[var(--ui-fg)]">{incident.title}</h3>
                    <StatusBadge tone={tone(incident.status)}>{stateLabel[incident.status]}</StatusBadge><span
                      class="text-[0.6875rem] text-[var(--ui-fg-faint)]"
                    >
                      {formatTime(incident.started_at)}
                    </span>
                  </div>
                  <ol class="mt-3 flex flex-col gap-3 border-l border-[var(--ui-divider)] pl-4">
                    {#each [...incident.updates].reverse() as update}
                      <li>
                        <div class="text-[0.6875rem] text-[var(--ui-fg-faint)]">
                          {stateLabel[update.status]} · {formatTime(update.created_at)}
                        </div>
                        <p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">{update.message}</p>
                      </li>
                    {/each}
                  </ol>
                </li>
              {/each}
            </ul>{/if}
          <LoadMore query={loadOlder} label="Older incidents" />
        </LayerCard>
        <footer class="pt-4 text-center text-[0.6875rem] text-[var(--ui-fg-faint)]">
          <a
            href="https://owlee.io"
            class="underline decoration-[var(--ui-fg-faint)] underline-offset-2 hover:text-[var(--ui-fg)]"
          >
            Powered by Owlee
          </a>
        </footer>
      </div>
    </div>
  {/if}
{/if}
