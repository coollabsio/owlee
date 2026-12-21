<script lang="ts">
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import SourcesCard from "./SourcesCard.svelte";
</script>

<div class="flex flex-col gap-6">
  <PageHeader title="Sources" info="Sources send logs, traces, and metrics over OTLP/HTTP." /><SourcesCard />
</div>
