<script lang="ts">
  import type { ChartLine } from "./helpers.svelte";
  import { axisTime } from "./helpers.svelte";
  let {
    times,
    lines,
    format,
    label,
  }: { times: number[]; lines: ChartLine[]; format: (value: number) => string; label: string } = $props();
  const width = 320;
  const height = 120;
  const pad = 6;
  const max = $derived(Math.max(...lines.flatMap((line) => line.values), 0) || 1);
  const x = (index: number) =>
    times.length === 1 ? width / 2 : pad + (index / (times.length - 1)) * (width - pad * 2);
  const y = (value: number) => height - pad - (value / max) * (height - pad * 2);
</script>

{#if times.length === 0}<p class="py-10 text-center text-[0.8125rem] text-[var(--ui-fg-faint)]">
    No data in this range.
  </p>
{:else}
  <div>
    <div
      class="mb-1 flex flex-wrap items-center justify-between gap-2 font-mono text-[0.625rem] text-[var(--ui-fg-faint)]"
    >
      <span>{format(max)}</span>{#if lines.length > 1}<span class="flex gap-2">
          {#each lines as line}<span class="flex items-center gap-1">
              <i class="inline-block size-2 rounded-full" style:background={line.color}></i>{line.label}
            </span>{/each}
        </span>{/if}
    </div>
    <svg
      viewBox={`0 0 ${width} ${height}`}
      preserveAspectRatio="none"
      class="h-28 w-full"
      role="img"
      aria-label={label}
    >
      {#each [0.25, 0.5, 0.75] as ratio}
        <line
          x1={pad}
          x2={width - pad}
          y1={pad + ratio * (height - pad * 2)}
          y2={pad + ratio * (height - pad * 2)}
          stroke="var(--ui-divider)"
          stroke-dasharray="3 4"
          vector-effect="non-scaling-stroke"
        />
      {/each}
      <line
        x1={pad}
        y1={height - pad}
        x2={width - pad}
        y2={height - pad}
        stroke="var(--ui-divider)"
        vector-effect="non-scaling-stroke"
      />
      {#each lines as line}<polyline
          fill="none"
          stroke={line.color}
          stroke-width="1.5"
          stroke-linejoin="round"
          vector-effect="non-scaling-stroke"
          points={line.values.map((value, index) => `${x(index)},${y(value)}`).join(" ")}
        />
      {/each}
    </svg>
    <div class="mt-1 flex justify-between font-mono text-[0.625rem] text-[var(--ui-fg-faint)]">
      <span>{axisTime(times[0])}</span><span>{axisTime(times[times.length - 1])}</span>
    </div>
  </div>
{/if}
