<script lang="ts">
  import SettingsView from "@/svelte/components/settings-view/SettingsView.svelte";
  import SourcesCard from "@/svelte/pages/telemetry-sources/SourcesCard.svelte";
  import ProjectsCard from "./ProjectsCard.svelte";
</script>

<SettingsView title="Projects"><ProjectsCard /><SourcesCard allProjects /></SettingsView>
