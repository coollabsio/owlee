<script lang="ts">
  import { hasFilter, LOG_LEVELS } from "@/lib/logs";
  import type { LogFacets } from "@/lib/logs";
  import { LEVEL_TONE } from "./helpers.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import FacetRow from "./FacetRow.svelte";
  import FacetButton from "./FacetButton.svelte";
  let { facets, q, onToggle }: { facets?: LogFacets; q: string; onToggle: (key: string, value: string) => void } =
    $props();
  const levels = $derived(
    [...(facets?.levels ?? [])].sort((a, b) => LOG_LEVELS.indexOf(a.level) - LOG_LEVELS.indexOf(b.level)),
  );
</script>

{#if facets}
  <div class="flex flex-col gap-2">
    {#if levels.length > 0}
      <FacetRow label="Levels">
        {#each levels as { level, count }}{#key level}<FacetButton
              active={hasFilter(q, "level", level)}
              onClick={() => onToggle("level", level)}
            >
              <StatusBadge tone={LEVEL_TONE[level]}>{level}</StatusBadge><span
                class="tabular-nums text-[var(--ui-fg-faint)]"
              >
                {count.toLocaleString()}
              </span>
            </FacetButton>{/key}{/each}
      </FacetRow>
    {/if}
    {#if facets.services.length > 0}
      <FacetRow label="Services">
        {#each facets.services.slice(0, 10) as { service, count }}{#key service}<FacetButton
              active={hasFilter(q, "service", service)}
              onClick={() => onToggle("service", service)}
            >
              <span class="max-w-48 truncate">{service || "(none)"}</span><span
                class="tabular-nums text-[var(--ui-fg-faint)]"
              >
                {count.toLocaleString()}
              </span>
            </FacetButton>{/key}{/each}
      </FacetRow>
    {/if}
    {#if facets.capped}<p class="text-xs text-[var(--ui-fg-faint)]">Counts cover the newest 10,000 matching logs.</p>
    {/if}
  </div>
{/if}
