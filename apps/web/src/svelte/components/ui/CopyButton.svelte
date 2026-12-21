<script lang="ts">
  import { useCopy } from "./helpers.svelte";
  import Check from "reicon-svelte/icons/Check";
  import Copy from "reicon-svelte/icons/Copy";
  let { text, label = "Copy" }: { text: string; label?: string } = $props();
  const clipboard = useCopy();
  const { copy } = clipboard;
  const copied = $derived(clipboard.copied);
</script>

<button
  type="button"
  class="icon-button absolute right-1 top-1 size-6!"
  aria-label={copied ? "Copied" : label}
  onclick={() => void copy(text)}
>
  {#if copied}
    <Check class="size-3.5 text-[var(--ui-success)]"></Check>
  {:else}
    <Copy class="size-3.5"></Copy>
  {/if}
</button>
