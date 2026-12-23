<script lang="ts">
  import { createMutation, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { ApiError, api } from "@/lib/api";
  import type { CreatedInvitation, Invitation, InviteRole } from "@/lib/api";
  import { formatTime } from "@/lib/utils";
  import { workspaceRoleLabel } from "@/svelte/lib/workspace.svelte";
  import { roleOptions } from "./helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Field from "@/svelte/components/ui/Field.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  import InviteLink from "./InviteLink.svelte";

  const client = useQueryClient();
  const invitations = createQuery(() => ({
    queryKey: ["invitations"],
    queryFn: () => api<Invitation[]>("/api/invitations"),
  }));
  let email = $state("");

  let role = $state<InviteRole>("member");
  function setRole(next: typeof role) {
    role = next;
  }
  let created = $state<CreatedInvitation | null>(null);

  const invite = createMutation(() => ({
    mutationFn: () =>
      api<CreatedInvitation>("/api/invitations", {
        method: "POST",
        body: JSON.stringify({ email: email.trim(), role }),
      }),
    onSuccess: async (invitation) => {
      email = "";
      created = invitation;
      await client.invalidateQueries({ queryKey: ["invitations"] });
    },
  }));
  const revoke = createMutation(() => ({
    mutationFn: (id: string) => api(`/api/invitations/${id}`, { method: "DELETE" }),
    onSuccess: (_, id) => {
      if (created?.id === id) created = null;
      return client.invalidateQueries({ queryKey: ["invitations"] });
    },
  }));
  const fields = $derived(invite.error instanceof ApiError ? (invite.error.fields ?? {}) : {});
  function submit(event: Event) {
    event.preventDefault();
    invite.mutate();
  }
  const pending = $derived(invitations.data ?? []);
</script>

<LayerCard title="Invitations" info="An invite link works for 7 days. When mail is set up, Owlee also emails it.">
  <form class="flex flex-col gap-3 sm:flex-row sm:items-end" onsubmit={submit}>
    <div class="flex-1">
      <Field label="Email" error={fields.email}>
        <Input
          type="email"
          required
          value={email}
          oninput={(event) => (email = event.currentTarget.value)}
          placeholder="teammate@example.com"
        />
      </Field>
    </div>
    <div class="sm:w-32">
      <Field label="Role" error={fields.role}>
        <Select aria-label="Role" value={role} options={roleOptions} onChange={setRole} />
      </Field>
    </div>
    <Button type="submit" variant="primary" disabled={invite.isPending}>
      {invite.isPending ? "Inviting…" : "Invite"}
    </Button>
  </form>
  <ErrorText error={Object.keys(fields).length ? null : invite.error} />
  {#if created}
    <InviteLink invitation={created} />
  {/if}
  {#if pending.length > 0}<ul
      class="mt-4 divide-y divide-[var(--ui-well-border)] border-t border-[var(--ui-well-border)]"
    >
      {#each pending as invitation (invitation.id)}
        <li class="flex items-center gap-3 py-2.5">
          <div class="min-w-0 flex-1">
            <div class="truncate text-[13px] text-[var(--ui-fg)]">{invitation.email}</div>
            <div class="truncate text-xs text-[var(--ui-fg-faint)]">
              {workspaceRoleLabel[invitation.role]} · expires {formatTime(invitation.expires_at)}
            </div>
          </div>
          <Button
            size="sm"
            disabled={revoke.isPending && revoke.variables === invitation.id}
            onclick={() => revoke.mutate(invitation.id)}
          >
            Revoke
          </Button>
        </li>
      {/each}
    </ul>{/if}
  <ErrorText error={invitations.error || revoke.error} />
</LayerCard>
