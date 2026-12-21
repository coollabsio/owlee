<script lang="ts">
  import type { MonitorDetail } from "@/lib/api";
  import { cn } from "@/lib/utils";
  import { smallButton } from "./helpers.svelte";
  import Ago from "./Ago.svelte";
  let { monitor }: { monitor: MonitorDetail } = $props();
  const down = $derived(monitor.state === "down");
  const error = $derived(monitor.last_error);
</script>

<div
  role="alert"
  class={cn(
    "flex flex-wrap items-start gap-3 rounded-lg border px-4 py-3 text-[0.8125rem]",
    down
      ? "border-[color-mix(in_oklab,var(--ui-error)_45%,transparent)] bg-[color-mix(in_oklab,var(--ui-error)_8%,transparent)]"
      : "border-[color-mix(in_oklab,var(--ui-warning)_45%,transparent)] bg-[color-mix(in_oklab,var(--ui-warning)_8%,transparent)]",
  )}
>
  <div class="min-w-0 flex-1 space-y-1">
    {#if monitor.agent_offline}<p class="font-medium text-[var(--ui-fg)]">The agent is offline.</p>
      <p class="text-[var(--ui-fg-dim)]">
        Nothing checks this monitor until the agent reports again, so its real state is unknown. No check failed.
      </p>
    {:else}<p class="font-medium text-[var(--ui-fg)]">
        {error?.error ?? (down ? "The checks are failing." : "The checks are slow.")}
      </p>
      <p class="text-[var(--ui-fg-dim)]">
        {monitor.consecutive_failures} of {monitor.failure_threshold} failed checks in a row mark it down.{#if error}{" "}Last
          error <Ago at={error.checked_at} />.{/if}
      </p>
    {/if}
  </div>
  {#if monitor.open_incident_id}<a data-route class={smallButton} href={`/incidents/${monitor.open_incident_id}`}>
      View incident
    </a>{/if}
</div>
