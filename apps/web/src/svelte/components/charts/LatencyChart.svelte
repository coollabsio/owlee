<script lang="ts">
  import type { Check } from "@/lib/api";
  import { chartTime } from "@/lib/appearance";
  let { checks }: { checks: Check[] } = $props();
  const points = $derived([...checks].reverse());
  const width = 640;
  const height = 160;
  const pad = 12;
  const max = $derived(Math.max(...points.map((point) => point.latency_ms), 1) * 1.2);
  const coords = $derived(
    points.map((point, index) => {
      const x = pad + (index / (points.length - 1)) * (width - pad * 2);
      const y = height - pad - (point.latency_ms / max) * (height - pad * 2);
      return {
        x,
        y,
        failed: point.status === "failure",
        title: `${chartTime(point.checked_at)}\n${point.latency_ms} ms`,
      };
    }),
  );
  const line = $derived(coords.map((point) => `${point.x},${point.y}`).join(" "));
  const area = $derived(`${pad},${height - pad} ${line} ${width - pad},${height - pad}`);
</script>

{#if points.length < 2}
  <div class="flex h-40 items-center justify-center text-[0.8125rem] text-[var(--ui-fg-faint)]">
    Latency shows up after a couple of checks.
  </div>
{:else}<svg viewBox={`0 0 ${width} ${height}`} class="h-40 w-full" role="img" aria-label="Recent latency">
    <defs>
      <linearGradient id="latency-fill" x1="0" x2="0" y1="0" y2="1">
        <stop offset="0%" stop-color="var(--ui-accent)" stop-opacity="0.18" /><stop
          offset="100%"
          stop-color="var(--ui-accent)"
          stop-opacity="0"
        />
      </linearGradient>
    </defs>{#each [0.25, 0.5, 0.75] as ratio}
      <line
        x1={pad}
        x2={width - pad}
        y1={pad + ratio * (height - pad * 2)}
        y2={pad + ratio * (height - pad * 2)}
        stroke="var(--ui-divider)"
        stroke-dasharray="3 4"
      />
    {/each}
    <line x1={pad} y1={height - pad} x2={width - pad} y2={height - pad} stroke="var(--ui-divider)" /><polygon
      points={area}
      fill="url(#latency-fill)"
    ></polygon><polyline
      fill="none"
      stroke="var(--ui-accent)"
      stroke-width="2"
      stroke-linejoin="round"
      stroke-linecap="round"
      points={line}
    />
    {#each coords as point}<circle
        cx={point.x}
        cy={point.y}
        r={point.failed ? 3.5 : 2.2}
        fill={point.failed ? "var(--ui-error)" : "var(--ui-accent)"}
      >
        <title>{point.title}</title>
      </circle>{/each}<text x={pad} y={pad + 10} fill="var(--ui-fg-faint)" class="text-[0.6875rem]">
      {Math.round(max)} ms
    </text>
  </svg>{/if}
