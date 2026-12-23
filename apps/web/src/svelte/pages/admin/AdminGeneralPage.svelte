<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { Meta } from "@/lib/api";
  import { useAccess } from "@/svelte/lib/workspace.svelte";
  import { useInstanceSettings } from "./helpers.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import SettingsView from "@/svelte/components/settings-view/SettingsView.svelte";
  import RegistrationRow from "./RegistrationRow.svelte";

  const { root } = $derived(useAccess());
  const meta = createQuery(() => ({ queryKey: ["meta"], queryFn: () => api<Meta>("/api/meta") }));
  const settings = useInstanceSettings(() => root);
</script>

<SettingsView title="General" requires="admin">
  <LayerCard title="Registration" info="Who can create an account on this Owlee.">
    <RegistrationRow {root} signupOpen={meta.data?.signup_open} settings={settings.data} error={settings.error} />
  </LayerCard>
</SettingsView>
