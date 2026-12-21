<script lang="ts">
  import { useCanEdit } from "@/svelte/lib/workspace.svelte";
  import SettingsView from "@/svelte/components/settings-view/SettingsView.svelte";
  import MembersCard from "./MembersCard.svelte";
  import InvitationsCard from "./InvitationsCard.svelte";

  const canEdit = $derived(useCanEdit());
</script>

<SettingsView title="Members">
  <MembersCard />
  {#if canEdit}
    <InvitationsCard />
  {/if}
</SettingsView>
