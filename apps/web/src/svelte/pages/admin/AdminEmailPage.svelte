<script lang="ts">
  import { useAccess } from "@/svelte/lib/workspace.svelte";
  import { useInstanceSettings } from "./helpers.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import SettingsView from "@/svelte/components/settings-view/SettingsView.svelte";
  import EmailCard from "./EmailCard.svelte";

  const settings = useInstanceSettings(() => useAccess().root);
</script>

<SettingsView title="Email" requires="root">
  <ErrorText error={settings.error} /><EmailCard settings={settings.data} />
</SettingsView>
