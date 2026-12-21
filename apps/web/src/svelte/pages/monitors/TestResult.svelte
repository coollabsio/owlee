<script lang="ts">
  import type { CheckOutcome } from "@/lib/api";
  import { stateLabel } from "@/lib/utils";
  import { checkTone } from "./helpers.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  let { outcome }: { outcome: CheckOutcome } = $props();
  const details = $derived(
    [outcome.status_code == null ? null : `HTTP ${outcome.status_code}`, `${outcome.latency_ms} ms`]
      .filter(Boolean)
      .join(" · "),
  );
</script>

<div role="status" class="rounded-md border border-[var(--ui-divider)] px-3 py-2 text-[0.8125rem]">
  <div class="flex items-center gap-2">
    <StatusBadge tone={checkTone[outcome.status] ?? "neutral"}>{stateLabel[outcome.status]}</StatusBadge><span
      class="text-[var(--ui-fg-dim)]"
    >
      {details}
    </span>
  </div>
  {#if outcome.error}<p class="mt-1 text-[var(--ui-fg-dim)]">{outcome.error}</p>
  {/if}
</div>
