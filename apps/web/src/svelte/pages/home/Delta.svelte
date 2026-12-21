<script lang="ts">
  let { current, previous }: { current: number; previous: number } = $props();
  const label = $derived(
    previous === 0 ? "new" : `${current > previous ? "+" : ""}${Math.round(((current - previous) / previous) * 100)}%`,
  );
  const className = $derived(
    current > previous
      ? "text-[var(--ui-success)]"
      : current < previous
        ? "text-[var(--ui-error)]"
        : "text-[var(--ui-fg-faint)]",
  );
</script>

{#if current === 0 && previous === 0}{:else}<span class={`text-[0.75rem] font-medium ${className}`}>{label}</span>{/if}
