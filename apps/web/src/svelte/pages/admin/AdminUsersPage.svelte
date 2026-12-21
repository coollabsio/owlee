<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { AdminUser } from "@/lib/api";
  import { useAccess } from "@/svelte/lib/workspace.svelte";
  import SettingsView from "@/svelte/components/settings-view/SettingsView.svelte";
  import SummaryCards from "./SummaryCards.svelte";
  import UsersCard from "./UsersCard.svelte";

  const { admin, root } = $derived(useAccess());
  const users = createQuery(() => ({
    queryKey: ["admin-users"],
    queryFn: () => api<AdminUser[]>("/api/admin/users"),
    enabled: admin,
  }));
</script>

<SettingsView title="Users" requires="admin">
  <SummaryCards users={users.data} /><UsersCard users={users.data} error={users.error} {root} />
</SettingsView>
