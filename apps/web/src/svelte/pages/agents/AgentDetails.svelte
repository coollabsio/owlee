<script lang="ts">
  import { createMutation } from "@tanstack/svelte-query";
  import type { Agent } from "@/lib/api";
  import { rotateAgentToken } from "@/lib/api";
  import { timeAgo } from "@/svelte/lib/time.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Spinner from "@/svelte/components/ui/Spinner.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import RenameAgentForm from "./RenameAgentForm.svelte";
  import AgentSetup from "./AgentSetup.svelte";
  let { agent, onRenamed, onDone }: { agent: Agent; onRenamed: (agent: Agent) => void; onDone: () => void } = $props();
  let confirming = $state(false);

  const rotate = createMutation(() => ({
    mutationFn: () => rotateAgentToken(agent.id),
    onSuccess: () => (confirming = false),
  }));
  const token = $derived(rotate.data?.token ?? null);
</script>

<div class="flex flex-col gap-4">
  <RenameAgentForm {agent} {onRenamed} />
  <dl class="grid grid-cols-3 gap-2 text-[0.8125rem]">
    <div>
      <dt class="field-label">Status</dt>
      <dd>
        <StatusBadge tone={agent.online ? "success" : "neutral"}>{agent.online ? "Online" : "Offline"}</StatusBadge>
      </dd>
    </div>
    <div>
      <dt class="field-label">Monitors</dt>
      <dd>{agent.monitor_count}</dd>
    </div>
    <div>
      <dt class="field-label">Last seen</dt>
      <dd>{timeAgo(agent.last_seen_at)}</dd>
    </div>
  </dl>
  {#if token}<p class="text-[0.75rem] text-[var(--ui-fg-faint)]">
      Copy the new token now. The old token no longer works, so update the agent host.
    </p>
  {:else}{#if confirming}
      <div
        class="flex flex-wrap items-center gap-2 rounded-lg border border-[var(--ui-control-border)] p-2.5 text-[0.75rem]"
      >
        <span class="mr-auto">
          The current token stops working at once. The agent cannot report until you give it the new token.
        </span><Button onclick={() => (confirming = false)}>Cancel</Button><Button
          variant="danger"
          disabled={rotate.isPending}
          onclick={() => rotate.mutate()}
        >
          {#if rotate.isPending}
            <Spinner />Regenerating…{:else}{"Regenerate"}{/if}
        </Button>
      </div>
    {:else}
      <div><Button onclick={() => (confirming = true)}>Regenerate token</Button></div>
    {/if}
  {/if}
  <ErrorText error={rotate.error} /><AgentSetup {token} {onDone} />
</div>
