<script lang="ts">
  import { createQuery } from "@tanstack/svelte-query";
  import { api } from "@/lib/api";
  import type { LogDetail } from "@/lib/logs";
  import { logTime } from "./helpers.svelte";
  import X from "reicon-svelte/icons/X";
  import ErrorText from "@/svelte/components/ui/ErrorText.svelte";
  import Skeleton from "@/svelte/components/ui/Skeleton.svelte";
  import Section from "./Section.svelte";
  import KeyValues from "./KeyValues.svelte";
  let { id, onClose }: { id: string; onClose: () => void } = $props();
  const log = createQuery(() => ({
    queryKey: ["log", id],
    queryFn: () => api<LogDetail>(`/api/logs/${encodeURIComponent(id)}`),
  }));
  const data = $derived(log.data);
</script>

<section class="layer-card self-start xl:sticky xl:top-4" aria-label="Log detail">
  <header>
    <div class="min-w-0 py-0.5">
      <h2>Log</h2>
      {#if data}<p>{logTime(data.timeMs)}</p>
      {/if}
    </div>
    <button type="button" class="icon-button" aria-label="Close log" onclick={onClose}><X class="size-4"></X></button>
  </header>
  <div class="layer-card-body flex flex-col gap-4">
    {#if log.isLoading}
      <Skeleton className="h-32 w-full" />
    {/if}
    <ErrorText error={log.error} />
    {#if data}<pre
        class="max-h-80 overflow-auto whitespace-pre-wrap break-all rounded-lg border border-[var(--ui-control-border)] bg-[var(--ui-control-bg)] p-3 font-mono text-[0.75rem] text-[var(--ui-fg)]">{data.body}</pre>
      <KeyValues
        entries={[
          ["Level", data.severityText ? `${data.level} (${data.severityText})` : data.level],
          ["Service", data.service],
          ["Environment", data.environment],
          ["Host", data.host],
          ["Source", data.sourceName],
          ["Trace id", data.traceId ?? ""],
          ["Span id", data.spanId ?? ""],
          ["Log id", data.id],
        ]}
      />
      {#if data.traceId}<a data-route class="button self-start" href={`/traces/${encodeURIComponent(data.traceId)}`}>
          View trace
        </a>{/if}
      <Section title="Attributes" values={data.attributes} /><Section title="Resource" values={data.resource} />
    {/if}
  </div>
</section>
