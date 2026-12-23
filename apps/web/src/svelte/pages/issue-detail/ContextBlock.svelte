<script lang="ts">
  import type { NormalizedEvent } from "@/lib/api";
  import { record } from "./helpers.svelte";
  let { event }: { event: NormalizedEvent } = $props();
  const names = $derived(Object.keys(event.contexts).filter((name) => name !== "trace"));
</script>

{#if names.length === 0}<p class="text-center text-[0.8125rem] text-[var(--ui-fg-faint)]">No context.</p>
{:else}
  <div class="flex flex-col gap-4">
    {#each names as name}
      <div>
        <div class="mb-1.5 text-[0.75rem] font-medium text-[var(--ui-fg-dim)] first-letter:uppercase">{name}</div>
        <dl class="grid grid-cols-[max-content_1fr] gap-x-6 gap-y-1 text-[0.8125rem]">
          {#each Object.entries(record(event.contexts[name])) as [key, value]}
            <div class="contents">
              <dt class="text-[var(--ui-fg-faint)]">{key}</dt>
              <dd class="break-all text-[var(--ui-fg)]">{String(value)}</dd>
            </div>
          {/each}
        </dl>
      </div>
    {/each}
  </div>
{/if}
