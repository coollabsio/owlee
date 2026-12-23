<script lang="ts">
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { MonitorDetail } from "@/lib/api";
  import { crontabLine, heartbeatDetails } from "@/lib/heartbeat";
  import CodeBlock from "@/svelte/components/setup-guide/CodeBlock.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import CopyInput from "@/svelte/components/ui/CopyInput.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  let { monitor, canEdit }: { monitor: MonitorDetail; canEdit: boolean } = $props();
  const client = useQueryClient();
  let confirming = $state(false);
  const rotate = createMutation(() => ({
    mutationFn: () => api<MonitorDetail>(`/api/monitors/${monitor.id}/heartbeat-token`, { method: "POST" }),
    onSuccess: (saved) => {
      client.setQueryData(["monitor", saved.id], saved);
      confirming = false;
    },
  }));
</script>

{#snippet rotateAction()}
  <Button onclick={() => (confirming = true)}>Rotate URL</Button>
{/snippet}
<LayerCard
  title="Ping"
  info="The job calls this URL when it finishes. A late or failed ping opens an incident."
  actions={canEdit ? rotateAction : undefined}
>
  <div class="flex flex-col gap-3">
    {#if monitor.ping_url}
      <CopyInput value={monitor.ping_url} label="Copy ping URL" />
      <CodeBlock file="Crontab" code={crontabLine(monitor)} />
    {:else}
      <p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">The ping URL is shown to editors.</p>
    {/if}
    <dl class="grid grid-cols-2 gap-3 text-[0.8125rem] sm:grid-cols-4">
      {#each heartbeatDetails(monitor) as detail (detail.label)}
        <div class="min-w-0">
          <dt class="text-[0.75rem] text-[var(--ui-fg-faint)]">{detail.label}</dt>
          <dd class="mt-0.5 text-[var(--ui-fg)]" title={detail.title}>{detail.value}</dd>
        </div>
      {/each}
    </dl>
    <p class="text-[0.8125rem] text-[var(--ui-fg-dim)]">
      Sentry check-ins use slug <span class="font-mono">{monitor.slug}</span> and environment
      <span class="font-mono">{monitor.environment}</span>.
    </p>
  </div>
</LayerCard>
<ConfirmDialog
  open={confirming}
  title={`Rotate the ping URL of ${monitor.name}?`}
  description="The current URL stops working at once. The job must use the new one."
  confirmLabel="Rotate URL"
  pending={rotate.isPending}
  error={rotate.error}
  onConfirm={() => rotate.mutate()}
  onClose={() => {
    confirming = false;
    rotate.reset();
  }}
/>
