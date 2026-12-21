<script lang="ts">
  import { untrack } from "svelte";
  import { createQuery } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { InsightRow } from "@/lib/api";
  import { cn } from "@/lib/utils";
  import { BREAKDOWN_ROWS } from "./helpers.svelte";
  import BarList from "@/svelte/components/charts/BarList.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  let {
    siteId,
    query,
    title,
    views,
  }: {
    siteId: string;
    query: string;
    title: string;
    views: { dimension: string; label: string }[];
  } = $props();
  let dimension = $state(untrack(() => views[0].dimension));

  let expanded = $state(false);

  const data = createQuery(() => ({
    queryKey: ["site-breakdown", siteId, dimension, query],
    queryFn: () => api<{ rows: InsightRow[] }>(`/api/sites/${siteId}/breakdown/${dimension}?${query}`),
  }));
  const rows = $derived(data.data?.rows ?? []);
</script>

<LayerCard {title} flush>
  {#if data.error}
    <div class="px-4 pt-3"><ErrorText error={data.error} /></div>
  {/if}
  <BarList
    rows={expanded ? rows : rows.slice(0, BREAKDOWN_ROWS)}
    total={rows.reduce((sum, row) => sum + row.count, 0)}
  />
  {#snippet actions()}
    <div class="flex items-center gap-3">
      {#if views.length > 1}<span class="inline-flex rounded-md border border-[var(--ui-control-border)] p-0.5">
          {#each views as view}
            <button
              type="button"
              aria-pressed={view.dimension === dimension}
              class={cn(
                "h-5 rounded px-1.5 text-[0.6875rem] font-medium",
                view.dimension === dimension
                  ? "bg-[var(--ui-hover)] text-[var(--ui-fg)]"
                  : "text-[var(--ui-fg-faint)] hover:text-[var(--ui-fg)]",
              )}
              onclick={() => {
                dimension = view.dimension;
                expanded = false;
              }}
            >
              {view.label}
            </button>
          {/each}
        </span>{/if}
      {#if rows.length > BREAKDOWN_ROWS}
        <button
          type="button"
          class="text-[0.6875rem] font-medium text-[var(--ui-fg-faint)] hover:text-[var(--ui-fg)]"
          onclick={() => (expanded = !expanded)}
        >
          {expanded ? "Show less" : "View all"}
        </button>
      {/if}
    </div>
  {/snippet}
</LayerCard>
