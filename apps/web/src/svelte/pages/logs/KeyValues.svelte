<script lang="ts">
  let { entries }: { entries: [string, string][] } = $props();
</script>

<dl class="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1 text-[0.8125rem]">
  {#each entries.filter(([, value]) => value !== "") as [key, value]}
    <div class="contents">
      <dt class="text-[var(--ui-fg-faint)]">{key}</dt>
      <dd class="break-all font-mono text-[0.75rem] text-[var(--ui-fg)]">{value}</dd>
    </div>
  {/each}
</dl>
