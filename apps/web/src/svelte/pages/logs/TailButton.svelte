<script lang="ts">
  import type { Tail } from "@/lib/logs";
  import Button from "@/svelte/components/ui/Button.svelte";
  let { tail, disabled, onStart, onStop }: { tail: Tail; disabled: boolean; onStart: () => void; onStop: () => void } =
    $props();
</script>

{#if tail.status === "live"}
  <Button onclick={onStop} aria-pressed="true">
    <span class="size-2 animate-pulse rounded-full bg-[var(--ui-success)]" aria-hidden="true"></span>Live tail on
  </Button>
{:else}
  <Button
    onclick={onStart}
    {disabled}
    title={disabled
      ? "Live tail follows a relative range, such as the last 15 minutes."
      : "New logs appear at the top every 2 seconds."}
  >
    Live tail
  </Button>
{/if}
