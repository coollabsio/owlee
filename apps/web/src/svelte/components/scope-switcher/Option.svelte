<script lang="ts">
  import type { Snippet } from "svelte";
  import Check from "reicon-svelte/icons/Check";
  let { selected, onClick, children }: { selected: boolean; onClick: () => void; children: Snippet } = $props();
</script>

<button type="button" class="listbox-option" onclick={onClick}>
  <span class="flex min-w-0 items-center gap-2">{@render children?.()}</span>{#if selected}
    <Check class="size-3.5 shrink-0" aria-hidden="true"></Check>
  {/if}
</button>
