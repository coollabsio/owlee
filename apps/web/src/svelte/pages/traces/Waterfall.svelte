<script lang="ts">
  import { formatDuration, visibleRows } from "@/lib/traces";
  import type { TraceDetail, TreeRow } from "@/lib/traces";
  import { cn } from "@/lib/utils";
  import SpanRow from "./SpanRow.svelte";
  let {
    trace,
    rows,
    colors,
    selectedId,
    onSelect,
  }: {
    trace: TraceDetail;
    rows: TreeRow[];
    colors: Map<string, string>;
    selectedId: string | null;
    onSelect: (spanId: string) => void;
  } = $props();
  let collapsed = $state<ReadonlySet<number>>((() => new Set())());
  const visible = $derived.by(() => visibleRows(rows, collapsed));
  const toggle = (index: number) => {
    const next = new Set(collapsed);
    if (!next.delete(index)) next.add(index);
    collapsed = next;
  };
</script>

<div class="overflow-x-auto">
  <div class="min-w-[40rem]">
    <div
      class="flex h-7 items-center border-b border-[var(--ui-divider)] font-mono text-[0.625rem] text-[var(--ui-fg-faint)]"
    >
      <div class="w-[40%] shrink-0 px-3">Span</div>
      <div class="relative h-full flex-1">
        {#each [0, 0.25, 0.5, 0.75, 1] as ratio}<span
            class={cn(
              "absolute top-1/2 -translate-y-1/2 px-1",
              ratio === 1 ? "-translate-x-full" : ratio > 0 && "-translate-x-1/2",
            )}
            style:left={`${ratio * 100}%`}
          >
            {formatDuration(trace.durationMs * ratio)}
          </span>{/each}
      </div>
    </div>
    {#each visible as index}{const row = $derived(rows[index])}{#key index}<SpanRow
          {index}
          {row}
          traceStartMs={trace.startMs}
          traceDurationMs={trace.durationMs}
          color={colors.get(row.span.service) ?? ""}
          selected={row.span.spanId === selectedId}
          collapsed={collapsed.has(index)}
          {onSelect}
          onToggle={toggle}
        />{/key}{/each}
  </div>
</div>
