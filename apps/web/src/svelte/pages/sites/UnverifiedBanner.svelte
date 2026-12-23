<script lang="ts">
  import type { InsightSite } from "@/lib/api";
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import { verifyLink } from "./helpers.svelte";
  let { site }: { site: InsightSite } = $props();
  const canEdit = $derived(useCanEdit());
</script>

<div
  role="alert"
  class="flex flex-wrap items-center gap-3 rounded-lg border border-[color-mix(in_oklab,var(--ui-warning)_45%,transparent)] bg-[color-mix(in_oklab,var(--ui-warning)_8%,transparent)] px-4 py-3 text-[0.8125rem]"
>
  <div class="min-w-0 flex-1 space-y-1">
    <p class="font-medium text-[var(--ui-fg)]">Page views from {site.domain} are dropped.</p>
    <p class="text-[var(--ui-fg-dim)]">
      This server accepts events only after a verified domain covers {site.domain}.{canEdit
        ? ""
        : " An editor has to verify the domain."}
    </p>
  </div>
  {#if canEdit}<a data-route class="button is-sm" href={verifyLink(site.domain)}>Verify domain</a>{/if}
</div>
