<script lang="ts">
  import { parseRange } from "@/lib/logs";
  import { useWorkspace } from "@/svelte/lib/workspace.svelte";
  import { route, setParams } from "@/svelte/lib/router.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import LogsView from "./LogsView.svelte";

  const params = $derived(new URLSearchParams(route.search));
  const { workspace, project } = $derived(useWorkspace());
  const q = $derived(params.get("q") ?? "");
  const range = $derived(parseRange(params));
  const update = (change: (next: URLSearchParams) => void) => {
    // Reads the live URL, as on the monitor list: setSearchParams(fn) does not queue.
    const next = new URLSearchParams(window.location.search);
    change(next);
    setParams(next);
  };
</script>

<div class="flex flex-col gap-6">
  <PageHeader
    title="Logs"
    info="Search the logs your OpenTelemetry sources send."
  />{#key JSON.stringify([workspace.id, project, q, range])}<LogsView
      {q}
      {range}
      selected={params.get("log")}
      {update}
    />{/key}
</div>
