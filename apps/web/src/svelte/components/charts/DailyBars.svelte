<script lang="ts">
  import { day } from "./helpers.svelte";
  let { series, field }: { series: { day: number; views?: number; clicks?: number }[]; field: "views" | "clicks" } =
    $props();
  const values = $derived(series.map((point) => (field === "views" ? point.views : point.clicks) ?? 0));
  const max = $derived(Math.max(...values, 1));
</script>

{#if series.length === 0}<p class="py-10 text-center text-[0.8125rem] text-[var(--ui-fg-faint)]">
    No data in this range.
  </p>
{:else}
  <div>
    <div class="mb-2 flex justify-between font-mono text-[0.625rem] text-[var(--ui-fg-faint)]">
      <span>{max}</span><span>{values.reduce((sum, value) => sum + value, 0)} total</span>
    </div>
    <div class="relative h-40">
      <div class="pointer-events-none absolute inset-0 flex flex-col justify-between" aria-hidden="true">
        {#each [0, 1, 2, 3]}
          <div class="border-t border-dashed border-[var(--ui-divider)]"></div>
        {/each}
      </div>
      <div
        class="relative flex h-full items-end gap-[0.1875rem] border-b border-[var(--ui-divider)]"
        aria-label="Daily counts"
      >
        {#each series as point, index}
          <div
            title={`${day(point.day)}: ${values[index]}`}
            class="min-w-0 flex-1 rounded-t-[3px] bg-[var(--ui-accent)] opacity-85 transition-opacity hover:opacity-100"
            style:height={values[index] === 0 ? "0%" : `${Math.max(4, (values[index] / max) * 100)}%`}
          ></div>
        {/each}
      </div>
    </div>
    <div class="mt-2 flex justify-between font-mono text-[0.625rem] text-[var(--ui-fg-faint)]">
      <span>{day(series[0].day)}</span><span>{day(series[series.length - 1].day)}</span>
    </div>
  </div>
{/if}
