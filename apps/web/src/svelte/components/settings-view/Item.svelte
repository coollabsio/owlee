<script lang="ts">
  import type { Snippet } from "svelte";
  let { label, children }: { label: string; children: Snippet } = $props();
</script>

<div class="min-w-0">
  <dt class="text-[0.6875rem] font-medium text-[var(--ui-fg-faint)]">{label}</dt>
  <dd class="mt-1 truncate text-[0.8125rem] text-[var(--ui-fg)]">{@render children?.()}</dd>
</div>
