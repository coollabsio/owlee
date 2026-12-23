<script lang="ts">
  let { help }: { help: [string, string][] } = $props();
</script>

<div
  id="query-help"
  popover="auto"
  class="fixed inset-0 m-auto h-fit w-[min(28rem,calc(100vw-2rem))] rounded-[10px] border border-[var(--ui-card-border)] bg-[var(--ui-panel)] p-4 shadow-[var(--ui-modal-shadow)]"
>
  <h2 class="mb-3 text-[0.875rem] font-medium text-[var(--ui-fg)]">Search syntax</h2>
  <dl class="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1.5 text-[0.8125rem]">
    {#each help as [example, meaning]}
      <div class="contents">
        <dt class="font-mono text-[var(--ui-fg)]">{example}</dt>
        <dd class="text-[var(--ui-fg-faint)]">{meaning}</dd>
      </div>
    {/each}
  </dl>
  <p class="mt-3 text-[0.75rem] text-[var(--ui-fg-faint)]">
    Text search ignores case. At most 200 rows per page, newest first.
  </p>
</div>
