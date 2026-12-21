<script lang="ts">
  import { useCopy } from "@/svelte/components/ui/helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  let { text, label, quiet }: { text: string; label: string; quiet?: boolean } = $props();
  const clipboard = useCopy();
  const { copy } = clipboard;
  const copied = $derived(clipboard.copied);
</script>

{#if quiet}
  <button
    type="button"
    class="text-[0.75rem] text-[var(--ui-fg-faint)] hover:text-[var(--ui-fg)]"
    onclick={() => copy(text)}
  >
    {copied ? "Copied" : label}
  </button>
{:else}
  <Button size="sm" onclick={() => copy(text)}>{copied ? "Copied" : label}</Button>
{/if}
