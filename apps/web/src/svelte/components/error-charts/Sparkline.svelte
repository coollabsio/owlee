<script lang="ts">
  let { values }: { values: number[] } = $props();
  const width = 104;
  const height = 28;
  const max = $derived(Math.max(1, ...values));
  const step = $derived(values.length > 1 ? width / (values.length - 1) : width);
  const points = $derived(
    values
      .map((value, index) => {
        const x = index * step;
        const y = height - 2 - (value / max) * (height - 6);
        return `${index === 0 ? "M" : "L"}${x.toFixed(1)} ${y.toFixed(1)}`;
      })
      .join(" "),
  );
</script>

<svg {width} {height} viewBox={`0 0 ${width} ${height}`} class="text-[var(--ui-accent)]" aria-hidden="true">
  <path d={points} fill="none" stroke="currentColor" stroke-width="1.5" />
</svg>
