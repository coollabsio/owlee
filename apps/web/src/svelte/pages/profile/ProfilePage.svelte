<script lang="ts">
  import { useMe, useWorkspace, workspaceRoleLabel } from "@/svelte/lib/workspace.svelte";
  import { instanceAccess } from "./helpers.svelte";
  import Item from "@/svelte/components/settings-view/Item.svelte";
  import SettingsView from "@/svelte/components/settings-view/SettingsView.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";

  const me = useMe();
  const { workspace } = $derived(useWorkspace());
</script>

<SettingsView title="Profile">
  <LayerCard title="Account">
    <dl class="grid gap-4 sm:grid-cols-2">
      <Item label="Name">{me.data?.display_name ?? "…"}</Item><Item label="Email">{me.data?.email ?? "…"}</Item><Item
        label={`Role in ${workspace.name}`}
      >
        {workspaceRoleLabel[workspace.role]}
      </Item><Item label="Instance access">{instanceAccess(me.data)}</Item>
    </dl>
  </LayerCard>
</SettingsView>
