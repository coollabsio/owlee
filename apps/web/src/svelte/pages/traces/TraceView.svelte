<script lang="ts">
  import { buildSpanTree, formatDuration, serviceColors } from "@/lib/traces";
  import type { TraceDetail } from "@/lib/traces";
  import { cn } from "@/lib/utils";
  import { logTime } from "@/svelte/pages/logs/helpers.svelte";
  import { route } from "@/svelte/lib/router.svelte";
  import { useUpdateParams } from "./helpers.svelte";
  import Stat from "@/svelte/components/charts/Stat.svelte";
  import CardText from "@/svelte/components/ui/CardText.svelte";
  import CopyButton from "@/svelte/components/ui/CopyButton.svelte";
  import LayerCard from "@/svelte/components/ui/LayerCard.svelte";
  import PageHeader from "@/svelte/components/ui/PageHeader.svelte";
  import ServiceName from "./ServiceName.svelte";
  import Waterfall from "./Waterfall.svelte";
  import SpanPanel from "./SpanPanel.svelte";
  import TraceLogs from "./TraceLogs.svelte";
  import TraceErrors from "./TraceErrors.svelte";
  let { trace }: { trace: TraceDetail } = $props();
  const params = $derived(new URLSearchParams(route.search));
  const update = useUpdateParams();
  const rows = $derived.by(() => buildSpanTree(trace.spans));
  const colors = $derived.by(() => serviceColors(trace.spans.map((span) => span.service)));
  const selectedId = $derived(params.get("span"));
  const selected = $derived(trace.spans.find((span) => span.spanId === selectedId) ?? null);
  const root = $derived(rows[0]?.span);

  const select = (spanId: string | null) =>
    update((next) => {
      if (spanId && spanId !== next.get("span")) next.set("span", spanId);
      else next.delete("span");
    }, true);
</script>

<div class="flex flex-col gap-6">
  <div>
    <nav class="mb-2 flex items-center gap-2 text-[0.8125rem] text-[var(--ui-fg-faint)]">
      <a data-route href="/traces">Traces</a><span>/</span><span class="font-mono text-[var(--ui-fg-dim)]">
        {trace.traceId}
      </span><span class="relative inline-block size-8"><CopyButton text={trace.traceId} label="Copy trace id" /></span>
    </nav>
    <PageHeader title={root ? root.name : "Trace"} keepTitle />
  </div>
  <LayerCard>
    <div class="grid grid-cols-2 gap-4 sm:grid-cols-4">
      <Stat label="Duration" value={formatDuration(trace.durationMs)} /><Stat
        label="Spans"
        value={trace.spans.length.toLocaleString()}
      /><Stat label="Services" value={colors.size} /><Stat label="Started" value={logTime(trace.startMs)} />
    </div>
    <ul class="mt-4 flex flex-wrap gap-3 text-[0.75rem] text-[var(--ui-fg-dim)]" aria-label="Services">
      {#each [...colors] as [service, color]}
        <li class="flex items-center gap-1.5">
          <i class="inline-block size-2.5 rounded-sm" style:background={color} aria-hidden="true"></i><ServiceName
            {service}
          />
        </li>
      {/each}
    </ul>
  </LayerCard>
  {#if trace.truncated}<p class="text-[0.8125rem] text-[var(--ui-warning)]">
      This trace has more than {trace.spans.length.toLocaleString()} spans. The waterfall shows the first {trace.spans.length.toLocaleString()}
      by start time.
    </p>
  {/if}
  <div class={cn("grid gap-4", selected && "xl:grid-cols-[minmax(0,1fr)_28rem]")}>
    <LayerCard title="Waterfall" flush>
      {#if rows.length === 0}
        <CardText title="No spans" body="No spans of this trace arrived. Its logs and errors are below." />
      {:else}
        <Waterfall {trace} {rows} {colors} selectedId={selected?.spanId ?? null} onSelect={select} />
      {/if}
    </LayerCard>
    {#if selected}
      <SpanPanel span={selected} color={colors.get(selected.service) ?? ""} onClose={() => select(null)} />
    {/if}
  </div>
  <TraceLogs {trace} /><TraceErrors errors={trace.errors} />
</div>
