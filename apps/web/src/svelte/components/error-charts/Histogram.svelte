<script lang="ts">
  let { values }: { values: number[] } = $props();
  const max = $derived(Math.max(1, ...values));
</script>

<div class="flex h-14 items-end gap-px">
  {#each values as value}
    <div
      title={`${value}`}
      class="min-w-0 flex-1 rounded-sm bg-[var(--ui-accent)]"
      style:height={`${Math.max(4, (value / max) * 100)}%`}
      style:opacity={value === 0 ? 0.2 : 0.85}
    ></div>
  {/each}
</div>
