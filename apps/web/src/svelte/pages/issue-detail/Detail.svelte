<script lang="ts">
  import type { Snippet } from "svelte";
  let { label, children }: { label: string; children: Snippet } = $props();
</script>

<div class="min-w-0">
  <dt class="text-[0.75rem] text-[var(--ui-fg-faint)]">{label}</dt>
  <dd class="mt-0.5 break-all text-[var(--ui-fg)]">{@render children?.()}</dd>
</div>
