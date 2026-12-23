<script lang="ts">
  import { createMutation, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import type { AuthSession } from "@/lib/api";
  import { listSessions, revokeSession } from "@/lib/api";
  import { formatTime } from "@/lib/utils";
  import { timeAgo } from "@/svelte/lib/time.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";

  const client = useQueryClient();
  const sessions = createQuery(() => ({ queryKey: ["auth-sessions"], queryFn: listSessions }));
  let revoking = $state<AuthSession[] | null>(null);

  const others = $derived((sessions.data ?? []).filter((session) => !session.current));
  const revoke = createMutation(() => ({
    mutationFn: async (targets: AuthSession[]) => {
      const results = await Promise.allSettled(targets.map((session) => revokeSession(session.id)));
      const failed = results.filter((result) => result.status === "rejected").length;
      if (failed > 0) throw new Error(`${failed} of ${targets.length} sessions could not be revoked.`);
    },
    onSettled: () => client.invalidateQueries({ queryKey: ["auth-sessions"] }),
    onSuccess: () => (revoking = null),
  }));
  const single = $derived(revoking?.length === 1 ? revoking[0] : null);
</script>

{#snippet cardActions()}
  <Button type="button" onclick={() => (revoking = others)}>Sign out all other sessions</Button>
{/snippet}
<LayerCard
  title="Sessions"
  info="Devices signed in to your account. Revoking a session signs that device out."
  actions={others.length > 0 ? cardActions : undefined}
  flush
>
  {#if sessions.error}
    <div class="px-4 py-3"><ErrorText error={sessions.error} /></div>
  {/if}
  <ul class="divide-y divide-[var(--ui-divider)]">
    {#each sessions.data ?? [] as session}
      <li class="flex items-center gap-3 px-4 py-3">
        <div class="min-w-0 flex-1">
          <div class="flex items-center gap-2 text-[0.8125rem] font-medium text-[var(--ui-fg)]">
            <span class="truncate">Signed in {formatTime(session.created_at)}</span>{#if session.current}
              <StatusBadge tone="info">Current</StatusBadge>
            {/if}
          </div>
          <div class="truncate text-xs text-[var(--ui-fg-faint)]">
            Last active {timeAgo(session.last_activity_at)}
          </div>
        </div>
        {#if !session.current}
          <Button
            type="button"
            variant="ghost"
            class="w-auto px-2.5 text-[0.8125rem]"
            onclick={() => (revoking = [session])}
          >
            Revoke
          </Button>
        {/if}
      </li>
    {/each}
  </ul>
  <ConfirmDialog
    open={revoking !== null}
    title={single ? "Revoke session?" : "Sign out all other sessions?"}
    description={single
      ? `The device signed in ${formatTime(single.created_at)} is signed out and has to sign in again.`
      : "Every other device signed in to your account is signed out and has to sign in again."}
    confirmLabel={single ? "Revoke" : "Sign out"}
    pending={revoke.isPending}
    error={revoke.error}
    onConfirm={() => revoking && revoke.mutate(revoking)}
    onClose={() => {
      revoking = null;
      revoke.reset();
    }}
  />
</LayerCard>
