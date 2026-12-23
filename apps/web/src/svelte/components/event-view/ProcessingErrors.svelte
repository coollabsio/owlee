<script lang="ts">
  import type { ProcessingError } from "@/lib/api";
  import { PROCESSING_TEXT } from "./helpers.svelte";
  let { errors, appId }: { errors: ProcessingError[]; appId: string } = $props();
</script>

{#if errors.length > 0}
  <div
    class="flex flex-col gap-1 border-b border-[color-mix(in_oklab,var(--ui-warning)_45%,transparent)] bg-[color-mix(in_oklab,var(--ui-warning)_8%,transparent)] px-4 py-3 text-[0.8125rem] text-[var(--ui-fg)]"
  >
    <ul class="flex flex-col gap-1 break-all">
      {#each errors as error}
        <li>{PROCESSING_TEXT[error.type](error)}</li>
      {/each}
    </ul>
    <a data-route class="text-[var(--ui-accent-light)]" href={`/errors/apps/${appId}#source-maps`}>
      Check the source maps of this app
    </a>
  </div>
{/if}
