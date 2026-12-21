<script lang="ts">
  import type { Monitor } from "@/lib/api";
  let { monitors, selected, onChange }: { monitors: Monitor[]; selected: string[]; onChange: (ids: string[]) => void } =
    $props();
</script>

{#if monitors.length === 0}<p class="py-4 text-center text-[0.8125rem] text-[var(--ui-fg-faint)]">
    Create a monitor first.
  </p>
{:else}
  <div class="grid gap-2 sm:grid-cols-2">
    {#each monitors as monitor}<label class="check-row">
        <input
          type="checkbox"
          class="size-4 accent-[var(--ui-accent)]"
          checked={selected.includes(monitor.id)}
          oninput={(event) =>
            onChange(
              event.currentTarget.checked ? [...selected, monitor.id] : selected.filter((item) => item !== monitor.id),
            )}
        />{monitor.name}
      </label>{/each}
  </div>
{/if}
