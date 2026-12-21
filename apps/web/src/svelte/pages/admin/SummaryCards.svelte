<script lang="ts">
  import type { AdminUser } from "@/lib/api";
  import { DAY } from "./helpers.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import StatGrid from "./StatGrid.svelte";
  let { users }: { users?: AdminUser[] } = $props();
  let now = $state((() => Date.now())());
  const count = (keep: (user: AdminUser) => boolean) => users?.filter(keep).length;
  const activeWithin = (days: number) =>
    count((user) => user.last_active_at !== null && now - Date.parse(user.last_active_at) <= days * DAY);
</script>

<LayerCard title="Overview" flush>
  <StatGrid
    stats={[
      { label: "Users", value: users?.length },
      { label: "Admins", value: count((user) => user.installation_admin) },
      { label: "Disabled", value: count((user) => user.disabled) },
    ]}
  />
</LayerCard><LayerCard
  title="Active users"
  info="Accounts that used Owlee while signed in during the last 24 hours, 7 days and 30 days. API tokens do not count."
  flush
>
  <StatGrid
    stats={[
      { label: "Daily", value: activeWithin(1) },
      { label: "Weekly", value: activeWithin(7) },
      { label: "Monthly", value: activeWithin(30) },
    ]}
  />
</LayerCard>
