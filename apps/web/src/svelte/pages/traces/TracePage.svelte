<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { TraceDetail } from "@/lib/traces";
  import { useListScope } from "@/svelte/lib/workspace.svelte";
  import { route } from "@/svelte/lib/router.svelte";
  import NotFound from "@/svelte/components/ui/NotFound.svelte";
  import Skeleton from "@/svelte/components/ui/Skeleton.svelte";
  import TraceView from "./TraceView.svelte";

  const { traceId = "" } = $derived(route.params);
  const scope = $derived(useListScope());
  const trace = createQuery(() => ({
    queryKey: scope.key("trace", traceId),
    queryFn: () => api<TraceDetail>(scope.path(`/api/traces/${encodeURIComponent(traceId)}`)),
  }));
</script>

{#if trace.isLoading}
  <Skeleton className="h-64 w-full" />
{:else}{#if !trace.data}
    <NotFound
      error={trace.error}
      title="Trace not found"
      body="No span, log, or error event you can see has this trace id. Spans can arrive a few seconds late, and old traces leave with retention."
      back={{ to: "/traces", label: "All traces" }}
    />
  {:else}{#key trace.data.traceId}<TraceView trace={trace.data} />{/key}{/if}
{/if}
