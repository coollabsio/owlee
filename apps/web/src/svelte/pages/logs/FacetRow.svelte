<script lang="ts">
  import type { Snippet } from "svelte";
  let { label, children }: { label: string; children: Snippet } = $props();
</script>

<div class="flex flex-wrap items-center gap-1.5">
  <span class="w-16 text-[0.75rem] text-[var(--ui-fg-faint)]">{label}</span>{@render children?.()}
</div>
