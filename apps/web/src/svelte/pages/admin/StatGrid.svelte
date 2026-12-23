<script lang="ts">
  let { stats }: { stats: { label: string; value: number | undefined }[] } = $props();
</script>

<dl class="grid auto-cols-fr grid-flow-col divide-x divide-[var(--ui-divider)]">
  {#each stats as stat}
    <div class="flex flex-col gap-1 px-4 py-3">
      <dt class="text-xs text-[var(--ui-fg-faint)]">{stat.label}</dt>
      <dd class="text-xl font-semibold text-[var(--ui-fg)] tabular-nums">{stat.value ?? "–"}</dd>
    </div>
  {/each}
</dl>
