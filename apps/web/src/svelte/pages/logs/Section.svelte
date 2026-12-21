<script lang="ts">
  import KeyValues from "./KeyValues.svelte";
  let { title, values }: { title: string; values: Record<string, unknown> } = $props();
  const entries = $derived(
    Object.entries(values).map(([key, value]): [string, string] => [
      key,
      typeof value === "string" ? value : JSON.stringify(value),
    ]),
  );
</script>

<div>
  <h3 class="mb-1.5 text-[0.75rem] font-medium text-[var(--ui-fg-dim)]">{title}</h3>
  {#if entries.length === 0}<p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">None.</p>
  {:else}
    <KeyValues {entries} />
  {/if}
</div>
