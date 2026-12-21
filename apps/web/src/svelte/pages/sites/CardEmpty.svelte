<script lang="ts">
  let { title, body }: { title: string; body?: string } = $props();
</script>

<div class="px-4 py-10 text-center">
  <p class="text-[0.875rem] font-medium text-[var(--ui-fg)]">{title}</p>
  {#if body}<p class="mx-auto mt-1 max-w-[28rem] text-[0.8125rem] text-[var(--ui-fg-faint)]">{body}</p>
  {/if}
</div>
