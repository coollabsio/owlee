<script lang="ts">
  import { createMutation, createQuery, useQueryClient } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { InviteRole, Member } from "@/lib/api";
  import { useCanEdit, useMe, workspaceRoleLabel } from "@/svelte/lib/workspace.svelte";
  import { roleOptions } from "./helpers.svelte";
  import UserAvatar from "@/svelte/components/profile-menu/UserAvatar.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import Select from "@/svelte/components/ui/Select.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";

  const client = useQueryClient();
  const me = useMe();
  const canEdit = $derived(useCanEdit());
  const members = createQuery(() => ({ queryKey: ["members"], queryFn: () => api<Member[]>("/api/members") }));
  const changeRole = createMutation(() => ({
    mutationFn: ({ id, role }: { id: string; role: InviteRole }) =>
      api(`/api/members/${id}`, { method: "PUT", body: JSON.stringify({ role }) }),
    onSuccess: () => client.invalidateQueries({ queryKey: ["members"] }),
  }));
  const remove = createMutation(() => ({
    mutationFn: (member: Member) => api(`/api/members/${member.id}`, { method: "DELETE" }),
    onSuccess: () => client.invalidateQueries({ queryKey: ["members"] }),
  }));
</script>

<LayerCard
  title="Members"
  info="Owners and admins can change anything. Members can view everything and change nothing."
  flush
>
  {#if members.isLoading}<p class="px-4 py-3 text-[13px] text-[var(--ui-fg-faint)]">Loading members…</p>
  {/if}
  <ul class="divide-y divide-[var(--ui-divider)]">
    {#each members.data ?? [] as member (member.id)}{const self = $derived(member.user_id === me.data?.id)}{const owner =
        $derived(member.role === "owner")}{const grantable = $derived(member.role === "owner" ? null : member.role)}
      <li class="flex flex-wrap items-center gap-3 px-4 py-2.5">
        <UserAvatar id={member.user_id} name={member.display_name || member.email} />
        <div class="min-w-0 flex-1">
          <div class="truncate text-[13px] text-[var(--ui-fg)]">
            {member.display_name || member.email}{#if self}<span class="text-[var(--ui-fg-faint)]">
                {" "}(you)
              </span>{/if}
          </div>
          <div class="truncate text-xs text-[var(--ui-fg-faint)]">{member.email}</div>
        </div>
        {#if canEdit && grantable && !self}
          <div class="w-32">
            <Select
              aria-label={`Role of ${member.email}`}
              value={grantable}
              options={roleOptions}
              disabled={changeRole.isPending}
              onChange={(role) => changeRole.mutate({ id: member.id, role })}
            />
          </div>
        {:else}
          <StatusBadge tone={owner ? "info" : "neutral"}>
            {workspaceRoleLabel[member.role]}
          </StatusBadge>
        {/if}
        {#if !owner && canEdit && !self}
          <Button size="sm" variant="danger" disabled={remove.isPending} onclick={() => remove.mutate(member)}>
            Remove
          </Button>
        {/if}
      </li>
    {/each}
  </ul>
  {#if members.error || changeRole.error || remove.error}
    <div class="px-4 pb-3">
      <ErrorText error={members.error || changeRole.error || remove.error} />
    </div>
  {/if}
</LayerCard>
