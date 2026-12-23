<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import type { Agent } from "@/lib/api";
  import { api } from "@/lib/api";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  let { agent }: { agent: Agent } = $props();
  const query = createQuery(() => ({
    queryKey: ["agents", "connect", agent.id],
    queryFn: () => api<Agent[]>("/api/agents"),
    // Polls until the first monitors exist too, because the heartbeat can arrive before the agent has sent its checks.
    refetchInterval: (state) => {
      const current = state.state.data?.find((item) => item.id === agent.id);
      return current?.online && current.monitor_count > 0 ? false : 3000;
    },
  }));
  const current = $derived(query.data?.find((item) => item.id === agent.id));
</script>

<div
  class="flex items-center gap-2 rounded-lg border border-[var(--ui-control-border)] p-2.5 text-[0.8125rem]"
  aria-live="polite"
>
  {#if current?.online}
    <StatusBadge tone="success">
      Connected · {current.monitor_count}
      {current.monitor_count === 1 ? "monitor" : "monitors"}
    </StatusBadge><a data-route class="ml-auto text-[var(--ui-accent-light)]" href="/monitors">
      View monitors
    </a>{:else}
    <Spinner /><span class="text-[var(--ui-fg-dim)]">Waiting for {agent.name} to connect…</span>{/if}
</div>
