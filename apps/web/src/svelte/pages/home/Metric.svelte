<script lang="ts">
  import Delta from "./Delta.svelte";
  let {
    label,
    value,
    previous,
    emphasize,
  }: { label: string; value: string; previous?: { current: number; previous: number }; emphasize?: boolean } = $props();
</script>

<div class="min-w-0">
  <p class="text-[0.6875rem] font-medium text-[var(--ui-fg-faint)]">{label}</p>
  <p
    class={emphasize
      ? "mt-1 text-[1.5rem] leading-8 font-semibold tracking-tight text-[var(--ui-error)]"
      : "mt-1 text-[1.5rem] leading-8 font-semibold tracking-tight text-[var(--ui-fg)]"}
  >
    {value}
  </p>
  {#if previous}<p class="mt-0.5 text-[0.75rem] font-medium">
      <Delta current={previous.current} previous={previous.previous} />
    </p>
  {/if}
</div>
