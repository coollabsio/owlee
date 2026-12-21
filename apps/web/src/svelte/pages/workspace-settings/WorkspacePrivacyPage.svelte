<script lang="ts">
  import { useWorkspace } from "@/svelte/lib/workspace.svelte";
  import SettingsView from "@/svelte/components/settings-view/SettingsView.svelte";
  import PrivacyCard from "./PrivacyCard.svelte";

  const { workspace } = $derived(useWorkspace());
</script>

<SettingsView title="Privacy requests" requires="editor"><PrivacyCard workspaceName={workspace.name} /></SettingsView>
