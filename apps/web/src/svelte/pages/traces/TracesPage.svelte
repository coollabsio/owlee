<script lang="ts">
  import { parseRange } from "@/lib/logs";
  import { useWorkspace } from "@/svelte/lib/workspace.svelte";
  import { route } from "@/svelte/lib/router.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import TracesTabs from "./TracesTabs.svelte";
  import TraceList from "./TraceList.svelte";

  const params = $derived(new URLSearchParams(route.search));
  const { workspace, project } = $derived(useWorkspace());
  const q = $derived(params.get("q") ?? "");
  const range = $derived(parseRange(params));
</script>

<div class="flex flex-col gap-6">
  <PageHeader title="Traces" info="Requests that entered a service, newest first." /><TracesTabs
  />{#key JSON.stringify([workspace.id, project, q, range])}<TraceList {q} {range} />{/key}
</div>
