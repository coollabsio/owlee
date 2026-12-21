<script lang="ts">
  import { createMutation, createQuery } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { Member } from "@/lib/api";
  import { useMe, resetWorkspace, useWorkspace } from "@/svelte/lib/workspace.svelte";
  import { navigate } from "@/svelte/lib/router.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";

  const me = useMe();
  const { workspace } = $derived(useWorkspace());
  let confirming = $state(false);

  const members = createQuery(() => ({ queryKey: ["members"], queryFn: () => api<Member[]>("/api/members") }));
  const membership = $derived(members.data?.find((member) => member.user_id === me.data?.id));
  const leave = createMutation(() => ({
    mutationFn: (id: string) => api(`/api/members/${id}`, { method: "DELETE" }),
    onSuccess: () => {
      navigate("/", { replace: true });
      resetWorkspace();
    },
  }));
</script>

{#if workspace.role === "owner"}
  <LayerCard title="Leave workspace">
    <p class="text-[0.8125rem] text-[var(--ui-fg-faint)]">
      The owner cannot leave. To remove the workspace, delete it in{" "}<a
        data-route
        href="/settings/danger-zone"
        class="text-[var(--ui-fg)] underline underline-offset-4"
      >
        Danger zone
      </a>.
    </p>
  </LayerCard>
{:else}
  <LayerCard
    title="Leave workspace"
    info="You lose access to its projects and data. To come back, someone must invite you again."
  >
    <Button variant="danger" disabled={!membership || leave.isPending} onclick={() => (confirming = true)}>
      Leave workspace
    </Button><ErrorText error={members.error} /><ConfirmDialog
      open={confirming}
      title={`Leave ${workspace.name}?`}
      description="You lose access to its projects and data. To come back, someone must invite you again."
      confirmLabel="Leave workspace"
      pending={leave.isPending}
      error={leave.error}
      onConfirm={() => membership && leave.mutate(membership.id)}
      onClose={() => {
        confirming = false;
        leave.reset();
      }}
    />
  </LayerCard>
{/if}
