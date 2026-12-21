<script lang="ts">
  import X from "reicon-svelte/icons/X";
  let { filters, onClear }: { filters: { key: string; label: string; onRemove: () => void }[]; onClear: () => void } =
    $props();
</script>

{#if filters.length > 0}
  <div class="flex flex-wrap items-center gap-1.5">
    {#each filters as filter}<span class="filter-chip">
        {filter.label}<button type="button" aria-label={`Remove filter ${filter.label}`} onclick={filter.onRemove}>
          <X class="size-3"></X>
        </button>
      </span>{/each}
    {#if filters.length > 1}
      <button
        type="button"
        class="text-[0.75rem] text-[var(--ui-fg-faint)] hover:text-[var(--ui-fg)]"
        onclick={onClear}
      >
        Reset filters
      </button>
    {/if}
  </div>
{/if}
