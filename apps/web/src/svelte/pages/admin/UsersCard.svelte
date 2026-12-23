<script lang="ts">
  import { createMutation, useQueryClient } from "@tanstack/svelte-query";
  import type { RowAction } from "@/svelte/components/ui/helpers.svelte";
  import { api } from "@/lib/api";
  import type { AdminUser } from "@/lib/api";
  import type { UserAction } from "./helpers.svelte";
  import Button from "@/svelte/components/ui/Button.svelte";
  import ConfirmDialog from "@/svelte/components/ui/ConfirmDialog.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Input from "@/svelte/components/ui/Input.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import RowActions from "@/svelte/components/ui/RowActions.svelte";
  import StatusBadge from "@/svelte/components/ui/StatusBadge.svelte";
  import UserAvatar from "@/svelte/components/profile-menu/UserAvatar.svelte";
  import CreateUserDialog from "./CreateUserDialog.svelte";
  import PasswordDialog from "./PasswordDialog.svelte";
  let {
    users,
    error,
    root,
  }: {
    users?: AdminUser[];
    error: unknown;
    /** Only the root user changes installation admins. Admins manage members. */
    root: boolean;
  } = $props();
  const client = useQueryClient();
  let creating = $state(false);

  let query = $state("");

  let pending = $state<UserAction | null>(null);

  const change = createMutation(() => ({
    mutationFn: ({ path, method, body }: { path: string; method: "PUT" | "DELETE"; body?: unknown }) =>
      api(`/api/admin/users/${path}`, { method, body: body === undefined ? undefined : JSON.stringify(body) }),
    onSuccess: () => {
      pending = null;
      void client.invalidateQueries({ queryKey: ["admin-users"] });
    },
  }));
  const close = () => {
    pending = null;
    change.reset();
  };
  const name = $derived(pending?.user.display_name ?? "This user");
  function userActions(user: AdminUser): RowAction[] {
    const list: RowAction[] = [];
    if (root) {
      list.push(
        user.installation_admin
          ? { label: "Remove admin", onSelect: () => (pending = { kind: "demote", user }) }
          : {
              label: "Make admin",
              onSelect: () => change.mutate({ path: `${user.id}/admin`, method: "PUT", body: { admin: true } }),
            },
      );
    }
    list.push({ label: "Set password", onSelect: () => (pending = { kind: "password", user }) });
    list.push(
      user.disabled
        ? {
            label: "Enable",
            onSelect: () => change.mutate({ path: `${user.id}/disabled`, method: "PUT", body: { disabled: false } }),
          }
        : { label: "Disable", danger: true, onSelect: () => (pending = { kind: "disable", user }) },
    );
    list.push({ label: "Delete", danger: true, onSelect: () => (pending = { kind: "delete", user }) });
    return list.map((action) => ({ ...action, disabled: change.isPending }));
  }
  const search = $derived(query.trim().toLowerCase());
  const shown = $derived(
    (users ?? []).filter(
      (user) =>
        !search || user.display_name.toLowerCase().includes(search) || user.email.toLowerCase().includes(search),
    ),
  );
</script>

<LayerCard
  title="Accounts"
  info="The root user is created at setup and cannot be changed. Admins manage members. Only the root user can make, remove, or change an installation admin."
  flush
>
  {#if error || (!pending && change.error)}
    <div class="px-4 pt-3">
      <ErrorText error={error || change.error} />
    </div>
  {/if}
  {#if search && users && shown.length === 0}<p class="px-4 py-3 text-[0.8125rem] text-[var(--ui-fg-faint)]">
      No user matches "{query.trim()}".
    </p>
  {/if}
  <ul class="divide-y divide-[var(--ui-divider)]">
    {#each shown as user (user.id)}
      <li class="flex items-center gap-3 px-4 py-2.5">
        <UserAvatar id={user.id} name={user.display_name || user.email} />
        <div class="min-w-0 flex-1">
          <div class="flex min-w-0 items-center gap-2">
            <span class="truncate text-[0.8125rem] font-medium text-[var(--ui-fg)]">
              {user.display_name}
            </span>{#if user.root}
              <StatusBadge tone="info">Root</StatusBadge>
            {:else}{#if user.installation_admin}
                <StatusBadge>Admin</StatusBadge>
              {/if}
            {/if}
            {#if user.disabled}
              <StatusBadge tone="warning">Disabled</StatusBadge>
            {/if}
          </div>
          <div class="truncate text-xs text-[var(--ui-fg-faint)]">{user.email}</div>
        </div>
        <span class="shrink-0 text-xs text-[var(--ui-fg-faint)] tabular-nums max-[899px]:hidden">
          {user.workspace_count}
          {user.workspace_count === 1 ? "workspace" : "workspaces"} ·{" "}{user.last_active_at
            ? `Active ${new Date(user.last_active_at).toLocaleDateString()}`
            : "Never signed in"}
        </span><span class="flex w-8 shrink-0 justify-end">
          {#if !user.root && (root || !user.installation_admin)}
            <RowActions label={user.display_name} actions={userActions(user)} />
          {/if}
        </span>
      </li>
    {/each}
  </ul>
  <ConfirmDialog
    open={pending?.kind === "demote"}
    title="Remove admin?"
    description={`${name} loses installation admin access. The root user can make them an admin again.`}
    confirmLabel="Remove admin"
    pending={change.isPending}
    error={change.error}
    onConfirm={() =>
      pending && change.mutate({ path: `${pending.user.id}/admin`, method: "PUT", body: { admin: false } })}
    onClose={close}
  /><ConfirmDialog
    open={pending?.kind === "disable"}
    title={`Disable ${name}?`}
    description="They are signed out everywhere and cannot sign in until an admin enables the account. Their data and workspace memberships stay."
    confirmLabel="Disable"
    pending={change.isPending}
    error={change.error}
    onConfirm={() =>
      pending && change.mutate({ path: `${pending.user.id}/disabled`, method: "PUT", body: { disabled: true } })}
    onClose={close}
  /><ConfirmDialog
    open={pending?.kind === "delete"}
    title={`Delete ${name}?`}
    description="The account, its sessions, its workspace memberships, and the invitations it sent are deleted. This cannot be undone. An account that owns a workspace cannot be deleted. Disable it instead."
    confirmLabel="Delete account"
    pending={change.isPending}
    error={change.error}
    onConfirm={() => pending && change.mutate({ path: pending.user.id, method: "DELETE" })}
    onClose={close}
  />
  {#if pending?.kind === "password"}
    <PasswordDialog user={pending.user} onClose={close} />
  {/if}
  {#if creating}
    <CreateUserDialog onClose={() => (creating = false)} />
  {/if}
  {#snippet actions()}<span class="flex items-center gap-2">
      <Input
        type="search"
        aria-label="Search users"
        placeholder="Search by name or email…"
        value={query}
        oninput={(event) => (query = event.currentTarget.value)}
        class="w-56 max-sm:w-36"
      /><Button type="button" size="sm" variant="primary" onclick={() => (creating = true)}>Create user</Button>
    </span>{/snippet}
</LayerCard>
