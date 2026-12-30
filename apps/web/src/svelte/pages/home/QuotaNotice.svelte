<script lang="ts">
  import type { Dashboard } from "@/lib/api";
  import { resetWhen } from "./helpers.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  let { hits }: { hits: Dashboard["quota_hits"] } = $props();
</script>

{#if hits.length > 0}
  <LayerCard
    title="Ingest stopped"
    description="An app or site reached its daily cap. New events are rejected until the counter resets."
  >
    <ul class="space-y-2">
      {#each hits as hit}{const to =
          $derived(hit.kind === "error" ? `/errors/apps/${hit.id}` : `/analytics/${hit.id}`)}{const noun =
          $derived(hit.kind === "error" ? "errors" : "events")}
        <li class="flex flex-wrap items-baseline gap-x-2 text-[0.8125rem]">
          <StatusBadge tone="error">Cap reached</StatusBadge><a
            data-route
            class="font-medium text-[var(--ui-fg)] hover:underline"
            href={to}
          >
            {hit.name}
          </a><span class="text-[var(--ui-fg-faint)]">
            {hit.used.toLocaleString()} / {hit.quota.toLocaleString()}
            {noun}. Resets {resetWhen(hit.resets_at)}.
          </span>
        </li>
      {/each}
    </ul>
  </LayerCard>
{/if}
