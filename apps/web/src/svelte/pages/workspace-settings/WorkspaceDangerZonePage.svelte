<script lang="ts">
  import SettingsView from "@/svelte/components/settings-view/SettingsView.svelte";
  import DeleteCard from "./DeleteCard.svelte";
</script>

<SettingsView title="Danger zone" requires="owner"><DeleteCard /></SettingsView>
