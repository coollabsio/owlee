<script lang="ts">
  import type { Snippet } from "svelte";
  let { children }: { children: Snippet } = $props();
</script>

<p class="px-4 py-8 text-center text-[0.8125rem] text-[var(--ui-fg-faint)]">{@render children?.()}</p>
