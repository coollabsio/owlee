<script lang="ts">
  import { useAccess } from "@/svelte/lib/workspace.svelte";
  import { useInstanceSettings } from "./helpers.svelte";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import SettingsView from "@/svelte/components/settings-view/SettingsView.svelte";
  import QuotaCard from "./QuotaCard.svelte";

  const settings = useInstanceSettings(() => useAccess().root);
</script>

<SettingsView title="Ingest quotas" requires="root">
  <ErrorText error={settings.error} /><QuotaCard settings={settings.data} />
</SettingsView>
