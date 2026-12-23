<script lang="ts">
  import { barLayout, formatDuration } from "@/lib/traces";
  import type { TreeRow } from "@/lib/traces";
  import { cn } from "@/lib/utils";
  import ChevronDown from "reicon-svelte/icons/ChevronDown";
  let {
    index,
    row,
    traceStartMs,
    traceDurationMs,
    color,
    selected,
    collapsed,
    onSelect,
    onToggle,
  }: {
    index: number;
    row: TreeRow;
    traceStartMs: number;
    traceDurationMs: number;
    color: string;
    selected: boolean;
    collapsed: boolean;
    onSelect: (spanId: string) => void;
    onToggle: (index: number) => void;
  } = $props();
  const { span, depth, size, orphan } = $derived(row);
  const bar = $derived(barLayout(span.startMs, span.durationMs, traceStartMs, traceDurationMs));
  const error = $derived(span.status === "error");
  const label = $derived(
    `${span.name}, ${span.service || "no service"}, ${formatDuration(span.durationMs)}${error ? ", error" : ""}${orphan ? ", parent not received" : ""}`,
  );
</script>

<div
  class={cn(
    "relative flex h-7 items-center border-b border-[var(--ui-divider)] text-[0.75rem] last:border-b-0 hover:bg-[var(--ui-hover)]",
    selected && "bg-[color-mix(in_oklab,var(--ui-accent)_12%,transparent)]",
  )}
  style:content-visibility={"auto"}
  style:contain-intrinsic-size={"auto 1.75rem"}
>
  <button
    type="button"
    class="absolute inset-0 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-[var(--ui-accent)]"
    aria-label={label}
    aria-pressed={selected}
    onclick={() => onSelect(span.spanId)}
  ></button>
  <div
    class="pointer-events-none relative flex w-[40%] min-w-0 shrink-0 items-center gap-1.5 pr-2"
    style:padding-left={`${0.5 + Math.min(depth, 20) * 0.875}rem`}
  >
    {#if size > 0}
      <button
        type="button"
        class="pointer-events-auto grid size-5 shrink-0 place-items-center rounded text-[var(--ui-fg-faint)] hover:bg-[var(--ui-hover)] hover:text-[var(--ui-fg)]"
        aria-label={`${collapsed ? "Expand" : "Collapse"} ${span.name}`}
        aria-expanded={!collapsed}
        onclick={() => onToggle(index)}
      >
        <ChevronDown class={cn("size-3.5 transition-transform", collapsed && "-rotate-90")}></ChevronDown>
      </button>
    {:else}<span class="size-5 shrink-0"></span>{/if}<i
      class="inline-block size-2 shrink-0 rounded-sm"
      style:background={color}
      aria-hidden="true"
    ></i><span class="shrink-0 text-[var(--ui-fg-faint)]">{span.service}</span><span
      class={cn("min-w-0 truncate", error ? "text-[var(--ui-error)]" : "text-[var(--ui-fg)]")}
      title={span.name}
    >
      {span.name}
    </span>{#if orphan}<span class="shrink-0 text-[0.6875rem] italic text-[var(--ui-fg-faint)]">
        parent not received
      </span>{/if}
    {#if collapsed}<span class="shrink-0 text-[0.6875rem] text-[var(--ui-fg-faint)]">+{size}</span>{/if}
  </div>
  <div class="pointer-events-none relative h-full flex-1 border-l border-[var(--ui-divider)]">
    <div
      class="absolute top-1/2 h-3 -translate-y-1/2 rounded-[2px]"
      style:left={`${bar.left}%`}
      style:width={`${bar.width}%`}
      style:background={color}
      style:box-shadow={error ? "0 0 0 1.5px var(--ui-error)" : undefined}
    ></div>
    <span
      class="absolute top-1/2 -translate-y-1/2 px-1.5 font-mono text-[0.625rem] whitespace-nowrap text-[var(--ui-fg-dim)]"
      style={bar.left + bar.width > 75 ? `right:${100 - bar.left}%` : `left:${bar.left + bar.width}%`}
    >
      {formatDuration(span.durationMs)}
    </span>
  </div>
</div>
