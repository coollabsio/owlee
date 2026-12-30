<script lang="ts">
  import { cn } from "@/lib/utils";
  import type { Bar } from "@/lib/api";
  import { barColor } from "./helpers.svelte";
  let { bars, className }: { bars: Bar[]; className?: string } = $props();
</script>

{#if bars.length === 0}
  <div class={cn("h-8 rounded-md bg-[var(--ui-divider)]", className)}></div>
{:else}
  <div class={cn("flex h-8 items-stretch gap-px", className)} aria-hidden="true">
    {#each bars as bar}{const ratio =
        $derived(bar.uptime_ratio == null ? "no checks" : `${(bar.uptime_ratio * 100).toFixed(2)}% up`)}
      <div
        title={`${bar.day}: ${bar.status}, ${ratio}, ${bar.total} samples`}
        class={cn("min-w-0 flex-1 rounded-[2px]", barColor[bar.status] ?? "bg-[var(--ui-divider)]")}
      ></div>
    {/each}
  </div>
{/if}
